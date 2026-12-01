package release

import (
	"context"
	"encoding/json"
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

func TestLatestUsesValidatedForkBranchHead(t *testing.T) {
	const commit = "abcdef0123456789abcdef0123456789abcdef01"
	const date = "2026-12-01T12:00:00Z"
	if got := NewClient().API; got != "https://api.github.com/repos/hop9527/ny123/branches/main" {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		branch, sha string
		ok          bool
	}{{"main", commit, true}, {"other", commit, false}, {"main", "a1b2c3", false},
		{"main", strings.ToUpper(commit), false}, {"main", "v0.20.4", false}} {
		t.Run(tc.branch+"/"+tc.sha, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(map[string]any{"name": tc.branch, "html_url": "https://invalid.example",
					"commit": map[string]any{"sha": tc.sha, "commit": map[string]any{"committer": map[string]string{"date": date}}}})
			}))
			defer server.Close()
			c := Client{HTTP: server.Client(), API: server.URL}
			info, err := c.Latest(context.Background())
			if (err == nil) != tc.ok {
				t.Fatalf("unexpected validity: %v", err)
			}
			if tc.ok && (info.Version != commit || info.PublishedAt != date || info.URL != "https://github.com/hop9527/ny123/commit/"+commit) {
				t.Fatalf("unexpected update: %+v", info)
			}
		})
	}
}
