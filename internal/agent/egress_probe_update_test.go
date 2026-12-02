package agent

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"google.golang.org/protobuf/proto"
)

// Deterministically finish a probe after its representative grant is replaced.
// No network timing is needed to reproduce the update/completion interleaving.
func TestGroupProbeCompletionRespectsCurrentGrant(t *testing.T) {
	var queued atomic.Int64
	m := newEgressManager(nil, &queued)
	defer m.close()
	rule := &pb.Rule{Id: 1, UserId: 1, QuotaEpoch: 1, IngressNodeId: 1, EgressGroupId: 3, Enabled: true, Protocol: "tcp", HealthIntervalSeconds: 60, HealthFailures: 1, HealthSuccesses: 2,
		EgressPeers: []*pb.EgressPeer{{NodeId: 4, Weight: 1}, {NodeId: 5, Weight: 1, Standby: true}}}
	m.update([]*pb.Rule{rule})
	key := peerKey(peerRule(rule, rule.EgressPeers[0]))
	m.mu.Lock()
	oldHealth, oldRule := m.peers[key], m.peers[key].rule
	for _, h := range m.peers {
		h.next = time.Now().Add(time.Hour)
	}
	m.mu.Unlock()

	updated := proto.Clone(rule).(*pb.Rule)
	updated.Id, updated.UserId, updated.QuotaEpoch = 2, 2, 2
	m.update([]*pb.Rule{updated})
	m.mu.Lock()
	for _, h := range m.peers {
		h.next = time.Now().Add(time.Hour)
	}
	m.mu.Unlock()
	m.probeOutcome(key, oldHealth, oldRule, errors.New("old grant revoked"))
	chosen, release, err := m.choose(updated, "", nil)
	if err != nil || chosen.EgressNodeId != 4 {
		t.Fatal("stale probe disabled a healthy shared exit", err)
	}
	release()

	// Identical heartbeat snapshots must still accept observations; otherwise
	// long probes could be discarded on every control heartbeat indefinitely.
	m.mu.Lock()
	currentHealth, currentRule := m.peers[key], m.peers[key].rule
	m.mu.Unlock()
	m.update([]*pb.Rule{proto.Clone(updated).(*pb.Rule)})
	m.probeOutcome(key, currentHealth, currentRule, errors.New("real transport failure"))
	chosen, release, err = m.choose(updated, "", nil)
	if err != nil || chosen.EgressNodeId != 5 {
		t.Fatal("real failure was discarded across an identical heartbeat", err)
	}
	release()

	// Removing and re-adding an identical endpoint creates a new health object;
	// completions from the removed lifetime cannot alter its replacement.
	m.update(nil)
	m.update([]*pb.Rule{updated})
	m.probeOutcome(key, currentHealth, currentRule, errors.New("removed endpoint failure"))
	chosen, release, err = m.choose(updated, "", nil)
	if err != nil || chosen.EgressNodeId != 4 {
		t.Fatal("old endpoint lifetime poisoned its replacement", err)
	}
	release()
}

// The panel is unreachable when the representative grant's user expires, so
// no update re-chooses it. The exit refuses that grant; probes must use
// another user's grant or, with none left, record nothing.
func TestGroupProbeSkipsExpiredGrant(t *testing.T) {
	target, _ := inboundEcho(t, false)
	exit, h2, cfg, r := h2Fixture(t, target)
	past, future := time.Now().Add(-time.Minute).Unix(), time.Now().Add(time.Hour).Unix()
	cfg.EgressRules[0].ExpiresUnix = past
	cfg.EgressRules = append(cfg.EgressRules, &pb.EgressRule{RuleId: 12, IngressNodeId: 2, UserId: 6, QuotaEpoch: 3, ExpiresUnix: future, Targets: []string{target}})
	if err := exit.Apply(cfg); err != nil {
		t.Fatal(err)
	}
	expired := exitGroup(r) // Rule 11 of user 5, the lowest ID.
	valid := proto.Clone(expired).(*pb.Rule)
	valid.Id, valid.UserId = 12, 6
	var queued atomic.Int64
	m := newEgressManager(h2, &queued)
	defer m.close()
	m.configure(&pb.ControlMessage{Users: []*pb.UserPolicy{{Id: 5, ExpiresUnix: past}, {Id: 6, ExpiresUnix: future}}})
	m.update([]*pb.Rule{expired, valid})
	key := peerKey(peerRule(expired, expired.EgressPeers[0]))
	waitProbed(t, m, key)
	m.mu.Lock()
	grant := m.peers[key].rule.Id
	m.mu.Unlock()
	if blocked, failures, successes := peerHealth(m, expired, key); blocked || failures != 0 || successes != 1 || grant != 12 {
		t.Fatalf("probe used the expired grant: blocked=%t failures=%d successes=%d grant=%d", blocked, failures, successes, grant)
	}

	cfg.EgressRules[1].ExpiresUnix = past
	if err := exit.Apply(cfg); err != nil {
		t.Fatal(err)
	}
	m.configure(&pb.ControlMessage{Users: []*pb.UserPolicy{{Id: 5, ExpiresUnix: past}, {Id: 6, ExpiresUnix: past}}})
	m.mu.Lock()
	m.peers[key].next = time.Time{}
	m.mu.Unlock()
	waitProbed(t, m, key)
	if blocked, failures, successes := peerHealth(m, expired, key); blocked || failures != 0 || successes != 1 {
		t.Fatalf("probe without a valid grant recorded an outcome: blocked=%t failures=%d successes=%d", blocked, failures, successes)
	}
}
