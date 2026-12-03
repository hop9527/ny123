package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nekopass/nekopass/internal/ddns"
)

// ipService answers like an IP lookup service: with body, or with status
// when it is not 200, after delay.
func ipService(t *testing.T, status int, body string, delay time.Duration) (string, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &hits
}

// A service the network cannot reach does not hide the address: the next one
// answers, and later lookups start with the service that answered.
func TestPublicIPLookupFallsBackAndRemembersTheServiceThatAnswered(t *testing.T) {
	previous := publicIPAttempt
	publicIPAttempt = 300 * time.Millisecond
	t.Cleanup(func() { publicIPAttempt = previous })
	refused, refusedHits := ipService(t, http.StatusForbidden, "", 0)
	hanging, hangingHits := ipService(t, http.StatusOK, "203.0.113.9", 5*time.Second)
	working, workingHits := ipService(t, http.StatusOK, "27.44.143.216\n", 0)
	client := ddns.NewClient()
	defer client.Close()
	lookup := &publicIPLookup{sources: []string{refused, hanging, working}}

	started := time.Now()
	if got := lookup.find(context.Background(), client); got != "27.44.143.216" {
		t.Fatalf("address %q", got)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("a hanging service held the lookup for %v", elapsed)
	}
	if refusedHits.Load() != 1 || hangingHits.Load() != 1 || workingHits.Load() != 1 {
		t.Fatalf("hits %d/%d/%d", refusedHits.Load(), hangingHits.Load(), workingHits.Load())
	}
	// The next lookup asks the service that answered first.
	if got := lookup.find(context.Background(), client); got != "27.44.143.216" {
		t.Fatalf("second address %q", got)
	}
	if refusedHits.Load() != 1 || hangingHits.Load() != 1 || workingHits.Load() != 2 {
		t.Fatalf("second lookup hits %d/%d/%d", refusedHits.Load(), hangingHits.Load(), workingHits.Load())
	}
}

// Answers that are not a public address of the family are skipped.
func TestPublicIPLookupSkipsInvalidAnswers(t *testing.T) {
	private, _ := ipService(t, http.StatusOK, "192.168.1.10", 0)
	page, _ := ipService(t, http.StatusOK, "<html>Current IP Address: 1.2.3.4</html>", 0)
	v6, _ := ipService(t, http.StatusOK, "2001:db8::7", 0)
	public, _ := ipService(t, http.StatusOK, "198.51.100.20", 0)
	client := ddns.NewClient()
	defer client.Close()
	lookup := &publicIPLookup{sources: []string{private, page, v6, public}}
	if got := lookup.find(context.Background(), client); got != "198.51.100.20" {
		t.Fatalf("address %q", got)
	}
	none := &publicIPLookup{sources: []string{private, page, v6}}
	if got := none.find(context.Background(), client); got != "" {
		t.Fatalf("address %q from services without a public IPv4", got)
	}
}
