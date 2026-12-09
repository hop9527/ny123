package agent

import (
	"testing"
	"time"
)

func TestUDPSessionGuardBurstsThenRefills(t *testing.T) {
	g := newUDPSessionGuard()
	now := time.Unix(1_700_000_000, 0)
	g.now = func() time.Time { return now }
	ip := "192.0.2.44"
	for i := 0; i < udpSessionBurst; i++ {
		if !g.allow(ip) {
			t.Fatalf("refused session %d inside the burst", i)
		}
	}
	if g.allow(ip) {
		t.Fatal("burst was not enforced")
	}
	// Another address keeps its own bucket.
	if !g.allow("192.0.2.45") {
		t.Fatal("unrelated address refused")
	}
	// One second refills udpSessionRate tokens.
	now = now.Add(time.Second)
	for i := 0; i < int(udpSessionRate); i++ {
		if !g.allow(ip) {
			t.Fatalf("refill refused token %d", i)
		}
	}
	if g.allow(ip) {
		t.Fatal("refill exceeded its rate")
	}
	// An empty address is always admitted; there is nothing to throttle.
	if !g.allow("") {
		t.Fatal("empty address refused")
	}
}

func TestUDPSessionGuardEvictsIdleBuckets(t *testing.T) {
	g := newUDPSessionGuard()
	now := time.Unix(1_700_000_000, 0)
	g.now = func() time.Time { return now }
	g.allow("198.51.100.20")
	if len(g.buckets) != 1 {
		t.Fatalf("expected one bucket, got %d", len(g.buckets))
	}
	now = now.Add(udpSessionIdleEvict + udpSessionSweep)
	g.allow("198.51.100.21")
	if _, ok := g.buckets["198.51.100.20"]; ok {
		t.Fatal("idle bucket was not evicted")
	}
}
