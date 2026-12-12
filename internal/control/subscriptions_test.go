package control

import (
	"context"
	"testing"
	"time"
)

func billingDate(s string) time.Time {
	t, e := time.ParseInLocation("2006-01-02 15:04", s, billingZone)
	if e != nil {
		panic(e)
	}
	return t
}

func TestIdleSubscriptionResetDoesNotWaitForRuleWrites(t *testing.T) {
	s := New(testDB(t))
	tx, err := s.ruleTx(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := s.resetDueSubscriptions(ctx, billingDate("1900-01-01 00:00")); err != nil {
		t.Fatal("empty reset queue blocked behind a rule write", err)
	}
}

func TestSubscriptionResetRechecksUserAfterWaitingForRuleWrite(t *testing.T) {
	p := testDB(t)
	s := New(p)
	uid, _ := testUser(t, p, 1000, 10, false)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	now := billingDate("2000-02-01 00:00")
	if _, err := p.Exec(ctx, `UPDATE users SET subscription_managed=true,reset_anchor_at=$2,next_reset_at=$3,reset_index=1 WHERE id=$1`, uid, addBillingMonths(now, -1), now); err != nil {
		t.Fatal(err)
	}

	tx, err := s.ruleTx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	if _, err := tx.Exec(ctx, "UPDATE users SET enabled=false WHERE id=$1", uid); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- s.resetDueSubscriptions(ctx, now) }()
	// Wait until the poll has seen the previously enabled user and is queued
	// for our advisory lock, then publish the account change.
	for {
		var waiting bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_locks WHERE NOT granted AND pg_backend_pid()=ANY(pg_blocking_pids(pid)))`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("reset returned before the rule write completed: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	var epoch int64
	if err := p.QueryRow(ctx, "SELECT quota_epoch FROM users WHERE id=$1", uid).Scan(&epoch); err != nil || epoch != 0 {
		t.Fatal("disabled user was reset", epoch, err)
	}
}
func TestRenewalConsumesCurrentRemainder(t *testing.T) {
	now := billingDate("2026-09-20 12:00")
	end := billingDate("2026-10-01 12:00")
	expires, next, e := purchasedDates(now, subscriptionState{Managed: true, Expires: &end, NextReset: &end}, true, "monthly")
	want := billingDate("2026-10-20 12:00")
	if e != nil || !expires.Equal(want) || !next.Equal(want) {
		t.Fatal(expires, next, e)
	}
	now = billingDate("2026-01-20 12:00")
	end = billingDate("2027-01-01 12:00")
	reset := billingDate("2026-02-01 12:00")
	expires, next, e = purchasedDates(now, subscriptionState{Managed: true, Expires: &end, NextReset: &reset}, true, "annual")
	if e != nil || !expires.Equal(billingDate("2027-12-20 12:00")) || !next.Equal(billingDate("2026-02-20 12:00")) {
		t.Fatal(expires, next, e)
	}
}

func TestRenewalPreservesAdminPermanentRecurringExpiry(t *testing.T) {
	now := billingDate("2026-09-20 12:00")
	next := billingDate("2026-10-01 12:00")
	expires, reset, e := purchasedDates(now, subscriptionState{Managed: true, NextReset: &next}, true, "annual")
	if e != nil || expires != nil || reset == nil || !reset.Equal(billingDate("2026-10-20 12:00")) {
		t.Fatal("renewal changed permanent personal expiry", expires, reset, e)
	}
}
func TestBillingMonthEndsAndPermanentQuota(t *testing.T) {
	anchor := billingDate("2028-01-31 23:00")
	if got := addBillingMonths(anchor, 1); !got.Equal(billingDate("2028-02-29 23:00")) {
		t.Fatal(got)
	}
	if got := addBillingMonths(anchor, 2); !got.Equal(billingDate("2028-03-31 23:00")) {
		t.Fatal(got)
	}
	exp, next, e := purchasedDates(anchor, subscriptionState{}, false, "onetime")
	if e != nil || exp != nil || next != nil {
		t.Fatal("permanent quota unexpectedly scheduled", exp, next, e)
	}
	exp, next, e = purchasedDates(anchor, subscriptionState{}, false, "quarterly")
	if e != nil || !exp.Equal(billingDate("2028-04-30 23:00")) || !next.Equal(billingDate("2028-02-29 23:00")) {
		t.Fatal(exp, next, e)
	}
}
