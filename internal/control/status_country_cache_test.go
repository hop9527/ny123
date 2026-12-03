package control

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"
)

type countryReply struct {
	code  string
	retry time.Duration
	err   error
}

type countryRequest struct {
	ip    netip.Addr
	reply chan countryReply
}

func testCountryCache(t *testing.T) (*statusCountryCache, chan countryRequest) {
	t.Helper()
	requests := make(chan countryRequest, countryConcurrency)
	cache := newStatusCountryCache(t.Context(), func(ctx context.Context, ip netip.Addr) (string, time.Duration, error) {
		q := countryRequest{ip, make(chan countryReply, 1)}
		select {
		case requests <- q:
		case <-ctx.Done():
			return "", 0, ctx.Err()
		}
		select {
		case answer := <-q.reply:
			return answer.code, answer.retry, answer.err
		case <-ctx.Done():
			return "", 0, ctx.Err()
		}
	})
	return cache, requests
}

func nextCountryRequest(t *testing.T, requests chan countryRequest) countryRequest {
	t.Helper()
	select {
	case query := <-requests:
		return query
	case <-time.After(3 * time.Second):
		t.Fatal("country lookup did not start")
		return countryRequest{}
	}
}

func waitCountryIdle(t *testing.T, cache *statusCountryCache) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cache.mu.Lock()
		idle := cache.workers == 0
		cache.mu.Unlock()
		if idle {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("country lookup workers still running")
}

func expireCountry(cache *statusCountryCache, ip netip.Addr) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.entries[ip].refreshAfter = time.Time{}
}

func TestStatusCountryCacheCoalescesAndRetainsConfirmedCountry(t *testing.T) {
	cache, requests := testCountryCache(t)
	ip := netip.MustParseAddr("8.8.8.8")
	var readers sync.WaitGroup
	for range 24 {
		readers.Go(func() {
			if got := cache.country(ip); got != "" {
				t.Errorf("unanswered primary should be pending, got %q", got)
			}
		})
	}
	readers.Wait()
	nextCountryRequest(t, requests).reply <- countryReply{code: "JP"}
	waitCountryIdle(t, cache)
	if got := cache.country(ip); got != "JP" || len(requests) != 0 {
		t.Fatalf("primary result %q, duplicate requests %d", got, len(requests))
	}
	if ttl := time.Until(cache.entries[ip].refreshAfter); ttl > countryRefresh || ttl < countryRefresh-time.Minute {
		t.Fatalf("unexpected successful cache lifetime %v", ttl)
	}
	expireCountry(cache, ip)
	if got := cache.country(ip); got != "JP" {
		t.Fatalf("stale country lost during refresh: %q", got)
	}
	nextCountryRequest(t, requests).reply <- countryReply{err: errors.New("unavailable")}
	waitCountryIdle(t, cache)
	if got := cache.country(ip); got != "JP" || len(requests) != 0 {
		t.Fatalf("last confirmed country lost during failure cooldown: %q", got)
	}
}

func TestStatusCountryCacheOfflineUntilRecovery(t *testing.T) {
	cache, requests := testCountryCache(t)
	ip := netip.MustParseAddr("8.8.8.8")
	cache.country(ip)
	nextCountryRequest(t, requests).reply <- countryReply{err: errors.New("timeout")}
	waitCountryIdle(t, cache)
	if got := cache.country(ip); got != "US" {
		t.Fatalf("offline fallback = %q", got)
	}
	expireCountry(cache, ip)
	if got := cache.country(ip); got != "US" {
		t.Fatalf("lost fallback during retry: %q", got)
	}
	nextCountryRequest(t, requests).reply <- countryReply{code: "JP"}
	waitCountryIdle(t, cache)
	if got := cache.country(ip); got != "JP" {
		t.Fatalf("primary did not supersede fallback: %q", got)
	}
}

func TestStatusCountryCacheBacksOffAcrossAddresses(t *testing.T) {
	cache, requests := testCountryCache(t)
	var last netip.Addr
	for i := range countryConcurrency + 8 {
		last = netip.AddrFrom4([4]byte{8, 8, 8, byte(i + 1)})
		cache.country(last)
	}
	started := make([]countryRequest, countryConcurrency)
	for i := range started {
		started[i] = nextCountryRequest(t, requests)
	}
	started[0].reply <- countryReply{err: errors.New("limited"), retry: time.Hour}
	// Keep all other workers occupied until the response has set the pause.
	deadline := time.Now().Add(3 * time.Second)
	for {
		cache.mu.Lock()
		paused := cache.limitedUntil.After(time.Now().Add(59 * time.Minute))
		cache.mu.Unlock()
		if paused {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("provider limit did not take effect")
		}
		time.Sleep(time.Millisecond)
	}
	for _, query := range started[1:] {
		query.reply <- countryReply{code: "JP"}
	}
	waitCountryIdle(t, cache)
	if got := cache.country(netip.MustParseAddr("8.8.4.4")); got != "US" || len(requests) != 0 {
		t.Fatalf("global backoff should use local data for new IP, got %q", got)
	}
	cache.mu.Lock()
	cache.limitedUntil = time.Time{}
	cache.mu.Unlock()
	cache.country(last)
	query := nextCountryRequest(t, requests)
	if query.ip != last {
		t.Fatalf("unexpected lookup after backoff: %v", query.ip)
	}
	query.reply <- countryReply{code: "DE"}
	waitCountryIdle(t, cache)
	if got := cache.country(last); got != "DE" {
		t.Fatalf("queued address failed to recover: %q", got)
	}
}

func TestStatusCountryCacheLimitsActiveAndQueuedWork(t *testing.T) {
	cache, requests := testCountryCache(t)
	address := func(i int) netip.Addr { return netip.AddrFrom4([4]byte{12, 1, byte(i >> 8), byte(i)}) }
	for i := range countryCacheLimit + 1 {
		cache.country(address(i))
	}
	query := nextCountryRequest(t, requests)
	cache.mu.Lock()
	workers, size := cache.workers, len(cache.entries)
	cache.mu.Unlock()
	if workers != countryConcurrency || size != countryCacheLimit {
		t.Fatalf("workers %d, entries %d", workers, size)
	}
	query.reply <- countryReply{code: "JP"}
	// The just-freed worker proceeds to a previously queued address without
	// requiring another snapshot. This also makes its completed entry idle.
	for {
		next := nextCountryRequest(t, requests)
		if next.ip == address(countryConcurrency) {
			break
		}
	}
	cache.country(address(countryCacheLimit))
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.entries[address(countryCacheLimit)] == nil || cache.entries[query.ip] != nil || len(cache.entries) != countryCacheLimit {
		t.Fatal("cache failed to replace the completed entry while saturated")
	}
}
