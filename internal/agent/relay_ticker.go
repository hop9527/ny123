package agent

import (
	"sync"
	"time"
)

// relayCheckInterval is how often a relayed connection re-checks that it is
// still authorized and not idle.
const relayCheckInterval = time.Second

// relayTicker hands one shared tick to every relay that subscribed.
//
// A ticker per connection put each relayed stream's goroutine on the runtime
// timer heap and woke it through its own timer. On an exit node carrying
// hundreds of streams that is a fixed cost proportional to the connection
// count, paid whether or not anything is forwarded. One source timer and a
// non-blocking send per subscriber delivers the same one-second cadence for a
// fraction of it.
type relayTicker struct {
	mu     sync.Mutex
	source *time.Ticker
	subs   map[chan struct{}]struct{}
	done   chan struct{}
	closed bool
}

func newRelayTicker() *relayTicker {
	t := &relayTicker{source: time.NewTicker(relayCheckInterval), subs: map[chan struct{}]struct{}{}, done: make(chan struct{})}
	go t.run()
	return t
}

func (t *relayTicker) run() {
	for {
		select {
		case <-t.done:
			return
		case <-t.source.C:
			t.mu.Lock()
			for c := range t.subs {
				// A relay busy with a write keeps the tick it already has; the
				// next one is dropped, exactly as a coalescing timer would.
				select {
				case c <- struct{}{}:
				default:
				}
			}
			t.mu.Unlock()
		}
	}
}

// subscribe returns the channel that receives the tick and the function that
// unsubscribes. The unsubscribe function is safe to call once, from the
// subscribing goroutine.
func (t *relayTicker) subscribe() (<-chan struct{}, func()) {
	ticks := make(chan struct{}, 1)
	t.mu.Lock()
	t.subs[ticks] = struct{}{}
	t.mu.Unlock()
	return ticks, func() {
		t.mu.Lock()
		delete(t.subs, ticks)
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
	t.source.Stop()
	close(t.done)
}
