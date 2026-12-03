package control

import (
	"container/list"
	"context"
	"net/netip"
	"sync"
	"time"

	"github.com/phuslu/iploc"
)

const (
	countryCacheLimit  = 4096
	countryConcurrency = 4
	countryRefresh     = 7 * 24 * time.Hour
	countryRetry       = 10 * time.Minute
)

type statusCountryCache struct {
	ctx    context.Context
	lookup func(context.Context, netip.Addr) (string, time.Duration, error)

	mu           sync.Mutex
	entries      map[netip.Addr]*countryEntry
	idle         list.List // least recently used first; active and queued entries cannot be evicted
	waiting      []*countryEntry
	workers      int
	limitedUntil time.Time
}

type countryEntry struct {
	ip           netip.Addr
	code         string
	refreshAfter time.Time
	failed       bool
	idle         *list.Element
}

func newStatusCountryCache(ctx context.Context, lookup func(context.Context, netip.Addr) (string, time.Duration, error)) *statusCountryCache {
	return &statusCountryCache{ctx: ctx, lookup: lookup, entries: make(map[netip.Addr]*countryEntry)}
}

// country is called while composing status snapshots. It never waits for
// IPinfo; the next snapshot picks up any completed result.
func (c *statusCountryCache) country(ip netip.Addr) string {
	if !ip.IsValid() {
		return ""
	}
	c.mu.Lock()
	now := time.Now()
	entry := c.entries[ip]
	unavailable := now.Before(c.limitedUntil) || c.ctx.Err() != nil
	switch {
	case entry == nil && !unavailable:
		if len(c.entries) == countryCacheLimit {
			oldest := c.idle.Front()
			if oldest == nil { // The entire cache is already waiting for a lookup.
				c.mu.Unlock()
				return ""
			}
			delete(c.entries, c.idle.Remove(oldest).(*countryEntry).ip)
		}
		entry = &countryEntry{ip: ip}
		c.entries[ip] = entry
		c.enqueue(entry)
	case entry != nil && entry.idle != nil:
		if !unavailable && !now.Before(entry.refreshAfter) {
			c.idle.Remove(entry.idle)
			entry.idle = nil
			c.enqueue(entry)
		} else {
			c.idle.MoveToBack(entry.idle)
		}
	}
	code := ""
	if entry != nil {
		code = entry.code
		unavailable = unavailable || entry.failed
	}
	c.mu.Unlock()
	if code == "" && unavailable {
		if local := iploc.IPCountry(ip); local != "ZZ" {
			return local
		}
	}
	return code
}

// Caller holds mu. The FIFO ensures that later rows also get a turn when a
// snapshot contains more addresses than can be looked up in parallel.
func (c *statusCountryCache) enqueue(entry *countryEntry) {
	c.waiting = append(c.waiting, entry)
	if c.workers < countryConcurrency {
		c.workers++
		go c.run()
	}
}

func (c *statusCountryCache) run() {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer func() { c.workers-- }()
	for len(c.waiting) > 0 && c.ctx.Err() == nil {
		entry := c.waiting[0]
		c.waiting[0] = nil
		c.waiting = c.waiting[1:]
		c.mu.Unlock()
		code, retryAfter, err := c.lookup(c.ctx, entry.ip)
		c.mu.Lock()
		now := time.Now()
		entry.failed = err != nil || code == ""
		if entry.failed {
			entry.refreshAfter = now.Add(countryRetry)
		} else {
			entry.code = code
			entry.refreshAfter = now.Add(countryRefresh)
		}
		entry.idle = c.idle.PushBack(entry)
		if retryAfter > 0 {
			entry.refreshAfter = now.Add(retryAfter)
			if entry.refreshAfter.After(c.limitedUntil) {
				c.limitedUntil = entry.refreshAfter
			}
			// Drop unstarted requests. Rows still on screen can enqueue them
			// again after the limit expires.
			for _, pending := range c.waiting {
				pending.idle = c.idle.PushBack(pending)
			}
			c.waiting = nil
		}
	}
}
