package release

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVersionComparison(t *testing.T) {
	first, next := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for _, c := range []struct {
		target, current string
		want            bool
	}{
		{next, first, true}, {first, first, false}, {next, "v0.20.4", true},
		{"v0.20.4", next, false}, {"v0.10.0", "v0.9.0", true},
		{"v1.0.0", "v1.0.0", false}, {"evil", "v0.9.0", false},
	} {
		if Newer(c.target, c.current) != c.want {
			t.Fatalf("Newer(%q, %q) want %v", c.target, c.current, c.want)
		}
	}
}

func TestLatestReadsPublishedManifest(t *testing.T) {
	const commit = "abcdef0123456789abcdef0123456789abcdef01"
	const date = "2026-12-01T12:00:00Z"
	if got := NewClient().URL; got != "https://ny333.fluxapi.pro/version.json" {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		name, body, date string
		status           int
		ok               bool
	}{
		{"published", `{"version":"` + commit + `","published_at":"` + date + `","url":"https://invalid.example"}`, date, 200, true},
		{"minimal", `{"version":"` + commit + `"}`, "", 200, true},
		{"missing", "", "", 404, false},
		{"redirect", "", "", 302, false},
		{"invalid commit", `{"version":"a1b2c3"}`, "", 200, false},
		{"uppercase", `{"version":"` + strings.ToUpper(commit) + `"}`, "", 200, false},
		{"release tag", `{"version":"v0.20.4"}`, "", 200, false},
		{"bad date", `{"version":"` + commit + `","published_at":"invalid"}`, "", 200, false},
		{"too large", `{"version":"` + commit + `"}` + strings.Repeat(" ", 4096), "", 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/version.json" || r.Header.Get("Cache-Control") != "no-cache" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					return
				}
				if tc.status == http.StatusFound {
					w.Header().Set("Location", "/other.json")
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			defer server.Close()
			c := NewClient()
			c.URL = server.URL + "/version.json"
			info, err := c.Latest(context.Background())
			if (err == nil) != tc.ok {
				t.Fatalf("unexpected validity: %v", err)
			}
			if tc.ok && (info.Version != commit || info.PublishedAt != tc.date || info.URL != c.URL) {
				t.Fatalf("unexpected update: %+v", info)
			}
		})
	}
}
