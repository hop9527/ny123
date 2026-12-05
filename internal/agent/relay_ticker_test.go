package agent

import (
	"testing"
	"time"
)

func TestRelayCheckAtPicksTheEarliestDeadline(t *testing.T) {
	now := time.Now()
	activity := now.UnixMilli()
	if at := relayCheckAt(now.Add(time.Minute).Unix(), activity, 30*time.Second); at.IsZero() || at.Sub(now.Add(30*time.Second)).Abs() > time.Millisecond {
		t.Fatalf("expiry after the idle timeout: got %v, want about %v", at, now.Add(30*time.Second))
	}
	if want := time.Unix(now.Add(30*time.Second).Unix(), 0); relayCheckAt(want.Unix(), activity, 2*time.Minute).Equal(want) != true {
		t.Fatalf("expiry before the idle timeout was not chosen")
	}
	if at := relayCheckAt(0, activity, time.Minute); at.IsZero() || at.Sub(now.Add(time.Minute)).Abs() > time.Millisecond {
		t.Fatalf("idle timeout only: got %v, want about %v", at, now.Add(time.Minute))
	}
	if at := relayCheckAt(0, activity, 0); !at.IsZero() {
		t.Fatalf("no deadline at all: got %v", at)
	}
}

// A timer that fires before the cached wall clock reaches a whole-second
// expiry must not leave the relay waiting for a revision that never comes.
func TestRelayWaitKeepsCheckingWhileTheDeadlineIsDue(t *testing.T) {
	if _, ok := relayWait(time.Time{}); ok {
		t.Fatal("no deadline must not arm a timer")
	}
	if wait, ok := relayWait(time.Now().Add(-time.Hour)); !ok || wait != relayMinWait {
		t.Fatalf("past deadline: got %v, %v; want %v, true", wait, ok, relayMinWait)
	}
	if wait, ok := relayWait(time.Now().Add(time.Minute)); !ok || wait < 50*time.Second {
		t.Fatalf("future deadline: got %v, %v", wait, ok)
	}
}
