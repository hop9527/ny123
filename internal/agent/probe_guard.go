package agent

import (
	"net"
	"sync"
	"time"
)

// Probe and scan admission for the tunnel's public TCP port. Nothing here
// authenticates a peer: the guard only keeps a host that keeps sending bytes
// the tunnel cannot parse from costing a goroutine and a policy lookup per
// connection. Legitimate peers never match these counters, because a tunnel
// connection is recognised by its magic before any strike is recorded.

const (
	// probeStrikeLimit is how many unparseable connections one address may
	// open inside probeStrikeWindow before it is dropped without a reply.
	probeStrikeLimit  = 8
	probeStrikeWindow = 10 * time.Minute
	probeBlockFor     = 10 * time.Minute
	// Bounds the map a scanner with a large address pool can grow.
	probeGuardEntries = 1 << 14
	probeSweepEvery   = time.Minute
)

type probeSite struct {
	strikes  int
	expires  time.Time
	blocked  time.Time
	lastSeen time.Time
}

type probeGuard struct {
	mu        sync.Mutex
	sites     map[string]*probeSite
	lastSweep time.Time
}

func newProbeGuard() *probeGuard {
	return &probeGuard{sites: map[string]*probeSite{}}
}

// blocked reports whether ip is currently being dropped on sight.
func (g *probeGuard) blocked(ip string) bool {
	if ip == "" {
		return false
	}
	now := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	site := g.sites[ip]
	if site == nil {
		return false
	}
	if now.Before(site.blocked) {
		return true
	}
	if !site.expires.After(now) {
		delete(g.sites, ip)
	}
	return false
}

// strike records one connection ip sent that the tunnel could not parse. It
// returns true once ip is blocked, so the caller can close immediately.
func (g *probeGuard) strike(ip string) bool {
	if ip == "" {
		return false
	}
	now := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sweepLocked(now)
	site := g.sites[ip]
	if site == nil {
		if len(g.sites) >= probeGuardEntries {
			return false
		}
		site = &probeSite{}
		g.sites[ip] = site
	}
	if !site.expires.After(now) {
		site.strikes = 0
		site.expires = now.Add(probeStrikeWindow)
	}
	site.lastSeen = now
	site.strikes++
	if site.strikes >= probeStrikeLimit {
		site.blocked = now.Add(probeBlockFor)
		site.strikes = 0
		site.expires = site.blocked
		return true
	}
	return false
}

// sweepLocked removes entries that neither count strikes nor block anyone, so
// the map tracks live offenders instead of every address that ever probed.
func (g *probeGuard) sweepLocked(now time.Time) {
	if now.Sub(g.lastSweep) < probeSweepEvery {
		return
	}
	g.lastSweep = now
	for ip, site := range g.sites {
		if now.Before(site.blocked) || site.expires.After(now) {
			continue
		}
		delete(g.sites, ip)
	}
}

// httpMethods are the request methods a browser or a proxy sends in capitals.
// A first read that starts with one of them is a decoy visitor or the
// UDP-over-TCP stream, and must reach the camouflage handler instead of being
// counted as a scan.
var httpMethods = [][4]byte{
	{'G', 'E', 'T', ' '},
	{'P', 'O', 'S', 'T'},
	{'H', 'E', 'A', 'D'},
	{'P', 'U', 'T', ' '},
	{'O', 'P', 'T', 'I'},
	{'P', 'A', 'T', 'C'},
	{'D', 'E', 'L', 'E'},
	{'C', 'O', 'N', 'N'},
	{'T', 'R', 'A', 'C'},
}

// looksLikeHTTP reports whether the first four bytes begin an HTTP request.
func looksLikeHTTP(probe [4]byte) bool {
	for _, method := range httpMethods {
		if probe == method {
			return true
		}
	}
	return false
}

// remoteIP is the host part of a connection's remote address, empty when the
// address is missing or has no host part.
func remoteIP(c net.Conn) string {
	if c == nil || c.RemoteAddr() == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(c.RemoteAddr().String())
	if err != nil {
		return c.RemoteAddr().String()
	}
	return host
}
