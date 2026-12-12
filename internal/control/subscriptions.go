package control

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"log/slog"
	"time"
)

var billingZone = time.FixedZone("CST", 8*60*60)

// Month arithmetic clamps the day to the target month rather than Go AddDate's
// overflow into the following month. The anchor prevents February drift.
func addBillingMonths(t time.Time, months int) time.Time {
	t = t.In(billingZone)
	first := time.Date(t.Year(), t.Month()+time.Month(months), 1, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), billingZone)
	last := time.Date(first.Year(), first.Month()+1, 0, 0, 0, 0, 0, billingZone).Day()
	return time.Date(first.Year(), first.Month(), min(t.Day(), last), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), billingZone)
}

type subscriptionState struct {
	PlanID                     int64
	Managed                    bool
	Expires, NextReset, Anchor *time.Time
	ResetIndex                 int
	Epoch                      int64
}

func subscriptionForUpdate(ctx context.Context, tx pgx.Tx, uid int64) (subscriptionState, error) {
	var sub subscriptionState
	err := tx.QueryRow(ctx, `SELECT COALESCE(plan_id,0),subscription_managed,subscription_expires_at,next_reset_at,reset_anchor_at,reset_index,quota_epoch FROM users WHERE id=$1 AND enabled FOR UPDATE`, uid).Scan(&sub.PlanID, &sub.Managed, &sub.Expires, &sub.NextReset, &sub.Anchor, &sub.ResetIndex, &sub.Epoch)
	return sub, err
}

func purchasedDates(now time.Time, sub subscriptionState, samePlan bool, cycle string) (*time.Time, *time.Time, error) {
	months, ok := billingMonths[cycle]
	if !ok {
		return nil, nil, errors.New("不支持的付款周期")
	}
	if months == 0 {
		return nil, nil, nil
	} // One-time quota: permanent, no automatic resets.
	if samePlan && sub.Managed && sub.Expires == nil && sub.NextReset != nil {
		// An administrator can make a recurring subscription permanent. Renewal
		// must not turn that personal expiry setting back into a finite date.
		next := addBillingMonths(now, 1)
		return nil, &next, nil
	}
	base := now
	if samePlan && sub.Managed && sub.Expires != nil && sub.Expires.After(now) && sub.NextReset != nil && sub.NextReset.After(now) {
		// Discard only the unconsumed part of the current quota period. Future
		// paid time remains, followed by the newly purchased duration.
		base = sub.Expires.Add(-sub.NextReset.Sub(now))
	}
	expires := addBillingMonths(base, months)
	if expires.After(addBillingMonths(now, 1200)) {
		return nil, nil, errors.New("累计套餐时长不能超过 100 年")
	}
	next := addBillingMonths(now, 1)
	if next.After(expires) {
		next = expires
	}
	return &expires, &next, nil
}

func resetDueSubscription(ctx context.Context, tx pgx.Tx, uid int64, sub *subscriptionState, now time.Time) (bool, error) {
	if !sub.Managed || sub.NextReset == nil || sub.NextReset.After(now) {
		return false, nil
	}
	if sub.Expires != nil && !sub.Expires.After(now) {
		_, e := tx.Exec(ctx, "UPDATE users SET next_reset_at=NULL WHERE id=$1", uid)
		sub.NextReset = nil
		return false, e
	}
	if sub.Anchor == nil {
		return false, errors.New("subscription reset anchor missing")
	}
	index := sub.ResetIndex
	var next time.Time
	for {
		index++
		next = addBillingMonths(*sub.Anchor, index)
		if next.After(now) {
			break
		}
		if index > 120000 {
			return false, errors.New("invalid reset index")
		}
	}
	if sub.Expires != nil && next.After(*sub.Expires) {
		next = *sub.Expires
	}
	_, e := tx.Exec(ctx, "UPDATE users SET quota_epoch=quota_epoch+1,traffic_base_bytes=0,actual_traffic_base_bytes=0,resources_revision=resources_revision+1,next_reset_at=$2,reset_index=$3 WHERE id=$1", uid, next, index)
	if e == nil {
		sub.Epoch++
		sub.NextReset = &next
		sub.ResetIndex = index
	}
	return true, e
}

// subscriptionClockMaxBackoff bounds how long the clock pauses while the
// database cannot serve requests at all.
const subscriptionClockMaxBackoff = 30 * time.Second

func (s *Server) RunSubscriptionClock(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	renewLog := throttledErrorLog{message: "automatic renewal", interval: time.Minute}
	resetLog := throttledErrorLog{message: "subscription reset", interval: time.Minute}
	var unavailable int
	var resume time.Time
	for {
		if now := time.Now(); !now.Before(resume) {
			renewErr := s.renewDueSubscriptions(ctx, now)
			resetErr := s.resetDueSubscriptions(ctx, time.Now())
			if ctx.Err() != nil {
				return
			}
			renewLog.record(now, renewErr)
			resetLog.record(now, resetErr)
			// Due renewals and resets keep their one-second cadence. Only an
			// unusable database, where every attempt must fail, backs off.
			if databaseUnavailable(renewErr) || databaseUnavailable(resetErr) {
				unavailable = min(unavailable+1, 6)
				resume = now.Add(min(time.Second<<unavailable, subscriptionClockMaxBackoff))
			} else {
				unavailable, resume = 0, time.Time{}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// throttledErrorLog writes a repeating background error at most once per
// interval, with the number of repeats it withheld, and notes recovery.
type throttledErrorLog struct {
	message    string
	interval   time.Duration
	last       time.Time
	suppressed int
	failing    bool
}

func (l *throttledErrorLog) record(now time.Time, err error) {
	if err == nil {
		if l.failing {
			slog.Info(l.message+" recovered", "suppressed", l.suppressed)
		}
		l.failing, l.suppressed, l.last = false, 0, time.Time{}
		return
	}
	l.failing = true
	if !l.last.IsZero() && now.Sub(l.last) < l.interval {
		l.suppressed++
		return
	}
	if l.suppressed > 0 {
		slog.Error(l.message, "error", err, "suppressed", l.suppressed)
	} else {
		slog.Error(l.message, "error", err)
	}
	l.last, l.suppressed = now, 0
}

func (s *Server) resetDueSubscriptions(ctx context.Context, now time.Time) error {
	const due = "enabled AND subscription_managed AND next_reset_at<=$1"
	rows, e := s.Pool.Query(ctx, "SELECT id FROM users WHERE "+due+" ORDER BY id LIMIT 200", now)
	if e != nil {
		return e
	}
	ids, e := pgx.CollectRows(rows, pgx.RowTo[int64])
	if e != nil || len(ids) == 0 {
		return e
	}

	tx, e := s.ruleTx(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	// A renewal or another clock may have changed these users since the poll.
	// Recheck under the rules lock and lock the remaining users in ID order.
	rows, e = tx.Query(ctx, `SELECT id,subscription_managed,subscription_expires_at,next_reset_at,reset_anchor_at,reset_index,quota_epoch
		FROM users WHERE `+due+` AND id=ANY($2) ORDER BY id FOR UPDATE`, now, ids)
	if e != nil {
		return e
	}
	type dueUser struct {
		id int64
		subscriptionState
	}
	users, e := pgx.CollectRows(rows, func(row pgx.CollectableRow) (dueUser, error) {
		var u dueUser
		err := row.Scan(&u.id, &u.Managed, &u.Expires, &u.NextReset, &u.Anchor, &u.ResetIndex, &u.Epoch)
		return u, err
	})
	if e != nil {
		return e
	}
	changed := false
	for _, u := range users {
		c, e := resetDueSubscription(ctx, tx, u.id, &u.subscriptionState, now)
		if e != nil {
			return e
		}
		changed = changed || c
	}
	if changed {
		return finishRules(ctx, tx)
	}
	return tx.Commit(ctx)
}
