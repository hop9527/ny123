package control

import (
	"context"
	"encoding/json"
	"net"
	"testing"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

// Without a direct host nodes connect through the panel URL, but the control
// port stays open for nodes that still use their saved direct endpoint.
func TestAgentListenerWithoutDirectHostKeepsServingSavedEndpoints(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := &agentListener{listener: ln, address: ln.Addr().String()}
	t.Cleanup(func() { l.Close() })
	s := New(nil)
	s.agentListener = l
	l.plan, err = l.prepare(SystemSettings{PanelURL: "https://panel.example.test", AgentHost: "203.0.113.9", AgentPort: 9443, AgentTransport: "tls"})
	if err != nil || s.advertisedEndpoint(pb.CurrentVersion) != "https://203.0.113.9:9443" {
		t.Fatal("direct endpoint not advertised", s.advertisedEndpoint(pb.CurrentVersion), err)
	}

	panelOnly, err := l.prepare(SystemSettings{PanelURL: "https://panel.example.test", AgentPort: 9443, AgentTransport: "tls"})
	if err != nil || panelOnly.endpoint != "" || panelOnly.panelEndpoint != "wss://panel.example.test" || panelOnly.address != l.address {
		t.Fatalf("plan without a direct host: %+v %v", panelOnly, err)
	}
	if err := l.apply(panelOnly); err != nil {
		t.Fatal(err)
	}
	if got := s.advertisedEndpoint(pb.PanelTransportVersion); got != "wss://panel.example.test" {
		t.Fatalf("panel URL not advertised: %q", got)
	}
	// Older Agents cannot use the panel URL and keep their saved endpoint.
	if got := s.advertisedEndpoint(pb.PanelTransportVersion - 1); got != "" {
		t.Fatalf("older Agent redirected to %q", got)
	}
	accepted := make(chan error, 1)
	go func() {
		c, err := l.Accept()
		if err == nil {
			c.Close()
		}
		accepted <- err
	}()
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal("control port closed:", err)
	}
	c.Close()
	if err := <-accepted; err != nil {
		t.Fatal(err)
	}
}

// Saving the settings without a direct host keeps the control port and the
// sessions on it; only Agents that can use the panel URL are moved there.
func TestSavingWithoutDirectHostKeepsControlSessions(t *testing.T) {
	f := newSecurityFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var original []byte
	if err := f.p.QueryRow(ctx, "SELECT config FROM site_settings WHERE id=1").Scan(&original); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = f.p.Exec(context.Background(), "UPDATE site_settings SET config=$1 WHERE id=1", original)
	})
	v := defaultSettings()
	v.PanelURL = "https://panel.example.test"
	v.AgentTransport = "plain"
	data, _ := json.Marshal(v)
	if _, err := f.p.Exec(ctx, "UPDATE site_settings SET config=$1 WHERE id=1", data); err != nil {
		t.Fatal(err)
	}
	ln, creds, err := f.s.StartAgentListener(ctx, "127.0.0.1:0", "", "")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer(grpc.Creds(creds))
	pb.RegisterControlServer(srv, f.s.Stream())
	go srv.Serve(ln)
	defer srv.Stop()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	v.AgentHost, v.AgentPort = "localhost", mustPort(t, port)
	securityStatus(t, f.request(f.admin, "admin/settings", "PUT", v), 200)
	direct := "http://localhost:" + port

	client, err := grpc.NewClient("127.0.0.1:"+port, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	type session struct {
		stream pb.Control_ConnectClient
		report *pb.AgentMessage
	}
	connect := func(protocol int32) session {
		t.Helper()
		token := Secret()
		var node int64
		if err := f.p.QueryRow(ctx, "INSERT INTO nodes(name,token_hash,token) VALUES($1,$2,$3) RETURNING id", Secret(), Hash(token), token).Scan(&node); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", node) })
		stream, err := pb.NewControlClient(client).Connect(metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token))
		if err != nil {
			t.Fatal(err)
		}
		return session{stream, &pb.AgentMessage{InstanceId: Secret(), ProtocolVersion: protocol, AgentVersion: "dev"}}
	}
	exchange := func(s session) string {
		t.Helper()
		if err := s.stream.Send(s.report); err != nil {
			t.Fatal(err)
		}
		answer, err := s.stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		return answer.ControlEndpoint
	}
	legacy, current := connect(12), connect(pb.CurrentVersion)
	if got := exchange(legacy); got != direct {
		t.Fatalf("legacy Agent offered %q", got)
	}
	if got := exchange(current); got != direct {
		t.Fatalf("current Agent offered %q", got)
	}

	v.AgentHost = ""
	securityStatus(t, f.request(f.admin, "admin/settings", "PUT", v), 200)
	if got := exchange(legacy); got != "" {
		t.Fatalf("legacy Agent moved to %q", got)
	}
	if got := exchange(current); got != "wss://panel.example.test" {
		t.Fatalf("current Agent offered %q, want the panel URL", got)
	}
	// New sessions still reach the control port.
	if got := exchange(connect(12)); got != "" {
		t.Fatalf("new legacy session offered %q", got)
	}
}
