package agent

import (
	"sync"
	"time"
)

// relayCheckInterval is how often an active relayed connection re-checks that
// it is still authorized and not idle.
const relayCheckInterval = time.Second

// relaySlowEvery is how many intervals apart an idle connection's checks are.
// A revocation from the panel wakes every relay immediately, so this interval
// only governs time-based expiry: a rule or account running out while the
// panel is unreachable. Two intervals keep that within two seconds of the
// deadline while still halving the wakeups of connections that carry nothing.
const relaySlowEvery = 2

// relayTicker hands shared ticks to every subscribed relay.
//
// A ticker per connection put each relayed stream's goroutine on the runtime
// timer heap and woke it through its own timer. Production measurements on an
// exit node showed ~15k established connections, almost all idle, and waking
// every one of them once a second cost syscall and scheduler time that had
// nothing to do with the traffic being relayed.
//
// One source timer now feeds two lanes: a fast one every second and a slow one
// every relaySlowEvery seconds. A relay follows the fast lane while it moves
// bytes and drops to the slow lane once an interval passes with nothing to
// relay. A configuration revision wakes both lanes at once, so a revocation
// reaches every connection immediately; the slow lane only bounds how long a
// time-based expiry can go unnoticed.
type relayTicker struct {
	mu     sync.Mutex
	source *time.Ticker
	subs   map[*relaySub]struct{}
	done   chan struct{}
	closed bool
}

type relaySub struct {
	fast chan struct{}
	slow chan struct{}
}

func newRelayTicker() *relayTicker {
	t := &relayTicker{source: time.NewTicker(relayCheckInterval), subs: map[*relaySub]struct{}{}, done: make(chan struct{})}
	go t.run()
	return t
}

func (t *relayTicker) run() {
	round := 0
	for {
		select {
		case <-t.done:
			return
		case <-t.source.C:
			round++
			slow := round%relaySlowEvery == 0
			t.mu.Lock()
			for s := range t.subs {
				// A relay busy with a write keeps the tick it already has; the
				// next one is dropped, exactly as a coalescing timer would.
				offer(s.fast)
				if slow {
					offer(s.slow)
				}
			}
			t.mu.Unlock()
		}
	}
}

func offer(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// wake checks every subscriber now, regardless of the lane it is following.
// A configuration revision is exactly the moment an idle relay must stop
// trusting its cached authorization, so the slow lane's interval never delays
// a revocation that came from the panel.
func (t *relayTicker) wake() {
	t.mu.Lock()
	for s := range t.subs {
		offer(s.slow)
	}
	t.mu.Unlock()
}

// subscribe returns the fast and slow lanes and the function that unsubscribes.
// The unsubscribe function is safe to call once, from the subscribing goroutine.
func (t *relayTicker) subscribe() (fast, slow <-chan struct{}, unsubscribe func()) {
	s := &relaySub{fast: make(chan struct{}, 1), slow: make(chan struct{}, 1)}
	t.mu.Lock()
	t.subs[s] = struct{}{}
	t.mu.Unlock()
	return s.fast, s.slow, func() {
		t.mu.Lock()
		delete(t.subs, s)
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
	t.subs = map[*relaySub]struct{}{}
	t.mu.Unlock()
	t.source.Stop()
	close(t.done)
}
