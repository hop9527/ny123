package control

import (
	"encoding/json"
	"sync"
	"time"
)

// liveSamples keeps the newest probe of every connected server in memory. An
// Agent reports every second; the panel folds that sample into the inventory
// it sends, instead of waiting for the row the previous sample wrote, so every
// page sees the same value it would get from nodes.probe.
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
}

func newLiveSamples() *liveSamples {
	return &liveSamples{samples: map[int64]liveSample{}}
}

// store replaces a server's sample. The status sockets read it on their next
// send instead of being woken: a page that asked for one update a minute gets
// one update a minute, whatever the Agents report meanwhile.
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
