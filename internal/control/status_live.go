package control

import (
	"encoding/json"
	"sync"
	"time"
)

// liveSamples keeps the newest probe of every connected server in memory.
// An Agent reports every couple of seconds; the status page shows the sample
// as soon as it arrives instead of waiting for the page's next pull to read
// the row back, and every page that reads the inventory sees the same value
// it would get from nodes.probe.
type liveSample struct {
	Data json.RawMessage
	At   time.Time
	// SampledAt orders samples the way the Agent took them, so a late report
	// of an older sample cannot replace a newer one in memory.
	SampledAt int64
}

// liveSampleWindow matches the inventory's own freshness rule: three probe
// intervals, at least 15 s. An older sample is read from the database, which
// carries the same check in SQL.
const liveSampleWindow = 15 * time.Second

type liveSamples struct {
	mu      sync.Mutex
	samples map[int64]liveSample
	waiters map[chan struct{}]struct{}
}

func newLiveSamples() *liveSamples {
	return &liveSamples{samples: map[int64]liveSample{}, waiters: map[chan struct{}]struct{}{}}
}

// store replaces a server's sample and wakes the status sockets, so a viewer
// sees it without waiting for its next pull.
func (l *liveSamples) store(nodeID int64, sample liveSample) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if kept, ok := l.samples[nodeID]; ok && sample.SampledAt < kept.SampledAt {
		return
	}
	l.samples[nodeID] = sample
	for wake := range l.waiters {
		select {
		case wake <- struct{}{}:
		default: // one pending wake serves every sample that arrived
		}
	}
}

// fresh returns a server's sample while it may be shown. A sample from the
// future never counts: a wrong clock must not freeze the page.
func (l *liveSamples) fresh(nodeID int64, now time.Time) (liveSample, bool) {
	if l == nil {
		return liveSample{}, false
	}
	l.mu.Lock()
	sample, ok := l.samples[nodeID]
	l.mu.Unlock()
	if !ok || sample.At.After(now) || now.Sub(sample.At) >= liveSampleWindow {
		return liveSample{}, false
	}
	return sample, true
}

// watch returns a channel that fires when a sample arrives, and a function
// that stops the watch. The channel is buffered and never blocks store.
func (l *liveSamples) watch() (<-chan struct{}, func()) {
	if l == nil {
		return nil, func() {}
	}
	wake := make(chan struct{}, 1)
	l.mu.Lock()
	l.waiters[wake] = struct{}{}
	l.mu.Unlock()
	// Stopping twice is harmless: a deferred stop next to an explicit one is
	// easy to write, and a closed channel would panic.
	var once sync.Once
	return wake, func() {
		once.Do(func() {
			l.mu.Lock()
			// store sends under the same lock, so closing here cannot race it.
			delete(l.waiters, wake)
			close(wake)
			l.mu.Unlock()
		})
	}
}

// metricsFrame is the one-second push of the status page: the newest sample
// of every server, without a database query. The page merges it into the
// inventory it already has, so charts and rates move every second while the
// row and the inventory keep their slower pace.
func (l *liveSamples) metricsFrame(now time.Time) string {
	if l == nil {
		return ""
	}
	type sample struct {
		Metrics json.RawMessage `json:"metrics"`
		At      int64           `json:"at"`
	}
	l.mu.Lock()
	frame := struct {
		Type    string           `json:"type"`
		At      int64            `json:"at"`
		Servers map[int64]sample `json:"servers"`
	}{Type: "metrics", At: now.UnixMilli(), Servers: map[int64]sample{}}
	for id, kept := range l.samples {
		if kept.At.After(now) || now.Sub(kept.At) >= liveSampleWindow {
			continue
		}
		frame.Servers[id] = sample{Metrics: kept.Data, At: kept.At.UnixMilli()}
	}
	l.mu.Unlock()
	if len(frame.Servers) == 0 {
		return ""
	}
	data, err := json.Marshal(frame)
	if err != nil {
		return ""
	}
	return string(data)
}
