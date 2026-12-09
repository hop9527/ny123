package agent

import (
	"sync"
	"time"
)

// Admission for new UDP associations, per source address. A rule's UDP port
// takes a datagram from any address, and every new source address + port costs
// a goroutine, an exit dial and a session slot, so a port scan or a spoofed
// source burst could otherwise create thousands of sessions that never carry
// traffic. Established associations are not counted again: the guard is asked
// once, when an address first appears on a rule.

const (
	// udpSessionBurst is how many new associations one address may open back
	// to back. Well above what a client behind CGNAT opens after a restart.
	udpSessionBurst = 500
	// udpSessionRate is the sustained number of new associations per second.
	udpSessionRate = 50.0
	// Idle buckets are dropped rather than kept for every address that ever
	// sent a datagram.
	udpSessionIdleEvict = 10 * time.Minute
	udpSessionSweep     = time.Minute
	udpSessionEntries   = 1 << 14
)

type udpSessionBucket struct {
	tokens   float64
	lastFill time.Time
	lastUse  time.Time
}

type udpSessionGuard struct {
	mu        sync.Mutex
	buckets   map[string]*udpSessionBucket
	lastSweep time.Time
	// now is replaced in tests so refill and eviction are deterministic.
	now func() time.Time
}

func newUDPSessionGuard() *udpSessionGuard {
	return &udpSessionGuard{buckets: map[string]*udpSessionBucket{}, now: time.Now}
}

// allow takes one token for a new association from ip. It reports false once
// the address is over its burst and refill, and the caller drops the datagram
// instead of opening a session.
func (g *udpSessionGuard) allow(ip string) bool {
	if ip == "" {
		return true
	}
	now := g.now()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sweepLocked(now)
	bucket := g.buckets[ip]
	if bucket == nil {
		if len(g.buckets) >= udpSessionEntries {
			return true
		}
		bucket = &udpSessionBucket{tokens: udpSessionBurst, lastFill: now}
		g.buckets[ip] = bucket
	}
	elapsed := now.Sub(bucket.lastFill).Seconds()
	if elapsed > 0 {
		bucket.tokens = min(udpSessionBurst, bucket.tokens+elapsed*udpSessionRate)
		bucket.lastFill = now
	}
	bucket.lastUse = now
	if bucket.tokens < 1 {
		return false
	}
	bucket.tokens--
	return true
}

func (g *udpSessionGuard) sweepLocked(now time.Time) {
	if now.Sub(g.lastSweep) < udpSessionSweep {
		return
	}
	g.lastSweep = now
	for ip, bucket := range g.buckets {
		if now.Sub(bucket.lastUse) < udpSessionIdleEvict {
			continue
		}
		delete(g.buckets, ip)
	}
}
