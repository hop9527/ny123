package agent

import (
	"sync"
	"time"
)

// The relay no longer wakes every connection on a fixed interval. A periodic
// check costs one wakeup per connection per interval no matter how idle the
// link is: measured on an exit carrying a few hundred mostly-idle streams it
// was the largest source of CPU time in the process, while a comparable closed
// client that never woke idle connections spent its time on bytes instead.
//
// A relay therefore re-checks its authorization on three events only:
//
//   - a configuration revision, broadcast by relayTicker.wake;
//   - the account or rule expiry instant, from relayCheckAt;
//   - its idle timeout instant, from relayCheckAt.
//
// All three are real events, so an idle connection costs nothing until one of
// them happens.
type relayTicker struct {
	mu     sync.Mutex
	subs   map[chan struct{}]struct{}
	closed bool
}

func newRelayTicker() *relayTicker { return &relayTicker{subs: map[chan struct{}]struct{}{}} }

// wake tells every subscribed relay that a revision changed its authorization.
// A wakeup that arrives while a relay is already checking is dropped, exactly
// as a coalescing timer would drop it.
func (t *relayTicker) wake() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for c := range t.subs {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

// subscribe returns the revision channel and the function that unsubscribes.
// The unsubscribe function is safe to call once, from the subscribing goroutine.
func (t *relayTicker) subscribe() (<-chan struct{}, func()) {
	c := make(chan struct{}, 1)
	t.mu.Lock()
	if !t.closed {
		t.subs[c] = struct{}{}
	}
	t.mu.Unlock()
	return c, func() {
		t.mu.Lock()
		delete(t.subs, c)
		t.mu.Unlock()
	}
}

func (t *relayTicker) stop() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	t.subs = map[chan struct{}]struct{}{}
	t.mu.Unlock()
}

// relayMinWait is the shortest re-check interval. Expiry instants are whole
// seconds and wallSeconds trails the real clock by up to its refresh, so a
// timer can fire just before the cached clock reaches the deadline. Without a
// floor the relay would see a deadline already due, find itself still
// authorized, and wait for a revision that never comes.
const relayMinWait = 200 * time.Millisecond

// relayWait converts a deadline from relayCheckAt into a timer delay. The
// second result is false when no deadline exists at all.
func relayWait(at time.Time) (time.Duration, bool) {
	if at.IsZero() {
		return 0, false
	}
	wait := time.Until(at)
	if wait < relayMinWait {
		wait = relayMinWait
	}
	return wait, true
}

func relayCheckAt(expiresUnix, activityMillis int64, idleTimeout time.Duration) time.Time {
	var at time.Time
	if idleTimeout > 0 {
		at = time.UnixMilli(activityMillis + idleTimeout.Milliseconds())
	}
	if expiresUnix > 0 {
		expiry := time.Unix(expiresUnix, 0)
		if at.IsZero() || expiry.Before(at) {
			at = expiry
		}
	}
	return at
}
