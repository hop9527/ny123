package agent

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	bolt "go.etcd.io/bbolt"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

func resilienceEngine(t *testing.T) (*State, *Engine) {
	t.Helper()
	state, err := OpenState(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	e, err := NewEngine(state, 100)
	if err != nil {
		state.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		e.Close()
		state.Close()
	})
	return state, e
}

func committedTx(t *testing.T, s *State) int {
	t.Helper()
	var id int
	if err := s.db.View(func(tx *bolt.Tx) error { id = tx.ID(); return nil }); err != nil {
		t.Fatal(err)
	}
	return id
}

func usageOf(r *pb.AgentMessage, user int64) *pb.Usage {
	for _, u := range r.Usage {
		if u.UserId == user {
			return u
		}
	}
	return nil
}

// While the panel is unreachable it cannot issue allowance again, so an idle
// user must keep what the node already holds for the user's return.
func TestIdleAllowanceKeptWhilePanelUnreachable(t *testing.T) {
	_, e := resilienceEngine(t)
	if err := e.Apply(&pb.ControlMessage{Revision: 1, Users: []*pb.UserPolicy{{Id: 7, Enabled: true, Issued: 64 << 20}}}); err != nil {
		t.Fatal(err)
	}
	a := e.users[7]
	a.mu.Lock()
	a.wanted = time.Now().Add(-time.Minute)
	a.mu.Unlock()
	for range 3 {
		r, err := e.reportUsage(false)
		if err != nil {
			t.Fatal(err)
		}
		if u := usageOf(r, 7); u == nil || u.Released != 0 {
			t.Fatalf("idle allowance released without the panel: %v", u)
		}
	}
	if n, err := a.tryTake(1 << 20); n != 1<<20 || err != nil {
		t.Fatalf("returning user found no allowance: %d %v", n, err)
	}
	a.mu.Lock()
	a.wanted = time.Now().Add(-time.Minute)
	a.mu.Unlock()
	r, err := e.reportUsage(true)
	if err != nil {
		t.Fatal(err)
	}
	if u := usageOf(r, 7); u == nil || u.Released != 64<<20-ReservationBlock {
		t.Fatalf("idle allowance not returned while the panel answers: %v", u)
	}
}

func TestApplyFailureIsReportedAndClearedByNextConfiguration(t *testing.T) {
	_, e := resilienceEngine(t)
	if err := e.Apply(&pb.ControlMessage{Revision: 1, Node: &pb.NodeConfig{NodeId: 1, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	bad := &pb.ControlMessage{Revision: 2, Node: &pb.NodeConfig{NodeId: 1, Enabled: true, SecurityConfigured: true, TargetDenyCidrs: []string{"not-a-network"}}}
	if err := e.Apply(bad); err == nil {
		t.Fatal("malformed target policy accepted")
	}
	r, err := e.Report()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(r.Error, "apply failed: ") || r.AppliedRevision != 1 {
		t.Fatalf("failure not reported to the panel: error %q revision %d", r.Error, r.AppliedRevision)
	}
	if err := e.Apply(&pb.ControlMessage{Revision: 3, Node: &pb.NodeConfig{NodeId: 1, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	if r, err = e.Report(); err != nil || r.Error != "" || r.AppliedRevision != 3 {
		t.Fatalf("recovered configuration still reported as failed: %q %d %v", r.GetError(), r.GetAppliedRevision(), err)
	}
}

// An Agent that cannot apply a configuration must still be able to update to
// a version that can.
func TestUpdateRequestHandledEvenWhenConfigurationIsRejected(t *testing.T) {
	_, e := resilienceEngine(t)
	dir := t.TempDir()
	if err := e.SetUpdateDirectory(dir); err != nil {
		t.Fatal(err)
	}
	bad := &pb.ControlMessage{Revision: 2, Update: &pb.UpdateRequest{Generation: 1, Version: "v0.10.0"}, Node: &pb.NodeConfig{NodeId: 1, Enabled: true, SecurityConfigured: true, TargetDenyCidrs: []string{"not-a-network"}}}
	if err := e.Apply(bad); err == nil {
		t.Fatal("malformed target policy accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "update-request.json")); err != nil {
		t.Fatal("update request dropped with the rejected configuration:", err)
	}
}

func TestQuotaEpochRegressionBlocksOnlyThatUser(t *testing.T) {
	_, e := resilienceEngine(t)
	if err := e.Apply(&pb.ControlMessage{Revision: 1, Users: []*pb.UserPolicy{{Id: 7, Enabled: true, Issued: 1000, QuotaEpoch: 2}, {Id: 8, Enabled: true, Issued: 1000}}}); err != nil {
		t.Fatal(err)
	}
	if err := e.Apply(&pb.ControlMessage{Revision: 2, Users: []*pb.UserPolicy{{Id: 7, Enabled: true, Issued: 1000, QuotaEpoch: 1}, {Id: 8, Enabled: true, Issued: 2000}}}); err != nil {
		t.Fatal(err)
	}
	if e.users[7].valid() || e.users[7].disk.Epoch != 2 {
		t.Fatal("user with a regressed quota period still served or its newer state replaced")
	}
	if !e.users[8].valid() || e.users[8].disk.Issued != 2000 {
		t.Fatal("other users stopped receiving configuration")
	}
	r, err := e.Report()
	if err != nil {
		t.Fatal(err)
	}
	// Everything except the named user was applied.
	if !strings.Contains(r.Error, "user 7: quota epoch regressed") || r.AppliedRevision != 2 {
		t.Fatalf("regression not reported: %q revision %d", r.Error, r.AppliedRevision)
	}
}

func TestScopedSyncErrors(t *testing.T) {
	for message, want := range map[string]bool{
		"rule 12: listen tcp :80: bind: address already in use":                 true,
		"UDP rule 3: listen udp :53: bind: permission denied":                   true,
		"TLS rule 9: SNI unavailable":                                           true,
		"user 7: quota epoch regressed":                                         true,
		"tunnel: listen tcp :443: bind: address already in use":                 false,
		"TLS inbound 4: control configuration does not support SNI passthrough": false,
		"certificate validation port unavailable":                               false,
		"rule : missing id":                                                     false,
		"rules 5: plural":                                                       false,
	} {
		if got := scopedSyncError(message); got != want {
			t.Errorf("scopedSyncError(%q) = %v, want %v", message, got, want)
		}
	}
}

func TestCheckpointSkipsCommitWhenNothingChanged(t *testing.T) {
	state, e := resilienceEngine(t)
	if err := e.Apply(&pb.ControlMessage{Revision: 1, Users: []*pb.UserPolicy{{Id: 7, Enabled: true, Issued: 1000}}}); err != nil {
		t.Fatal(err)
	}
	if n, err := e.users[7].tryTake(10); n != 10 || err != nil {
		t.Fatal(n, err)
	}
	if _, err := e.reportUsage(false); err != nil {
		t.Fatal(err)
	}
	before := committedTx(t, state)
	for range 3 {
		if _, err := e.reportUsage(false); err != nil {
			t.Fatal(err)
		}
	}
	if after := committedTx(t, state); after != before {
		t.Fatalf("unchanged usage committed %d more times", after-before)
	}
	e.users[7].count(10)
	if _, err := e.reportUsage(false); err != nil {
		t.Fatal(err)
	}
	if committedTx(t, state) == before {
		t.Fatal("changed usage not committed")
	}
	users, err := state.LoadUsers()
	if err != nil || users[7].Traffic != 10 || users[7].Spent != 1000 || users[7].Issued != 1000 {
		t.Fatalf("checkpoint lost usage: %+v %v", users[7], err)
	}
}

// The panel raises a user's issued allowance whenever an active user uses up
// a block; that alone must not rewrite the stored configuration.
func TestSaveConfigIgnoresIssuedAllowance(t *testing.T) {
	state, err := OpenState(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	config := &pb.ControlMessage{Revision: 3, Users: []*pb.UserPolicy{{Id: 7, Enabled: true, Issued: 1000, SpeedBps: 5}}, Rules: []*pb.Rule{{Id: 9, UserId: 7, ListenPort: 1234}}}
	if err := state.SaveConfig(config); err != nil {
		t.Fatal(err)
	}
	before := committedTx(t, state)
	raised := proto.Clone(config).(*pb.ControlMessage)
	raised.Users[0].Issued = 5000
	if err := state.SaveConfig(raised); err != nil {
		t.Fatal(err)
	}
	if committedTx(t, state) != before {
		t.Fatal("configuration rewritten for an allowance top-up")
	}
	if raised.Users[0].Issued != 5000 || config.Users[0].Issued != 1000 {
		t.Fatal("SaveConfig modified the caller's configuration")
	}
	loaded, err := state.Config()
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Users) != 1 || loaded.Users[0].Issued != 0 || loaded.Users[0].SpeedBps != 5 || len(loaded.Rules) != 1 || loaded.Rules[0].ListenPort != 1234 {
		t.Fatalf("stored configuration wrong: %v", loaded)
	}
}

func TestUnconfirmedControlRedirectFallsBackAndIsAvoided(t *testing.T) {
	state, err := OpenState(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	e := &Engine{state: state}
	clock := time.Unix(1_000_000, 0)
	now := func() time.Time { return clock }
	origin, wrong, good := "http://control.example.test:9443", "https://wrong.example.test:9443", "http://good.example.test:9443"
	c := newControlEndpoints(origin, origin, now)
	c.redirect(wrong)
	for range 3 {
		clock = clock.Add(5 * time.Second)
		c.ended(false)
	}
	if c.current != wrong {
		t.Fatal("redirect abandoned before its trial period")
	}
	clock = clock.Add(20 * time.Second)
	c.ended(false)
	if c.current != origin || c.trial {
		t.Fatalf("unreachable redirect kept: current %q", c.current)
	}
	if got, err := e.redirectedControlEndpoint(origin); err != nil || got != origin {
		t.Fatal("unconfirmed redirect persisted", got, err)
	}
	if c.follow(wrong) {
		t.Fatal("failed endpoint followed again at once")
	}
	clock = clock.Add(redirectRetryMin + time.Second)
	if !c.follow(wrong) {
		t.Fatal("failed endpoint never retried")
	}
	c.redirect(wrong)
	for range 4 {
		clock = clock.Add(10 * time.Second)
		c.ended(false)
	}
	if c.current != origin || c.avoid[wrong].wait != 2*redirectRetryMin {
		t.Fatalf("repeated failure not backed off: %q %v", c.current, c.avoid[wrong].wait)
	}
	c.redirect(good)
	if err := c.established(e); err != nil {
		t.Fatal(err)
	}
	if got, err := e.redirectedControlEndpoint(origin); err != nil || got != good || c.trusted != good || c.trial {
		t.Fatal("confirmed redirect not persisted", got, err)
	}
}

// A remembered endpoint that stops working must not strand the node when the
// endpoint it was installed with still reaches the panel.
func TestRememberedControlEndpointFallsBackToOrigin(t *testing.T) {
	state, err := OpenState(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	e := &Engine{state: state}
	clock := time.Unix(1_000_000, 0)
	origin, saved := "http://control.example.test:9443", "http://retired.example.test:9443"
	c := newControlEndpoints(origin, saved, func() time.Time { return clock })
	clock = clock.Add(5 * time.Minute)
	c.ended(false)
	if c.current != saved {
		t.Fatal("remembered endpoint abandoned too early")
	}
	clock = clock.Add(originFallbackAfter)
	c.ended(false)
	if c.current != origin || !c.trial {
		t.Fatalf("installed endpoint not tried: %q", c.current)
	}
	for range 3 {
		clock = clock.Add(15 * time.Second)
		c.ended(false)
	}
	if c.current != saved || !c.follow(origin) {
		t.Fatal("failed origin retry did not return to the remembered endpoint")
	}
	// A long session through the remembered endpoint proves it works; its
	// first failure afterwards is not a reason to leave it.
	clock = clock.Add(2 * originFallbackAfter)
	c.ended(true)
	clock = clock.Add(time.Second)
	c.ended(false)
	if c.current != saved {
		t.Fatal("left a working endpoint after one failure")
	}
	clock = clock.Add(originFallbackAfter)
	c.ended(false)
	if err := c.established(e); err != nil {
		t.Fatal(err)
	}
	if got, err := e.redirectedControlEndpoint(origin); err != nil || got != origin {
		t.Fatal("working origin not remembered", got, err)
	}
}

type scriptedControlServer struct {
	pb.UnimplementedControlServer
	config      atomic.Pointer[pb.ControlMessage]
	connections atomic.Int32
	reports     chan *pb.AgentMessage
}

func (s *scriptedControlServer) Connect(stream pb.Control_ConnectServer) error {
	s.connections.Add(1)
	for {
		r, err := stream.Recv()
		if err != nil {
			return err
		}
		select {
		case s.reports <- r:
		default:
		}
		if err := stream.Send(s.config.Load()); err != nil {
			return err
		}
	}
}

func startScriptedControl(t *testing.T, first *pb.ControlMessage) (*scriptedControlServer, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fixture := &scriptedControlServer{reports: make(chan *pb.AgentMessage, 64)}
	fixture.config.Store(first)
	srv := grpc.NewServer()
	pb.RegisterControlServer(srv, fixture)
	go srv.Serve(ln)
	t.Cleanup(srv.Stop)
	return fixture, "http://" + ln.Addr().String()
}

func runAgent(t *testing.T, e *Engine, server string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, e, server, "fixture-node-token") }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("Agent did not stop")
		}
	})
}

func awaitReport(t *testing.T, fixture *scriptedControlServer, predicate func(*pb.AgentMessage) bool) *pb.AgentMessage {
	t.Helper()
	deadline := time.After(8 * time.Second)
	for {
		select {
		case r := <-fixture.reports:
			if predicate(r) {
				return r
			}
		case <-deadline:
			t.Fatal("expected report not received")
		}
	}
}

// A rejected configuration keeps the session open so the panel sees the
// node and the reason, and a corrected configuration recovers in place.
func TestRejectedConfigurationKeepsControlSession(t *testing.T) {
	_, e := resilienceEngine(t)
	bad := &pb.ControlMessage{Revision: 2, Node: &pb.NodeConfig{NodeId: 1, Enabled: true, SecurityConfigured: true, TargetDenyCidrs: []string{"not-a-network"}}}
	fixture, server := startScriptedControl(t, bad)
	runAgent(t, e, server)
	awaitReport(t, fixture, func(r *pb.AgentMessage) bool { return strings.HasPrefix(r.Error, "apply failed: ") })
	fixture.config.Store(&pb.ControlMessage{Revision: 3, Node: &pb.NodeConfig{NodeId: 1, Enabled: true}})
	awaitReport(t, fixture, func(r *pb.AgentMessage) bool { return r.Error == "" && r.AppliedRevision == 3 })
	if n := fixture.connections.Load(); n != 1 {
		t.Fatalf("rejected configuration caused %d reconnects", n-1)
	}
}

// A stored configuration this Agent can no longer apply must not keep it
// from reaching the panel.
func TestStoredConfigurationFailureDoesNotStopAgent(t *testing.T) {
	state, e := resilienceEngine(t)
	if err := state.SaveConfig(&pb.ControlMessage{Revision: 5, Node: &pb.NodeConfig{NodeId: 1, Enabled: true, SecurityConfigured: true, TargetDenyCidrs: []string{"not-a-network"}}}); err != nil {
		t.Fatal(err)
	}
	fixture, server := startScriptedControl(t, &pb.ControlMessage{Revision: 6, Node: &pb.NodeConfig{NodeId: 1, Enabled: true}})
	runAgent(t, e, server)
	first := awaitReport(t, fixture, func(*pb.AgentMessage) bool { return true })
	if !strings.HasPrefix(first.Error, "apply failed: ") {
		t.Fatalf("startup failure not reported: %q", first.Error)
	}
	awaitReport(t, fixture, func(r *pb.AgentMessage) bool { return r.Error == "" && r.AppliedRevision == 6 })
}
