package agent

import (
	"net"
	"testing"
	"time"
)

func TestProbeGuardBlocksAfterStrikeLimit(t *testing.T) {
	g := newProbeGuard()
	ip := "198.51.100.7"
	for i := 1; i < probeStrikeLimit; i++ {
		if g.strike(ip) {
			t.Fatalf("blocked after %d strikes, limit is %d", i, probeStrikeLimit)
		}
		if g.blocked(ip) {
			t.Fatalf("blocked before the strike limit")
		}
	}
	if !g.strike(ip) {
		t.Fatal("limit strike did not block")
	}
	if !g.blocked(ip) {
		t.Fatal("blocked address admitted")
	}
	if g.blocked("198.51.100.8") {
		t.Fatal("other address blocked")
	}
	if g.blocked("") || g.strike("") {
		t.Fatal("empty address took part in blocking")
	}
}

func TestProbeGuardExpiresBlockAndEntry(t *testing.T) {
	g := newProbeGuard()
	ip := "203.0.113.9"
	now := time.Now()
	// A block that already elapsed and a window that already closed.
	g.sites[ip] = &probeSite{expires: now.Add(-time.Minute), blocked: now.Add(-time.Second)}
	if g.blocked(ip) {
		t.Fatal("expired block still enforced")
	}
	if _, ok := g.sites[ip]; ok {
		t.Fatal("expired entry was kept")
	}
}

func TestLooksLikeHTTPAcceptsRequestsOnly(t *testing.T) {
	for _, probe := range [][4]byte{{'G', 'E', 'T', ' '}, {'P', 'O', 'S', 'T'}, {'C', 'O', 'N', 'N'}} {
		if !looksLikeHTTP(probe) {
			t.Fatalf("%q not treated as HTTP", probe)
		}
	}
	for _, probe := range [][4]byte{{0x16, 0x03, 0x01, 0x00}, {'N', 'P', 'T', 1}, {0xde, 0xad, 0xbe, 0xef}, {'g', 'e', 't', ' '}} {
		if looksLikeHTTP(probe) {
			t.Fatalf("%q treated as HTTP", probe)
		}
	}
}

func TestRemoteIPHandlesMissingAddress(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	if got := remoteIP(nil); got != "" {
		t.Fatalf("nil conn returned %q", got)
	}
	if got := remoteIP(server); got == "" {
		t.Fatal("pipe address was dropped")
	}
}
