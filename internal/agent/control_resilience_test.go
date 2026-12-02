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
	// The panel has no grant for the newer period to record a release
	// against, so idle allowance stays put instead of getting the node refused.
	a := e.users[7]
	a.mu.Lock()
	a.wanted = time.Now().Add(-time.Minute)
	a.mu.Unlock()
	if r, err = e.reportUsage(true); err != nil {
		t.Fatal(err)
	}
	if u := usageOf(r, 7); u == nil || u.Released != 0 {
		t.Fatalf("allowance of a user behind the panel released: %v", u)
	}
	if err := e.Apply(&pb.ControlMessage{Revision: 3, Users: []*pb.UserPolicy{{Id: 7, Enabled: true, Issued: 1000, QuotaEpoch: 2}, {Id: 8, Enabled: true, Issued: 2000}}}); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.wanted = time.Now().Add(-time.Minute)
	a.mu.Unlock()
	if r, err = e.reportUsage(true); err != nil {
		t.Fatal(err)
	}
	if u := usageOf(r, 7); u == nil || u.Released != 1000 || r.Error != "" {
		t.Fatalf("hold not lifted once the panel caught up: %v %q", u, r.Error)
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

// endpointFixture tracks endpoints for the installed endpoint origin with a
// controllable clock.
func endpointFixture(t *testing.T, origin string) (*Engine, *time.Time, func() *controlEndpoints) {
	t.Helper()
	state, err := OpenState(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { state.Close() })
	e := &Engine{state: state}
	clock := time.Unix(1_000_000, 0)
	load := func() *controlEndpoints {
		t.Helper()
		c, err := e.controlEndpoints(origin, func() time.Time { return clock })
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	return e, &clock, load
}

func TestUnconfirmedControlRedirectFallsBackAndIsAvoided(t *testing.T) {
	origin, wrong, good := "http://control.example.test:9443", "https://wrong.example.test:9443", "http://good.example.test:9443"
	e, clock, load := endpointFixture(t, origin)
	c := load()
	fail := func(times int, every time.Duration) {
		for range times {
			*clock = clock.Add(every)
			c.ended(false)
		}
	}
	if move, err := c.advertised(wrong); err != nil || !move {
		t.Fatal("advertised endpoint not followed", move, err)
	}
	c.redirect(wrong)
	fail(3, 5*time.Second)
	if c.current != wrong {
		t.Fatal("redirect abandoned before its trial period")
	}
	fail(1, 20*time.Second)
	if c.current != origin {
		t.Fatalf("unreachable redirect kept: current %q", c.current)
	}
	if got, err := e.redirectedControlEndpoint(origin); err != nil || got != origin {
		t.Fatal("unconfirmed redirect persisted", got, err)
	}
	// The working endpoint answers: the failed one is not followed again at once.
	if err := c.answered(); err != nil {
		t.Fatal(err)
	}
	if move, err := c.advertised(wrong); err != nil || move {
		t.Fatal("failed endpoint followed again at once", move, err)
	}
	*clock = clock.Add(redirectRetryMin + time.Second)
	if move, _ := c.advertised(wrong); !move {
		t.Fatal("failed endpoint never retried")
	}
	c.redirect(wrong)
	fail(4, 10*time.Second)
	if err := c.answered(); err != nil {
		t.Fatal(err)
	}
	if c.current != origin || c.avoid[wrong].wait != 2*redirectRetryMin {
		t.Fatalf("repeated failure not backed off: %q %v", c.current, c.avoid[wrong].wait)
	}
	if move, _ := c.advertised(good); !move {
		t.Fatal("new advertised endpoint not followed")
	}
	c.redirect(good)
	if err := c.answered(); err != nil {
		t.Fatal(err)
	}
	if got, err := e.redirectedControlEndpoint(origin); err != nil || got != good || c.trusted != good || c.candidate != "" {
		t.Fatal("confirmed redirect not persisted", got, err, c.candidate)
	}
	// The panel now advertises the endpoint in use: nothing is pending.
	if move, err := c.advertised(good); err != nil || move || c.candidate != "" {
		t.Fatal("advertised current endpoint treated as a redirect", move, err)
	}
}

// A settings change can advertise a new endpoint and disable the one in use
// at once, e.g. moving the Agent listener from HTTP to TLS. If the new
// endpoint is not reachable yet when its trial ends, it must be tried again
// rather than leaving the node on a dead endpoint, also after a restart.
func TestAdvertisedEndpointRetriedWhileRememberedOneFails(t *testing.T) {
	origin, next := "http://203.0.113.10:9443", "https://panel.example.test:9443"
	e, clock, load := endpointFixture(t, origin)
	c := load()
	if move, err := c.advertised(next); err != nil || !move {
		t.Fatal("advertised endpoint not followed", move, err)
	}
	c.redirect(next)
	for range 4 {
		*clock = clock.Add(10 * time.Second)
		c.ended(false)
	}
	if c.current != origin {
		t.Fatal("trial of the advertised endpoint never ended")
	}
	for range 3 {
		*clock = clock.Add(30 * time.Second)
		c.ended(false)
	}
	if c.current != origin {
		t.Fatal("remembered endpoint left before candidateRetryAfter")
	}
	*clock = clock.Add(candidateRetryAfter)
	c.ended(false)
	if c.current != next {
		t.Fatalf("advertised endpoint not retried while the remembered one fails: %q", c.current)
	}
	// A restart in the meantime keeps the advertised endpoint in reach.
	restarted := load()
	if restarted.current != origin || restarted.candidate != next {
		t.Fatalf("advertised endpoint lost on restart: current %q candidate %q", restarted.current, restarted.candidate)
	}
	for range 3 {
		*clock = clock.Add(time.Minute)
		restarted.ended(false)
	}
	if restarted.current != next {
		t.Fatalf("advertised endpoint not retried after restart: %q", restarted.current)
	}
	if err := restarted.answered(); err != nil {
		t.Fatal(err)
	}
	if got, err := e.redirectedControlEndpoint(origin); err != nil || got != next {
		t.Fatal("working endpoint not remembered", got, err)
	}
	if _, ok := restarted.avoid[next]; ok {
		t.Fatal("working endpoint left on the avoid list")
	}
}

// A panel outage is nobody's endpoint fault: a session that answers again
// resets the failure count, and nothing is avoided without a working
// alternative having answered.
func TestPanelOutageDoesNotPenaliseEndpoints(t *testing.T) {
	origin, saved := "http://control.example.test:9443", "https://new.example.test:9443"
	e, clock, load := endpointFixture(t, origin)
	if err := e.saveControlEndpoints(origin, saved, ""); err != nil {
		t.Fatal(err)
	}
	c := load()
	for range 20 {
		*clock = clock.Add(30 * time.Second)
		c.ended(false)
	}
	if c.current != saved {
		t.Fatalf("remembered endpoint left without anything to try: %q", c.current)
	}
	*clock = clock.Add(time.Second)
	c.ended(true)
	if c.failures != 0 || len(c.avoid) != 0 {
		t.Fatal("failures kept after an answer", c.failures, c.avoid)
	}
}

func TestStoredControlEndpointsIgnoreInvalidCandidate(t *testing.T) {
	origin := "http://control.example.test:9443"
	e, _, load := endpointFixture(t, origin)
	if err := e.saveControlEndpoints(origin, "", "https://next.example.test:9443"); err != nil {
		t.Fatal(err)
	}
	if c := load(); c.current != origin || c.candidate != "https://next.example.test:9443" {
		t.Fatalf("stored candidate lost: %q %q", c.current, c.candidate)
	}
	if err := e.state.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("meta")).Put([]byte("control-endpoint"), []byte(`{"Origin":"`+origin+`","Endpoint":"","Candidate":"ftp://bad"}`))
	}); err != nil {
		t.Fatal(err)
	}
	if c := load(); c.current != origin || c.candidate != "" {
		t.Fatalf("invalid stored candidate used: %q %q", c.current, c.candidate)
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

// An Agent installed with the panel URL that moved to a direct endpoint goes
// back to the panel URL while that endpoint stays unanswered (the panel moved
// or the port was closed), and returns to the endpoint if the panel URL fails
// too. An Agent installed with a direct address never falls back to it.
func TestPanelURLIsTriedAgainWhileTheDirectEndpointFails(t *testing.T) {
	origin, direct := "wss://panel.example.test", "http://203.0.113.10:9443"
	e, clock, load := endpointFixture(t, origin)
	if err := e.saveControlEndpoints(origin, direct, ""); err != nil {
		t.Fatal(err)
	}
	c := load()
	if c.current != direct {
		t.Fatalf("remembered endpoint not used: %q", c.current)
	}
	for range 3 {
		*clock = clock.Add(30 * time.Second)
		c.ended(false)
	}
	if c.current != direct {
		t.Fatal("left the remembered endpoint before candidateRetryAfter")
	}
	*clock = clock.Add(candidateRetryAfter)
	c.ended(false)
	if c.current != origin {
		t.Fatalf("panel URL not tried while the direct endpoint fails: %q", c.current)
	}
	for range 3 {
		*clock = clock.Add(time.Minute)
		c.ended(false)
	}
	if c.current != direct {
		t.Fatalf("did not return to the remembered endpoint: %q", c.current)
	}
	for range 3 {
		*clock = clock.Add(time.Minute)
		c.ended(false)
	}
	if c.current != origin {
		t.Fatalf("panel URL not tried again: %q", c.current)
	}
	if err := c.answered(); err != nil {
		t.Fatal(err)
	}
	if got, err := e.redirectedControlEndpoint(origin); err != nil || got != origin {
		t.Fatalf("answering panel URL not remembered: %q %v", got, err)
	}

	// Installed with a direct address: no fallback to it.
	legacy, moved := "http://198.51.100.20:9443", "https://panel.example.test:9443"
	e2, clock2, load2 := endpointFixture(t, legacy)
	if err := e2.saveControlEndpoints(legacy, moved, ""); err != nil {
		t.Fatal(err)
	}
	c2 := load2()
	for range 20 {
		*clock2 = clock2.Add(time.Minute)
		c2.ended(false)
	}
	if c2.current != moved {
		t.Fatalf("fell back to the installed direct address: %q", c2.current)
	}
}

// fail ends sessions through c without an answer, one per step, until
// current changes or n sessions are over; it returns the endpoints dialled.
func failSessions(c *controlEndpoints, clock *time.Time, step time.Duration, n int) []string {
	var dialled []string
	for range n {
		dialled = append(dialled, c.current)
		*clock = clock.Add(step)
		c.ended(false)
	}
	return dialled
}

// An advertised candidate that does not work either must not keep the Agent
// away from the panel URL: the cycle goes through all three.
func TestPanelURLIsTriedAlsoWhileACandidateIsStored(t *testing.T) {
	origin, direct, next := "wss://panel.example.test", "http://203.0.113.10:9443", "https://203.0.113.10:9443"
	e, clock, load := endpointFixture(t, origin)
	if err := e.saveControlEndpoints(origin, direct, next); err != nil {
		t.Fatal(err)
	}
	c := load()
	if c.candidate != next {
		t.Fatalf("candidate %q", c.candidate)
	}
	dialled := failSessions(c, clock, 20*time.Second, 60)
	seen := map[string]bool{}
	for _, endpoint := range dialled {
		seen[endpoint] = true
	}
	if !seen[direct] || !seen[next] || !seen[origin] {
		t.Fatalf("endpoints dialled: %v", seen)
	}
}

// A panel that moved the Agent to a new panel URL makes the installed one
// stale: it is never dialled again, also once a direct endpoint is used.
func TestStalePanelURLIsNotDialled(t *testing.T) {
	old, moved, direct := "wss://old-panel.example.test", "wss://new-panel.example.test", "http://203.0.113.10:9443"
	_, clock, load := endpointFixture(t, old)
	c := load()
	if move, err := c.advertised(moved); err != nil || !move {
		t.Fatal("new panel URL not followed", move, err)
	}
	c.redirect(moved)
	if err := c.answered(); err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range failSessions(c, clock, time.Minute, 40) {
		if endpoint == old {
			t.Fatal("dialled the panel URL the panel moved the Agent away from")
		}
	}
	// Later the panel advertises a direct endpoint: the fallback is the panel
	// URL that answered last.
	c = load()
	if move, err := c.advertised(direct); err != nil || !move {
		t.Fatal("direct endpoint not followed", move, err)
	}
	c.redirect(direct)
	if err := c.answered(); err != nil {
		t.Fatal(err)
	}
	dialled := failSessions(c, clock, time.Minute, 40)
	seen := map[string]bool{}
	for _, endpoint := range dialled {
		seen[endpoint] = true
	}
	if seen[old] || !seen[moved] || !seen[direct] {
		t.Fatalf("endpoints dialled: %v", seen)
	}
	// It survives a restart.
	c = load()
	if c.panel != moved || c.fallback() != moved {
		t.Fatalf("panel URL after restart %q, fallback %q", c.panel, c.fallback())
	}
}

// A plain-text (test) panel URL is not a fallback for an encrypted endpoint.
func TestPlainPanelURLIsNoFallbackForTLS(t *testing.T) {
	origin, tls := "ws://192.0.2.10:8080", "https://control.example.test:9443"
	e, clock, load := endpointFixture(t, origin)
	if err := e.saveControlEndpoints(origin, tls, ""); err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range failSessions(load(), clock, time.Minute, 30) {
		if endpoint != tls {
			t.Fatalf("left the TLS endpoint for %q", endpoint)
		}
	}
}

// A probe that finished after the panel advertised another endpoint can
// leave the Agent on an endpoint that is neither remembered, candidate nor
// panel URL. Failing there, it is given up like a candidate.
func TestStrayEndpointIsLeft(t *testing.T) {
	origin, stray, next := "http://203.0.113.10:9443", "https://proxy.example.test:443", "https://203.0.113.10:9443"
	_, clock, load := endpointFixture(t, origin)
	c := load()
	if _, err := c.advertised(next); err != nil {
		t.Fatal(err)
	}
	c.redirect(stray)
	dialled := failSessions(c, clock, 15*time.Second, 6)
	if c.current == stray {
		t.Fatalf("stayed on the stray endpoint: %v", dialled)
	}
	for _, endpoint := range failSessions(c, clock, time.Minute, 20) {
		if endpoint == stray {
			t.Fatal("stray endpoint dialled again")
		}
	}
}

// A state saved before the panel URL was remembered: the panel URL that
// answered last is its Endpoint, not the installed one.
func TestPanelURLFromStateSavedByThePreviousVersion(t *testing.T) {
	old, moved, direct := "wss://old-panel.example.test", "wss://new-panel.example.test", "http://203.0.113.10:9443"
	e, clock, load := endpointFixture(t, old)
	if err := e.state.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("meta")).Put([]byte("control-endpoint"), []byte(`{"Origin":"`+old+`","Endpoint":"`+moved+`","Candidate":"`+direct+`"}`))
	}); err != nil {
		t.Fatal(err)
	}
	c := load()
	if c.panel != moved {
		t.Fatalf("panel URL %q", c.panel)
	}
	// The candidate answers after the new panel URL failed for a while.
	failSessions(c, clock, time.Minute, 4)
	if c.current != direct {
		t.Fatalf("candidate not tried: %q", c.current)
	}
	if err := c.answered(); err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range failSessions(load(), clock, time.Minute, 40) {
		if endpoint == old {
			t.Fatal("dialled the stale installed panel URL")
		}
	}
}
