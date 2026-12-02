package agent

import (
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

// forgetRuleCounters drops the counters of rules the panel reports deleted,
// once the panel has recorded their final value. Rule ids are never reused,
// so such a rule cannot come back; a rule that only moved to another node
// still exists and keeps its counter. Called with e.mu held.
func (e *Engine) forgetRuleCounters(c *pb.ControlMessage) error {
	if len(c.ForgetRuleUsage) == 0 {
		return nil
	}
	current := make(map[int64]bool, len(c.Rules))
	for _, r := range c.Rules {
		current[r.Id] = true
	}
	var drop []int64
	for _, id := range c.ForgetRuleUsage {
		v := e.counters[id]
		if v == nil || current[id] {
			continue
		}
		// Traffic counted after the recorded report would be lost.
		if acked, ok := e.ackedRules[id]; !ok || acked != v.Load() {
			continue
		}
		drop = append(drop, id)
	}
	if len(drop) == 0 {
		return nil
	}
	if err := e.state.DropRules(drop); err != nil {
		return err
	}
	for _, id := range drop {
		delete(e.counters, id)
		delete(e.ackedRules, id)
	}
	return nil
}
