package control

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/release"
	"github.com/nekopass/nekopass/internal/wsconn"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// joinFixture is a logical exit node whose connect command the tests use.
func joinFixture(t *testing.T, f *securityFixture, panel string) (node int64, primaryToken string) {
	t.Helper()
	ctx := context.Background()
	previous := release.Version
	release.Version = testUpdateCommit
	t.Cleanup(func() { release.Version = previous })
	data, _ := json.Marshal(map[string]string{"panel_url": panel})
	if _, err := f.p.Exec(ctx, "UPDATE site_settings SET config=config||$1::jsonb WHERE id=1", data); err != nil {
		t.Fatal(err)
	}
	primaryToken = Secret()
	if err := f.p.QueryRow(ctx, `INSERT INTO nodes(name,token,token_hash,tunnel_exit_enabled,tunnel_listen_port,probe_interval_seconds)
		VALUES($1,$2,$3,true,31234,11) RETURNING id`, Secret(), primaryToken, Hash(primaryToken)).Scan(&node); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE parent_node_id=$1", node)
		_, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", node)
	})
	return node, primaryToken
}

// webSocketJoin joins through the panel URL's WebSocket like an Agent.
func webSocketJoin(t *testing.T, endpoint, token string, report *pb.AgentMessage) (*pb.ControlMessage, error) {
	t.Helper()
	ws, err := wsconn.Dial(t.Context(), endpoint, http.Header{"Authorization": {"Bearer " + token}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.MaxPayloadBytes = MaxControlMessageBytes
	data, _ := proto.Marshal(report)
	if err = wsconn.SendBinary(ws, data); err != nil {
		t.Fatal(err)
	}
	answer, text, err := wsconn.Receive(ws)
	if err != nil {
		t.Fatal(err)
	}
	if text {
		var refusal struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		if err = json.Unmarshal(answer, &refusal); err != nil {
			t.Fatal(err)
		}
		return nil, status.Error(codes.Code(refusal.Code), refusal.Message)
	}
	config := &pb.ControlMessage{}
	if err = proto.Unmarshal(answer, config); err != nil {
		t.Fatal(err)
	}
	if _, _, err = wsconn.Receive(ws); err == nil {
		t.Fatal("join stream stayed open after the credential")
	}
	return config, nil
}

// grpcJoin joins over the direct gRPC endpoint like an Agent.
func grpcJoin(t *testing.T, address, token string, report *pb.AgentMessage) (*pb.ControlMessage, error) {
	t.Helper()
	client, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stream, err := pb.NewControlClient(client).Connect(metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token))
	if err != nil {
		t.Fatal(err)
	}
	if err = stream.Send(report); err != nil && err != io.EOF {
		t.Fatal(err)
	}
	config, err := stream.Recv()
	if err != nil {
		return nil, err
	}
	if _, err = stream.Recv(); err != io.EOF {
		t.Fatalf("join stream not ended after the credential: %v", err)
	}
	return config, nil
}

func TestNodeJoinTokenEnrolsServers(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := t.Context()
	node, primaryToken := joinFixture(t, f, "https://panel.example.test/")
	path := fmt.Sprintf("admin/nodes/%d/install-command", node)
	securityStatus(t, f.request(0, path, "POST", map[string]any{}), 401)
	securityStatus(t, f.request(f.user, path, "POST", map[string]any{}), 403)
	answer := decodeJoinAnswer(t, f.request(f.admin, path, "POST", map[string]any{}))
	token := commandToken(t, answer.Command)
	command := "bash <(curl -fsSL 'https://panel.example.test/install.sh') -t '" + token + "' -u 'https://panel.example.test'"
	if answer.Command != command || answer.NodeID != node || answer.ExistingNode || token == primaryToken {
		t.Fatalf("connect command %+v", answer)
	}
	var stored, storedHash string
	if err := f.p.QueryRow(ctx, "SELECT join_token,join_token_hash FROM nodes WHERE id=$1", node).Scan(&stored, &storedHash); err != nil || stored != token || storedHash != Hash(token) {
		t.Fatal("join token not stored with its hash", err)
	}
	stream := f.s.Stream()
	servers := func() int {
		t.Helper()
		var n int
		if err := f.p.QueryRow(ctx, "SELECT count(*) FROM nodes WHERE COALESCE(parent_node_id,id)=$1", node).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	machineA, machineB, machineC := Secret(), Secret(), Secret()

	// The first machine gets the node's never-used first server, with its
	// connect host as the address ingress nodes use ...
	credential, err := serveJoin(t, stream, token, joinReport(machineA, "edge-a", "a.example.test"))
	if err != nil || credential != primaryToken || servers() != 1 {
		t.Fatalf("first machine got %q, %v (%d servers)", credential, err, servers())
	}
	// ... without binding it: its first report with the credential does.
	var instance, host string
	if err = f.p.QueryRow(ctx, "SELECT instance_id,tunnel_public_host FROM nodes WHERE id=$1", node).Scan(&instance, &host); err != nil || instance != "" || host != "a.example.test" {
		t.Fatalf("first server after the join: instance %q host %q %v", instance, host, err)
	}
	if again, err := serveJoin(t, stream, token, joinReport(machineA, "edge-a", "a.example.test")); err != nil || again != primaryToken || servers() != 1 {
		t.Fatalf("same machine joined again: %q %v", again, err)
	}

	// A second machine joining before the first one connected gets its own
	// server, here through the panel URL's WebSocket.
	srv := httptest.NewServer(f.s.Handler(http.NotFoundHandler()))
	defer srv.Close()
	endpoint := strings.Replace(srv.URL, "http", "ws", 1) + "/api/v1/agent/connect"
	config, err := webSocketJoin(t, endpoint, token, joinReport(machineB, "edge-b", "b.example.test"))
	// The answer carries only the credential and the server's ID.
	if err != nil || config.ServerCredential == "" || !config.FreshServer || len(config.Rules) > 0 || config.Node.GetListenHost() != "" || config.Node.GetEnabled() {
		t.Fatalf("second machine: %v %v", config, err)
	}
	credentialB := config.ServerCredential
	var childB int64
	var name, hash, tunnelHost, hostname string
	var weight, probeInterval, tunnelPort int
	var enabled, exit bool
	if err = f.p.QueryRow(ctx, `SELECT id,name,token_hash,server_weight,enabled,tunnel_public_host,hostname,instance_id,probe_interval_seconds,tunnel_listen_port,tunnel_exit_enabled
		FROM nodes WHERE parent_node_id=$1 AND token=$2`, node, credentialB).Scan(&childB, &name, &hash, &weight, &enabled, &tunnelHost, &hostname, &instance, &probeInterval, &tunnelPort, &exit); err != nil {
		t.Fatal("no server created for the second machine", err)
	}
	if config.Node.GetNodeId() != childB {
		t.Fatalf("join answer names server %d, want %d", config.Node.GetNodeId(), childB)
	}
	if name != "edge-b" || hash != Hash(credentialB) || weight != 1 || !enabled || tunnelHost != "b.example.test" || hostname != "edge-b" || instance != machineB || probeInterval != 11 || tunnelPort != 31234 || !exit {
		t.Fatalf("new server %q weight %d enabled %v host %q instance %q policy %d/%d/%v", name, weight, enabled, tunnelHost, instance, probeInterval, tunnelPort, exit)
	}
	// Joining again before its server reported (the first answer was lost)
	// still says the server is new to the machine.
	if again, err := webSocketJoin(t, endpoint, token, joinReport(machineB, "edge-b", "b.example.test")); err != nil || again.ServerCredential != credentialB || !again.FreshServer || servers() != 2 {
		t.Fatalf("second machine joined again: %v %v", again, err)
	}

	// Over the direct gRPC endpoint, a machine without a hostname whose
	// address another server already uses gets a numbered name and is
	// reached at its reported public IP.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	grpcServer := grpc.NewServer()
	pb.RegisterControlServer(grpcServer, stream)
	go grpcServer.Serve(ln)
	defer grpcServer.Stop()
	if config, err = grpcJoin(t, ln.Addr().String(), token, joinReport(machineC, "", "B.example.test.")); err != nil {
		t.Fatal(err)
	}
	if err = f.p.QueryRow(ctx, "SELECT name,tunnel_public_host FROM nodes WHERE parent_node_id=$1 AND token=$2", node, config.ServerCredential).Scan(&name, &tunnelHost); err != nil || name != "服务器 3" || tunnelHost != "" {
		t.Fatalf("third server %q host %q %v", name, tunnelHost, err)
	}

	// The first machine connects with its credential and binds the server.
	serveReport(t, stream, primaryToken, joinReport(machineA, "edge-a", ""))
	if err = f.p.QueryRow(ctx, "SELECT instance_id,hostname FROM nodes WHERE id=$1", node).Scan(&instance, &hostname); err != nil || instance != machineA || hostname != "edge-a" {
		t.Fatalf("first server not bound: %q %q %v", instance, hostname, err)
	}
	if again := decodeJoinAnswer(t, f.request(f.admin, path, "POST", map[string]any{})); again.Command != command || !again.ExistingNode {
		t.Fatalf("command changed or first server not reported bound: %+v", again)
	}
	// Any server of the node answers with the node's command.
	if viaServer := decodeJoinAnswer(t, f.request(f.admin, fmt.Sprintf("admin/nodes/%d/install-command", childB), "POST", map[string]any{})); viaServer.NodeID != node || viaServer.Command != command {
		t.Fatalf("server's command %+v", viaServer)
	}

	// Old Agents and malformed reports are refused; other tokens stay invalid.
	old := joinReport(Secret(), "edge-old", "")
	old.ProtocolVersion = pb.EnrollmentVersion - 1
	_, err = serveJoin(t, stream, token, old)
	wantCode(t, err, codes.FailedPrecondition, "升级 Agent")
	_, err = serveJoin(t, stream, token, joinReport("too-short", "edge", ""))
	wantCode(t, err, codes.InvalidArgument, "invalid report")
	_, err = serveJoin(t, stream, Secret(), joinReport(Secret(), "edge", ""))
	wantCode(t, err, codes.Unauthenticated, "invalid node token")
	if _, err = webSocketJoin(t, endpoint, token, old); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("old Agent over WebSocket: %v", err)
	}
	if servers() != 3 {
		t.Fatalf("refused joins created servers: %d", servers())
	}

	// Resetting replaces only the join token: joined servers keep working.
	reset := fmt.Sprintf("admin/nodes/%d/join-token/reset", node)
	securityStatus(t, f.request(f.user, reset, "POST", map[string]any{}), 403)
	renewed := decodeJoinAnswer(t, f.request(f.admin, reset, "POST", map[string]any{}))
	next := commandToken(t, renewed.Command)
	if next == token || renewed.NodeID != node || renewed.Command != strings.Replace(command, token, next, 1) {
		t.Fatalf("reset answered %+v", renewed)
	}
	_, err = serveJoin(t, stream, token, joinReport(Secret(), "edge-d", ""))
	wantCode(t, err, codes.Unauthenticated, "invalid node token")
	serveReport(t, stream, credentialB, joinReport(machineB, "edge-b", ""))
	serveReport(t, stream, primaryToken, joinReport(machineA, "edge-a", ""))
	if _, err = serveJoin(t, stream, next, joinReport(Secret(), "edge-d", "")); err != nil || servers() != 4 {
		t.Fatalf("new command did not join: %v (%d servers)", err, servers())
	}
	// A machine that reported with its server and runs the new command gets
	// the same server back, which owns the accounting it holds.
	if again, err := webSocketJoin(t, endpoint, next, joinReport(machineB, "edge-b", "")); err != nil || again.ServerCredential != credentialB || again.FreshServer || servers() != 4 {
		t.Fatalf("reported machine joined again: %v %v", again, err)
	}
	// A join token never becomes the management API key.
	securityStatus(t, f.request(f.admin, "admin/settings/api-key", "POST", map[string]string{"key": next}), 400)
}

func TestNodeJoinLimits(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := t.Context()
	token := Secret()
	var node int64
	// A node whose first server is in use and which has 62 more servers.
	if err := f.p.QueryRow(ctx, `INSERT INTO nodes(name,token,token_hash,instance_id,join_token,join_token_hash)
		VALUES($1,$2,$3,$4,$5,$6) RETURNING id`, Secret(), "", Hash(Secret()), Secret(), token, Hash(token)).Scan(&node); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE parent_node_id=$1", node)
		_, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", node)
	})
	prefix := Secret()[:16]
	if _, err := f.p.Exec(ctx, `INSERT INTO nodes(parent_node_id,name,token_hash) SELECT $1,$2||'-'||g::text,md5($2||g::text) FROM generate_series(1,62) g`, node, prefix); err != nil {
		t.Fatal(err)
	}
	stream := f.s.Stream()
	last := Secret()
	credential, err := serveJoin(t, stream, token, joinReport(last, "", ""))
	if err != nil {
		t.Fatal("64th server refused:", err)
	}
	_, err = serveJoin(t, stream, token, joinReport(Secret(), "", ""))
	wantCode(t, err, codes.ResourceExhausted, "64")
	// A machine that already joined still gets its credential back.
	if again, err := serveJoin(t, stream, token, joinReport(last, "", "")); err != nil || again != credential {
		t.Fatalf("joined machine refused at the limit: %v", err)
	}
	for range maxJoinsPerMinute {
		stream.joins.allow(node, time.Now())
	}
	_, err = serveJoin(t, stream, token, joinReport(last, "", ""))
	wantCode(t, err, codes.ResourceExhausted, "last minute")

	// A joining Agent must report promptly.
	previous := joinReportTimeout
	joinReportTimeout = 50 * time.Millisecond
	t.Cleanup(func() { joinReportTimeout = previous })
	silent := &joinTransport{reports: make(chan *pb.AgentMessage)}
	t.Cleanup(func() { close(silent.reports) })
	wantCode(t, stream.serve(ctx, silent, token, ""), codes.DeadlineExceeded, "no report")
}

func TestNodeJoinCommandNeedsPanelURL(t *testing.T) {
	f := newSecurityFixture(t)
	node, _ := joinFixture(t, f, "")
	path := fmt.Sprintf("admin/nodes/%d/install-command", node)
	w := f.request(f.admin, path, "POST", map[string]any{})
	securityStatus(t, w, 409)
	if !strings.Contains(w.Body.String(), "HTTPS 面板地址") {
		t.Fatalf("missing panel URL explanation: %s", w.Body.String())
	}
	joinToken := func() string {
		var token string
		if err := f.p.QueryRow(t.Context(), "SELECT join_token FROM nodes WHERE id=$1", node).Scan(&token); err != nil {
			t.Fatal(err)
		}
		return token
	}
	if joinToken() != "" {
		t.Fatal("refused command created a join token")
	}
	// A reset still replaces the token, so that a leaked command stops
	// working at once, and says why there is no new command.
	reset := fmt.Sprintf("admin/nodes/%d/join-token/reset", node)
	answer := decodeJoinAnswer(t, f.request(f.admin, reset, "POST", map[string]any{}))
	if answer.Command != "" || !strings.Contains(answer.Warning, "HTTPS 面板地址") || answer.NodeID != node {
		t.Fatalf("reset without a panel URL answered %+v", answer)
	}
	first := joinToken()
	if first == "" {
		t.Fatal("reset without a panel URL kept no join token")
	}
	decodeJoinAnswer(t, f.request(f.admin, reset, "POST", map[string]any{}))
	if again := joinToken(); again == "" || again == first {
		t.Fatal("second reset did not replace the join token")
	}
	// A plain-HTTP panel URL cannot serve the installer's downloads: no
	// command either.
	if _, err := f.p.Exec(t.Context(), `UPDATE site_settings SET config=config||'{"panel_url":"http://192.0.2.10:8080"}'::jsonb WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	securityStatus(t, f.request(f.admin, path, "POST", map[string]any{}), 409)
	if _, err := f.p.Exec(t.Context(), `UPDATE site_settings SET config=config||'{"panel_url":"HTTPS://Panel.Example.test:8443/"}'::jsonb WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	answer = decodeJoinAnswer(t, f.request(f.admin, path, "POST", map[string]any{}))
	if want := joinCommand("https://panel.example.test:8443", joinToken()); answer.Command != want || answer.Warning != "" {
		t.Fatalf("command %q, want %q", answer.Command, want)
	}
	securityStatus(t, f.request(f.admin, "admin/nodes/999999999/install-command", "POST", map[string]any{}), 404)
	release.Version = "dev"
	securityStatus(t, f.request(f.admin, path, "POST", map[string]any{}), 409)
}

// A node created before tokens were kept has only its first server's token
// hash. The first machine joining it gets a new credential for that server.
func TestNodeJoinIssuesTokenForHashOnlyServer(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := t.Context()
	join, oldHash := Secret(), Hash(Secret())
	var node int64
	if err := f.p.QueryRow(ctx, "INSERT INTO nodes(name,token,token_hash,join_token,join_token_hash) VALUES($1,'',$2,$3,$4) RETURNING id",
		Secret(), oldHash, join, Hash(join)).Scan(&node); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", node) })
	credential, err := serveJoin(t, f.s.Stream(), join, joinReport(Secret(), "edge", ""))
	if err != nil || !validNodeToken(credential) {
		t.Fatalf("credential %q, %v", credential, err)
	}
	var token, hash string
	var servers int
	if err = f.p.QueryRow(ctx, "SELECT token,token_hash,(SELECT count(*) FROM nodes WHERE parent_node_id=$1) FROM nodes WHERE id=$1", node).Scan(&token, &hash, &servers); err != nil {
		t.Fatal(err)
	}
	if token != credential || hash != Hash(credential) || hash == oldHash || servers != 0 {
		t.Fatalf("first server token %q hash changed %v, %d new servers", token, hash != oldHash, servers)
	}
}
