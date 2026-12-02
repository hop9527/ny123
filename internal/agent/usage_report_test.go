package agent

import (
	"sync/atomic"
	"testing"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

func reportedUsers(r *pb.AgentMessage) map[int64]bool {
	out := map[int64]bool{}
	for _, u := range r.Usage {
		out[u.UserId] = true
	}
	return out
}

func reportedRules(r *pb.AgentMessage) map[int64]bool {
	out := map[int64]bool{}
	for _, u := range r.RuleUsage {
		out[u.RuleId] = true
	}
	return out
}

// usageEngine has users 1-120 with allowance and rule counters 1-120.
func usageEngine(t *testing.T) *Engine {
	t.Helper()
	_, e := resilienceEngine(t)
	config := &pb.ControlMessage{Revision: 1, Node: &pb.NodeConfig{NodeId: 1, Enabled: true}}
	for id := int64(1); id <= 120; id++ {
		config.Users = append(config.Users, &pb.UserPolicy{Id: id, Enabled: true, Issued: 1 << 30})
	}
	if err := e.Apply(config); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	for id := int64(1); id <= 120; id++ {
		v := &atomic.Int64{}
		v.Store(id * 1000)
		e.counters[id] = v
	}
	e.mu.Unlock()
	return e
}

func report(t *testing.T, e *Engine) *pb.AgentMessage {
	t.Helper()
	r, err := e.reportUsage(false)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Idle users and rules are sent once the panel has recorded them only when
// they change, and every entry is still sent about once a minute.
func TestReportsCarryOnlyChangesAndARotatingShare(t *testing.T) {
	e := usageEngine(t)
	first := report(t, e)
	if len(first.Usage) != 120 || len(first.RuleUsage) != 120 {
		t.Fatalf("first report carried %d usages and %d counters, want all 120", len(first.Usage), len(first.RuleUsage))
	}
	e.acknowledge(first)
	quiet := report(t, e)
	if len(quiet.Usage) > 4 || len(quiet.RuleUsage) > 4 {
		t.Fatalf("unchanged report carried %d usages and %d counters", len(quiet.Usage), len(quiet.RuleUsage))
	}
	e.acknowledge(quiet)
	e.users[7].count(10)
	e.counters[9].Add(10)
	changed := report(t, e)
	if !reportedUsers(changed)[7] || !reportedRules(changed)[9] {
		t.Fatal("changed usage or counter left out")
	}
	e.acknowledge(changed)
	seenUsers, seenRules := map[int64]bool{}, map[int64]bool{}
	for range reportRotation {
		r := report(t, e)
		e.acknowledge(r)
		for id := range reportedUsers(r) {
			seenUsers[id] = true
		}
		for id := range reportedRules(r) {
			seenRules[id] = true
		}
	}
	if len(seenUsers) != 120 || len(seenRules) != 120 {
		t.Fatalf("a rotation sent %d of 120 users and %d of 120 counters", len(seenUsers), len(seenRules))
	}
}

// The panel tops users up from the usage in the same report.
func TestReportsAlwaysCarryUsageOfUsersAskingForAllowance(t *testing.T) {
	e := usageEngine(t)
	e.acknowledge(report(t, e))
	for range 3 {
		if _, err := e.users[5].tryTake(1); err != nil {
			t.Fatal(err)
		}
		r := report(t, e)
		e.acknowledge(r)
		asking := false
		for _, id := range r.RequestUsers {
			asking = asking || id == 5
		}
		if !asking || !reportedUsers(r)[5] {
			t.Fatalf("active user's usage left out: asking=%v", asking)
		}
	}
}

func TestReportsCapUnchangedEntries(t *testing.T) {
	_, e := resilienceEngine(t)
	config := &pb.ControlMessage{Revision: 1, Node: &pb.NodeConfig{NodeId: 1, Enabled: true}}
	for id := int64(1); id <= maxOptionalUsage+500; id++ {
		config.Users = append(config.Users, &pb.UserPolicy{Id: id, Enabled: true, Issued: 1 << 20})
	}
	if err := e.Apply(config); err != nil {
		t.Fatal(err)
	}
	seen := map[int64]bool{}
	for i := 0; i < 3; i++ {
		r := report(t, e)
		if len(r.Usage) > maxOptionalUsage {
			t.Fatalf("report carried %d optional usages, cap %d", len(r.Usage), maxOptionalUsage)
		}
		e.acknowledge(r)
		for id := range reportedUsers(r) {
			seen[id] = true
		}
	}
	if len(seen) != maxOptionalUsage+500 {
		t.Fatalf("deferred usages never sent: %d of %d", len(seen), maxOptionalUsage+500)
	}
}

func TestDeletedRuleCountersAreDroppedOnceRecorded(t *testing.T) {
	e := usageEngine(t)
	r := report(t, e)
	e.acknowledge(r)
	// Rule 3 counted more after the recorded report; rule 4 still exists.
	e.counters[3].Add(5)
	forget := &pb.ControlMessage{Revision: 2, Node: &pb.NodeConfig{NodeId: 1, Enabled: true}, Users: []*pb.UserPolicy{{Id: 1, Enabled: true, Issued: 1 << 30}}, Rules: []*pb.Rule{{Id: 4, UserId: 1}}, ForgetRuleUsage: []int64{2, 3, 4, 999}}
	kept := func(id int64) bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		_, ok := e.counters[id]
		return ok
	}
	// Writes in flight when the rule's connections were cancelled still
	// count, so the first listing only starts the wait.
	if err := e.Apply(forget); err != nil {
		t.Fatal(err)
	}
	if !kept(2) {
		t.Fatal("counter dropped in the apply that removed its rule")
	}
	if err := e.Apply(forget); err != nil {
		t.Fatal(err)
	}
	if !kept(2) {
		t.Fatalf("counter dropped before %v", forgetRuleAfter)
	}
	e.mu.Lock()
	for id := range e.ruleRemovedAt {
		e.ruleRemovedAt[id] = e.ruleRemovedAt[id].Add(-forgetRuleAfter)
	}
	e.mu.Unlock()
	if err := e.Apply(forget); err != nil {
		t.Fatal(err)
	}
	if kept(2) || !kept(3) || !kept(4) {
		t.Fatalf("counters after forget: rule 2 kept=%v (want false), rule 3 kept=%v, rule 4 kept=%v", kept(2), kept(3), kept(4))
	}
	stored, err := e.state.LoadRules()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := stored[2]; ok {
		t.Fatal("dropped counter still loaded at startup")
	}
	if stored[3] == 0 {
		t.Fatal("counter with unrecorded traffic removed from disk")
	}
	if reportedRules(report(t, e))[2] {
		t.Fatal("dropped counter still reported")
	}
	// A panel database restore can bring the rule back. The panel ignores a
	// counter below the value it recorded, so the counter resumes there.
	e.mu.Lock()
	revived := e.ruleCounter(2).Load()
	e.mu.Unlock()
	if revived != 2000 {
		t.Fatalf("revived counter starts at %d, want its last value 2000", revived)
	}
	if _, err := e.reportUsage(false); err != nil {
		t.Fatal(err)
	}
	if stored, err = e.state.LoadRules(); err != nil || stored[2] != 2000 {
		t.Fatalf("revived counter not stored again: %d %v", stored[2], err)
	}
	e.mu.Lock()
	fresh := e.ruleCounter(5000).Load()
	e.mu.Unlock()
	if fresh != 0 {
		t.Fatalf("new rule counter starts at %d", fresh)
	}
}
