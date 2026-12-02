package agent

import (
	"log/slog"
	"sync/atomic"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

// A report carries a user's usage or a rule's counter only when it differs
// from what the panel last recorded, plus a rotating share of unchanged ones
// so a panel restored from a backup catches up within about a minute.
// Otherwise every user and rule a node ever served would be sent, and locked
// on the panel, every second.
const (
	// reportRotation is how many reports pass before an unchanged entry is
	// sent again.
	reportRotation = 60
	// Entries beyond these wait for later reports. The usage of users asking
	// for allowance is always sent: the panel tops them up from it. The panel
	// refuses reports with more than 10000 usages or 100000 rule counters.
	maxOptionalUsage     = 1000
	maxOptionalRuleUsage = 10000
)

type usageSnapshot struct {
	epoch, spent, released, traffic, unlimitedSpent, charged int64
	unlimited                                                bool
}

func snapshotOf(u *pb.Usage) usageSnapshot {
	return usageSnapshot{u.QuotaEpoch, u.Spent, u.Released, u.Traffic, u.UnlimitedSpent, u.ChargedBytes, u.QuotaUnlimited}
}

// reportSelection decides which entries one report carries. Callers hold e.mu.
type reportSelection struct {
	e                   *Engine
	slot                uint64
	usageLeft, ruleLeft int
}

func (e *Engine) selectReport() *reportSelection {
	e.reportSequence++
	return &reportSelection{e: e, slot: e.reportSequence % reportRotation, usageLeft: maxOptionalUsage, ruleLeft: maxOptionalRuleUsage}
}

func (s *reportSelection) usage(u *pb.Usage, wanted bool) bool {
	if wanted {
		return true
	}
	if acked, ok := s.e.ackedUsage[u.UserId]; ok && acked == snapshotOf(u) && uint64(u.UserId)%reportRotation != s.slot {
		return false
	}
	if s.usageLeft == 0 {
		return false
	}
	s.usageLeft--
	return true
}

func (s *reportSelection) rule(id, traffic int64) bool {
	if acked, ok := s.e.ackedRules[id]; ok && acked == traffic && uint64(id)%reportRotation != s.slot {
		return false
	}
	if s.ruleLeft == 0 {
		return false
	}
	s.ruleLeft--
	return true
}

// acknowledge records the usage and counters of a report the panel answered.
// The panel commits a report before it replies, so these values need not be
// sent again until they change.
func (e *Engine) acknowledge(r *pb.AgentMessage) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ackedUsage == nil {
		e.ackedUsage = map[int64]usageSnapshot{}
		e.ackedRules = map[int64]int64{}
	}
	for _, u := range r.Usage {
		// Retired quota periods are sent until the panel's acknowledgement
		// lets them be dropped; only current accounts are skipped when idle.
		if a := e.users[u.UserId]; a != nil && a.disk.Epoch == u.QuotaEpoch {
			e.ackedUsage[u.UserId] = snapshotOf(u)
		}
	}
	for _, u := range r.RuleUsage {
		e.ackedRules[u.RuleId] = u.Traffic
	}
}

// forgetRuleAfter is how long a deleted rule must have been gone before its
// counter is dropped. Removing a rule cancels its connections, and writes
// already in flight still add to the counter as they return.
var forgetRuleAfter = 30 * time.Second

// forgetRuleCounters drops the counters of rules the panel reports deleted,
// once the panel has recorded their final value. The value is kept on disk:
// should a panel database restore bring the rule back, its counter resumes
// there, as the panel ignores counters below the value it recorded. A rule
// that only moved to another node still exists and keeps its counter.
// Called with e.mu held.
func (e *Engine) forgetRuleCounters(c *pb.ControlMessage) error {
	if len(c.ForgetRuleUsage) == 0 && len(e.ruleRemovedAt) == 0 {
		return nil
	}
	current := make(map[int64]bool, len(c.Rules))
	for _, r := range c.Rules {
		current[r.Id] = true
	}
	for id := range e.ruleRemovedAt {
		if current[id] {
			delete(e.ruleRemovedAt, id)
		}
	}
	now := time.Now()
	drop := map[int64]int64{}
	for _, id := range c.ForgetRuleUsage {
		v := e.counters[id]
		if v == nil || current[id] {
			continue
		}
		removed, ok := e.ruleRemovedAt[id]
		if !ok {
			if e.ruleRemovedAt == nil {
				e.ruleRemovedAt = map[int64]time.Time{}
			}
			e.ruleRemovedAt[id] = now
			continue
		}
		// Traffic counted after the recorded report would be lost.
		if acked, ok := e.ackedRules[id]; now.Sub(removed) < forgetRuleAfter || !ok || acked != v.Load() {
			continue
		}
		drop[id] = v.Load()
	}
	if len(drop) == 0 {
		return nil
	}
	if err := e.state.ForgetRules(drop); err != nil {
		return err
	}
	for id := range drop {
		delete(e.counters, id)
		delete(e.ackedRules, id)
		delete(e.ruleRemovedAt, id)
	}
	return nil
}

// ruleCounter returns the traffic counter of rule id, creating it if needed;
// a forgotten counter resumes at its last value. Called with e.mu held.
func (e *Engine) ruleCounter(id int64) *atomic.Int64 {
	if v := e.counters[id]; v != nil {
		return v
	}
	v := &atomic.Int64{}
	if n, err := e.state.ReviveRule(id); err != nil {
		slog.Warn("forgotten rule counter not restored; counting from zero", "rule_id", id, "error", err)
	} else {
		v.Store(n)
	}
	e.counters[id] = v
	return v
}
