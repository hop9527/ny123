package control

import (
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"
)

type ipinfoTestTransport func(*http.Request) (*http.Response, error)

func (send ipinfoTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return send(req)
}

func TestIPinfoCountryRequest(t *testing.T) {
	for _, tc := range []struct {
		name, ip, body, want string
		status               int
		quota                bool
	}{
		{"country", "8.8.8.8", "HK\n", "HK", 200, false},
		{"IPv6", "2001:4860:4860::8888", "JP\n", "JP", 200, false},
		{"mapped IPv4", "::ffff:8.8.8.8", "US", "US", 200, false},
		{"unknown", "8.8.8.8", "ZZ", "", 200, false},
		{"unassigned", "8.8.8.8", "XX", "", 200, false},
		{"empty", "8.8.8.8", "", "", 200, false},
		{"lowercase", "8.8.8.8", "hk", "", 200, false},
		{"long body", "8.8.8.8", "HK" + strings.Repeat(" ", 40), "", 200, false},
		{"bad status", "8.8.8.8", "HK", "", 503, false},
		{"rate limit", "8.8.8.8", "HK", "", 429, true},
		{"redirect", "8.8.8.8", "HK", "", 302, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ip := netip.MustParseAddr(tc.ip)
			client := *ipinfoCountryHTTP
			client.Transport = ipinfoTestTransport(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || req.URL.String() != "https://ipinfo.io/"+ip.Unmap().String()+"/country" || req.Header.Get("Accept") != "text/plain" {
					t.Fatalf("unexpected request %s %s", req.Method, req.URL)
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body)),
					Header: http.Header{"Retry-After": {"180"}, "Location": {"https://other.example/"}}}, nil
			})
			got, retry, err := requestIPinfoCountry(t.Context(), &client, ip)
			if got != tc.want || (err == nil) != (tc.want != "") {
				t.Fatalf("got %q with err %v", got, err)
			}
			if tc.quota {
				if retry != 3*time.Minute {
					t.Fatalf("wrong quota backoff %v", retry)
				}
			} else if retry != 0 {
				t.Fatalf("unexpected global backoff %v", retry)
			}
		})
	}
}

func TestIPinfoNoPrivateCountryLookup(t *testing.T) {
	client := &http.Client{Transport: ipinfoTestTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("external request for a non-public address")
		return nil, errors.New("unexpected request")
	})}
	for _, raw := range []string{"", "10.1.2.3", "100.64.0.1", "192.0.2.1", "2001:db8::1", "fd00::1234", "fe80::1%eth0", "::ffff:127.0.0.1"} {
		ip, _ := netip.ParseAddr(raw)
		if got, retry, err := requestIPinfoCountry(t.Context(), client, ip); got != "" || retry != 0 || err == nil {
			t.Fatalf("unexpected lookup result for %s", raw)
		}
	}
}

func TestIPinfoRetryAfter(t *testing.T) {
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	for header, want := range map[string]time.Duration{
		"": time.Hour, "invalid": time.Hour, "0": time.Minute, " 120 ": 2 * time.Minute,
		"1000000000": 24 * time.Hour, "99999999999999999999999999": 24 * time.Hour,
		now.Add(-time.Minute).Format(http.TimeFormat):   time.Minute,
		now.Add(5 * time.Hour).Format(http.TimeFormat):  5 * time.Hour,
		now.Add(48 * time.Hour).Format(http.TimeFormat): 24 * time.Hour,
	} {
		if got := ipinfoRetryAfter(header, now); got != want {
			t.Errorf("Retry-After %q = %v, want %v", header, got, want)
		}
	}
}
