package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/wsconn"
	bolt "go.etcd.io/bbolt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// fakePanel speaks the panel's WebSocket control protocol.
type fakePanel struct {
	srv *httptest.Server
	// answer returns the reply to a report, or a refusal (code, message).
	answer      func(token string, r *pb.AgentMessage) (*pb.ControlMessage, codes.Code, string)
	reports     chan *pb.AgentMessage
	tokens      chan string
	connections atomic.Int32
	probes      atomic.Int32
}

func newFakePanel(t *testing.T) *fakePanel {
	t.Helper()
	p := &fakePanel{reports: make(chan *pb.AgentMessage, 256), tokens: make(chan string, 64)}
	p.answer = func(string, *pb.AgentMessage) (*pb.ControlMessage, codes.Code, string) {
		return &pb.ControlMessage{Revision: 1, Node: &pb.NodeConfig{NodeId: 1, Enabled: true}}, codes.OK, ""
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/agent/probe", func(w http.ResponseWriter, r *http.Request) {
		p.probes.Add(1)
		wsconn.Accept(w, r, wsconn.AcceptOptions{}, func(ws *wsconn.Conn) { _ = wsconn.SendText(ws, "nekopass-control") })
	})
	mux.HandleFunc("GET /api/v1/agent/connect", func(w http.ResponseWriter, r *http.Request) {
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		wsconn.Accept(w, r, wsconn.AcceptOptions{MaxMessage: maxControlSize}, func(ws *wsconn.Conn) {
			p.connections.Add(1)
			select {
			case p.tokens <- token:
			default:
			}
			for {
				data, _, err := wsconn.Receive(ws)
				if err != nil {
					return
				}
				report := &pb.AgentMessage{}
				if proto.Unmarshal(data, report) != nil {
					return
				}
				select {
				case p.reports <- report:
				default:
				}
				config, code, message := p.answer(token, report)
				if code != codes.OK {
					refusal, _ := json.Marshal(map[string]any{"code": int(code), "message": message})
					_ = wsconn.SendText(ws, string(refusal))
					return
				}
				out, _ := proto.Marshal(config)
				if wsconn.SendBinary(ws, out) != nil {
					return
				}
			}
		})
	})
	p.srv = httptest.NewServer(mux)
	t.Cleanup(p.srv.Close)
	return p
}

func (p *fakePanel) endpoint() string { return strings.Replace(p.srv.URL, "http://", "ws://", 1) }

func (p *fakePanel) awaitReport(t *testing.T, predicate func(*pb.AgentMessage) bool) *pb.AgentMessage {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case r := <-p.reports:
			if predicate(r) {
				return r
			}
		case <-deadline:
			t.Fatal("expected report not received")
		}
	}
}

func TestAgentConnectsThroughPanelWebSocket(t *testing.T) {
	_, e := resilienceEngine(t)
	e.SetIdentity("203.0.113.7", "", "")
	panel := newFakePanel(t)
	runAgent(t, e, panel.endpoint())
	report := panel.awaitReport(t, func(r *pb.AgentMessage) bool { return r.AppliedRevision == 1 })
	if report.ProtocolVersion != pb.CurrentVersion || report.Hostname == "" || report.ConnectHost != "203.0.113.7" {
		t.Fatalf("report lacks identity: version %d hostname %q connect host %q", report.ProtocolVersion, report.Hostname, report.ConnectHost)
	}
	if token := <-panel.tokens; token != "fixture-node-token" {
		t.Fatalf("panel saw token %q", token)
	}
}

func TestWebSocketRefusalBecomesStatus(t *testing.T) {
	panel := newFakePanel(t)
	panel.answer = func(string, *pb.AgentMessage) (*pb.ControlMessage, codes.Code, string) {
		return nil, codes.Unauthenticated, "invalid node token"
	}
	stream, err := dialControl(context.Background(), panel.endpoint(), "any-token")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if err = stream.Send(&pb.AgentMessage{}); err != nil {
		t.Fatal(err)
	}
	_, err = stream.Recv()
	if err == nil || !strings.Contains(err.Error(), "invalid node token") || status.Code(err) != codes.Unauthenticated {
		t.Fatalf("refusal surfaced as %v", err)
	}
}

// A machine installed with its node's join token receives its own credential,
// stores it, and reconnects with it. The join answer is never applied.
func TestJoinTokenIsExchangedForAStoredCredential(t *testing.T) {
	state, e := resilienceEngine(t)
	panel := newFakePanel(t)
	var mu sync.Mutex
	configs := 0
	panel.answer = func(token string, r *pb.AgentMessage) (*pb.ControlMessage, codes.Code, string) {
		mu.Lock()
		defer mu.Unlock()
		switch token {
		case "node-join-token":
			return &pb.ControlMessage{ServerCredential: "server-own-credential"}, codes.OK, ""
		case "server-own-credential":
			configs++
			return &pb.ControlMessage{Revision: 7, Node: &pb.NodeConfig{NodeId: 3, Enabled: true}}, codes.OK, ""
		}
		return nil, codes.Unauthenticated, "invalid node token"
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, e, panel.endpoint(), "node-join-token") }()
	defer func() {
		cancel()
		<-done
	}()
	panel.awaitReport(t, func(r *pb.AgentMessage) bool { return r.AppliedRevision == 7 })
	stored, err := state.Credential("node-join-token")
	if err != nil || stored != "server-own-credential" {
		t.Fatalf("credential not stored: %q %v", stored, err)
	}
	if first, second := <-panel.tokens, <-panel.tokens; first != "node-join-token" || second != "server-own-credential" {
		t.Fatalf("tokens used: %q then %q", first, second)
	}
}

func TestRefusedCredentialFallsBackToInstalledToken(t *testing.T) {
	state, e := resilienceEngine(t)
	if err := state.SaveCredential("deleted-server-credential", "fixture-node-token"); err != nil {
		t.Fatal(err)
	}
	panel := newFakePanel(t)
	panel.answer = func(token string, r *pb.AgentMessage) (*pb.ControlMessage, codes.Code, string) {
		switch token {
		case "fixture-node-token": // runAgent installs this token
			return &pb.ControlMessage{ServerCredential: "new-server-credential"}, codes.OK, ""
		case "new-server-credential":
			return &pb.ControlMessage{Revision: 9, Node: &pb.NodeConfig{NodeId: 3, Enabled: true}}, codes.OK, ""
		}
		return nil, codes.Unauthenticated, "invalid node token"
	}
	runAgent(t, e, panel.endpoint())
	panel.awaitReport(t, func(r *pb.AgentMessage) bool { return r.AppliedRevision == 9 })
	if stored, _ := state.Credential("fixture-node-token"); stored != "new-server-credential" {
		t.Fatalf("stored credential %q", stored)
	}
}

// An endpoint the panel advertises is checked without leaving the working
// session; an unreachable one is avoided, a reachable one adopted.
func TestAdvertisedEndpointIsProbedBeforeSwitching(t *testing.T) {
	_, e := resilienceEngine(t)
	panel := newFakePanel(t)
	dead, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	unreachable := "ws://" + dead.Addr().String()
	dead.Close()
	var advertise atomic.Value
	advertise.Store(unreachable)
	panel.answer = func(string, *pb.AgentMessage) (*pb.ControlMessage, codes.Code, string) {
		return &pb.ControlMessage{Revision: 1, Node: &pb.NodeConfig{NodeId: 1, Enabled: true}, ControlEndpoint: advertise.Load().(string)}, codes.OK, ""
	}
	runAgent(t, e, panel.endpoint())
	panel.awaitReport(t, func(r *pb.AgentMessage) bool { return r.AppliedRevision == 1 })
	time.Sleep(2 * time.Second)
	if n := panel.connections.Load(); n != 1 {
		t.Fatalf("unreachable endpoint interrupted the session: %d connections", n)
	}
	// A second address of the same panel is reachable: the Agent moves there.
	other := strings.Replace(panel.endpoint(), "127.0.0.1", "localhost", 1)
	advertise.Store(other)
	deadline := time.Now().Add(10 * time.Second)
	for panel.connections.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if panel.connections.Load() < 2 || panel.probes.Load() == 0 {
		t.Fatalf("reachable endpoint not adopted: %d connections, %d probes", panel.connections.Load(), panel.probes.Load())
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got, err := e.redirectedControlEndpoint(panel.endpoint()); err == nil && got == other {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("adopted endpoint not remembered")
}

func TestValidControlEndpoints(t *testing.T) {
	for endpoint, want := range map[string]bool{
		"wss://ny333.fluxapi.pro":          true,
		"wss://panel.example.test:8443":    true,
		"ws://192.0.2.1:8080/panel":        true,
		"https://panel.example.test:9443":  true,
		"http://192.0.2.1:9443":            true,
		"wss://panel.example.test/":        false,
		"wss://user@panel.example.test":    false,
		"wss://panel.example.test?x=1":     false,
		"wss://panel.example.test:99999":   false,
		"https://panel.example.test":       false,
		"ftp://panel.example.test:21":      false,
		"wss://panel.example.test/a b":     false,
		"wss://panel.example.test/#anchor": false,
	} {
		if got := validControlEndpoint(endpoint) == nil; got != want {
			t.Errorf("validControlEndpoint(%q) = %v, want %v", endpoint, got, want)
		}
	}
}

// A machine whose token is switched back to a node it served before gets
// that server's credential with fresh_server unset, while it holds the
// accounting of the server it served since: that accounting is archived at
// the next start, not reported to the old server.
func TestJoiningAnotherServerThanTheStoredCredentialResetsTheState(t *testing.T) {
	state, e := resilienceEngine(t)
	if err := state.SaveCredential("second-server-credential", "second-node-join-token"); err != nil {
		t.Fatal(err)
	}
	if err := state.SaveUser(424242, DiskUser{Issued: 1000, Spent: 100, Traffic: 80, Charged: 80, Metered: true}); err != nil {
		t.Fatal(err)
	}
	panel := newFakePanel(t)
	panel.answer = func(token string, r *pb.AgentMessage) (*pb.ControlMessage, codes.Code, string) {
		if token == "first-node-join-token" {
			return &pb.ControlMessage{ServerCredential: "first-server-credential"}, codes.OK, ""
		}
		return nil, codes.Unauthenticated, "invalid node token"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := Run(ctx, e, panel.endpoint(), "first-node-join-token"); !errors.Is(err, ErrStateReset) {
		t.Fatalf("Run ended with %v, want ErrStateReset", err)
	}
	if got, _ := state.Credential("first-node-join-token"); got != "first-server-credential" {
		t.Fatalf("credential %q", got)
	}
	if reason := resetRequest(t, state); reason != "join" {
		t.Fatalf("reset request %q", reason)
	}
}

func resetRequest(t *testing.T, s *State) string {
	t.Helper()
	var reason string
	if err := s.db.View(func(tx *bolt.Tx) error {
		reason = string(tx.Bucket([]byte("meta")).Get([]byte("reset_pending")))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return reason
}

// The join answer names the server; the stored configuration names the
// server whose accounting the state holds. Another server resets the state
// even when the panel does not call it new and no credential is stored (a
// refused one was dropped); the same server keeps it.
func TestJoinAnswerServerIDDecidesTheReset(t *testing.T) {
	for _, tc := range []struct {
		name   string
		joined int64
		reset  bool
	}{{"another server", 9, true}, {"the same server", 7, false}} {
		t.Run(tc.name, func(t *testing.T) {
			state, e := resilienceEngine(t)
			if err := state.SaveConfig(&pb.ControlMessage{Revision: 3, Node: &pb.NodeConfig{NodeId: 7, Enabled: true}}); err != nil {
				t.Fatal(err)
			}
			if err := state.SaveUser(424242, DiskUser{Issued: 1000, Spent: 100, Traffic: 80, Charged: 80, Metered: true}); err != nil {
				t.Fatal(err)
			}
			panel := newFakePanel(t)
			panel.answer = func(token string, r *pb.AgentMessage) (*pb.ControlMessage, codes.Code, string) {
				switch token {
				case "node-join-token":
					return &pb.ControlMessage{ServerCredential: "joined-server-credential", Node: &pb.NodeConfig{NodeId: tc.joined}}, codes.OK, ""
				case "joined-server-credential":
					return &pb.ControlMessage{Revision: 4, Node: &pb.NodeConfig{NodeId: tc.joined, Enabled: true}}, codes.OK, ""
				}
				return nil, codes.Unauthenticated, "invalid node token"
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- Run(ctx, e, panel.endpoint(), "node-join-token") }()
			if tc.reset {
				if err := <-done; !errors.Is(err, ErrStateReset) {
					t.Fatalf("Run ended with %v, want ErrStateReset", err)
				}
				if reason := resetRequest(t, state); reason != "join" {
					t.Fatalf("reset request %q", reason)
				}
				return
			}
			panel.awaitReport(t, func(r *pb.AgentMessage) bool { return r.AppliedRevision == 4 })
			cancel()
			<-done
			if reason := resetRequest(t, state); reason != "" {
				t.Fatalf("state reset for its own server: %q", reason)
			}
		})
	}
}

// Server IDs are numbered per panel: the same ID from another panel's join
// does not keep accounting that a different credential stands for.
func TestEqualServerIDFromAnotherPanelStillResets(t *testing.T) {
	state, e := resilienceEngine(t)
	if err := state.SaveConfig(&pb.ControlMessage{Revision: 3, Node: &pb.NodeConfig{NodeId: 1, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	if err := state.SaveCredential("first-panel-credential", "first-panel-join-token"); err != nil {
		t.Fatal(err)
	}
	if err := state.SaveUser(424242, DiskUser{Issued: 1000, Spent: 100, Traffic: 80, Charged: 80, Metered: true}); err != nil {
		t.Fatal(err)
	}
	panel := newFakePanel(t)
	panel.answer = func(token string, r *pb.AgentMessage) (*pb.ControlMessage, codes.Code, string) {
		if token == "second-panel-join-token" {
			return &pb.ControlMessage{ServerCredential: "second-panel-credential", Node: &pb.NodeConfig{NodeId: 1}}, codes.OK, ""
		}
		return nil, codes.Unauthenticated, "invalid node token"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := Run(ctx, e, panel.endpoint(), "second-panel-join-token"); !errors.Is(err, ErrStateReset) {
		t.Fatalf("Run ended with %v, want ErrStateReset", err)
	}
}
