package control

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/release"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// A node's connect command carries its join token. Every machine that runs
// it presents that token on its first connection; the panel answers with the
// machine's own server credential and ends the stream, and the Agent
// reconnects with that credential. Machines never share a credential, so
// replacing the join token only stops the old command from adding servers.

const (
	// maxNodeServers bounds the servers of one node, its first one included.
	maxNodeServers = 64
	// maxJoinsPerMinute bounds join attempts per node in this process.
	maxJoinsPerMinute = 20
)

// Variables so tests can shorten them.
var (
	// joinReportTimeout bounds the wait for a joining Agent's first report.
	joinReportTimeout = 15 * time.Second
	// primaryClaimTTL is how long the machine given a node's unused first
	// server keeps it reserved while it reconnects with that credential.
	primaryClaimTTL = 10 * time.Minute
)

var (
	errJoinTokenChanged = errors.New("join token changed")
	errNodeServersFull  = errors.New("node server limit reached")
)

// joinCommand is a node's connect command. Run as root on a server, it
// installs the Agent from the panel and joins the machine to the node.
func joinCommand(panel, token string) string {
	return "bash <(curl -fsSL " + shellQuote(panel+"/install.sh") + ") -t " + shellQuote(token) + " -u " + shellQuote(panel)
}

// joinPanelURL is the panel URL a connect command installs from and connects
// through: the saved panel URL without its trailing slash. The installer and
// the Agent come from this panel's own source build. HTTPS is required; an
// http:// panel URL is accepted only when this request itself came over plain
// HTTP, as on a test panel without TLS.
func (s *Server) joinPanelURL(v SystemSettings, r *http.Request) (string, error) {
	if !release.ValidCommit(release.Version) {
		return "", errors.New("请先从 hop9527/ny123 部署面板和节点下载文件")
	}
	panel := strings.TrimRight(v.PanelURL, "/")
	if panelControlEndpoint(panel) != "" && (httpsURL(panel, true) || panelURL(panel) && !s.requestHTTPS(r)) {
		return panel, nil
	}
	return "", errors.New("请在系统设置中填写节点可以访问的 HTTPS 面板地址")
}

// nodeJoinCommand answers a node's connect command, creating the node's join
// token on first use; reset replaces the token. {id} may be any server of the
// node.
func (s *Server) nodeJoinCommand(w http.ResponseWriter, r *http.Request, reset bool) {
	if !admin(w, r) {
		return
	}
	id, ok := resourceID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	v, err := s.readSettings(ctx)
	if err != nil {
		s.dbError(w, err)
		return
	}
	panel, err := s.joinPanelURL(v, r)
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		s.dbError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var node int64
	var token string
	var bound bool
	err = tx.QueryRow(ctx, `SELECT p.id,p.join_token,p.instance_id<>'' OR p.last_seen IS NOT NULL
		FROM nodes s JOIN nodes p ON p.id=COALESCE(s.parent_node_id,s.id) WHERE s.id=$1 FOR UPDATE OF p`, id).Scan(&node, &token, &bound)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "节点不存在")
		return
	}
	if err != nil {
		s.dbError(w, err)
		return
	}
	if token == "" || reset {
		if token, err = newServerToken(ctx, tx); err == nil {
			_, err = tx.Exec(ctx, "UPDATE nodes SET join_token=$2,join_token_hash=$3 WHERE id=$1", node, token, Hash(token))
		}
		if err != nil {
			s.dbError(w, err)
			return
		}
	}
	if err = tx.Commit(ctx); err != nil {
		s.dbError(w, err)
		return
	}
	if reset {
		slog.Info("node join token reset", "node_id", node, "admin_id", current(r).ID)
	}
	writeJSON(w, 200, map[string]any{"command": joinCommand(panel, token), "node_id": node, "existing_node": bound})
}

func (s *Server) resetNodeJoinToken(w http.ResponseWriter, r *http.Request) {
	s.nodeJoinCommand(w, r, true)
}

// newServerToken returns a fresh credential that is no server's token, no
// node's join token and not the management API key.
func newServerToken(ctx context.Context, tx pgx.Tx) (string, error) {
	for range 4 {
		token := Secret()
		var taken bool
		err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM nodes WHERE token_hash=$1 OR (join_token_hash=$1 AND join_token_hash<>''))
			OR EXISTS(SELECT 1 FROM site_settings WHERE api_key_hash=$1)`, Hash(token)).Scan(&taken)
		if err != nil || !taken {
			return token, err
		}
	}
	return "", errors.New("no unused credential generated")
}

// enroll serves a stream whose token is no server's credential. A node's join
// token gets the joining machine its own credential; anything else is refused.
func (s *StreamServer) enroll(ctx context.Context, stream nodeTransport, token, peerIP string) error {
	var node int64
	err := s.Server.Pool.QueryRow(ctx, "SELECT id FROM nodes WHERE join_token_hash=$1 AND join_token_hash<>'' AND parent_node_id IS NULL", Hash(token)).Scan(&node)
	if errors.Is(err, pgx.ErrNoRows) {
		return status.Error(codes.Unauthenticated, "invalid node token")
	}
	if err != nil {
		return controlStoreError(err)
	}
	report, err := firstReport(ctx, stream)
	if err != nil {
		return err
	}
	if report.ProtocolVersion < pb.EnrollmentVersion {
		return status.Error(codes.FailedPrecondition, fmt.Sprintf("对接命令需要新版 Agent，请升级 Agent 后重试 (upgrade the Agent to protocol v%d or newer to join a node with its connect command)", pb.EnrollmentVersion))
	}
	if len(report.InstanceId) < 16 || len(report.InstanceId) > 128 {
		return status.Error(codes.InvalidArgument, "invalid report")
	}
	if !s.joins.allow(node, time.Now()) {
		return status.Error(codes.ResourceExhausted, fmt.Sprintf("more than %d servers tried to join this node in the last minute; retrying later", maxJoinsPerMinute))
	}
	joined, err := s.Server.joinNode(ctx, node, token, report, &s.joins)
	switch {
	case errors.Is(err, errJoinTokenChanged):
		return status.Error(codes.Unauthenticated, "invalid node token")
	case errors.Is(err, errNodeServersFull):
		return status.Error(codes.ResourceExhausted, fmt.Sprintf("此节点已有 %d 台服务器，无法再加入 (the node already has %d servers)", maxNodeServers, maxNodeServers))
	case err != nil:
		return controlStoreError(err)
	}
	slog.Info("server joined node", "node_id", node, "server_id", joined.id, "hostname", reportedHostname(report.Hostname), "created", joined.created, "peer_ip", peerIP)
	// The answer carries no configuration: the Agent stores the credential
	// and reconnects with it at once.
	return stream.Send(&pb.ControlMessage{ServerCredential: joined.token})
}

// firstReport waits for a joining Agent's first report. Recv blocks until the
// transport ends, which happens once serve returns.
func firstReport(ctx context.Context, stream nodeTransport) (*pb.AgentMessage, error) {
	type received struct {
		report *pb.AgentMessage
		err    error
	}
	done := make(chan received, 1)
	go func() {
		report, err := stream.Recv()
		done <- received{report, err}
	}()
	timer := time.NewTimer(joinReportTimeout)
	defer timer.Stop()
	select {
	case got := <-done:
		return got.report, got.err
	case <-timer.C:
		return nil, status.Error(codes.DeadlineExceeded, "no report received")
	case <-ctx.Done():
		return nil, status.Error(codes.Canceled, "connection closed")
	}
}
