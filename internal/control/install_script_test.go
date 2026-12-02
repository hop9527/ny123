package control

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nekopass/nekopass/internal/release"
)

func TestInstallScriptRedirectsToThisCommitsInstaller(t *testing.T) {
	previous := release.Version
	t.Cleanup(func() { release.Version = previous })
	h := New(nil).Handler(http.NotFoundHandler())
	get := func(method string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "https://panel.example.test/install.sh", nil))
		return w
	}

	release.Version = testUpdateCommit
	for _, method := range []string{"GET", "HEAD"} {
		w := get(method)
		if w.Code != http.StatusFound || w.Header().Get("Location") != "/downloads/ny123/"+testUpdateCommit+"/install-agent.sh" {
			t.Fatalf("%s: HTTP %d to %q", method, w.Code, w.Header().Get("Location"))
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: redirect cacheable: %q", method, w.Header().Get("Cache-Control"))
		}
	}

	// Only source builds serve node downloads.
	for _, version := range []string{"dev", "v0.20.4"} {
		release.Version = version
		w := get("GET")
		if w.Code != http.StatusNotFound || w.Header().Get("Location") != "" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: HTTP %d to %q", version, w.Code, w.Header().Get("Location"))
		}
		if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") || !strings.Contains(w.Body.String(), "节点安装脚本") {
			t.Fatalf("%s: %q %q", version, w.Header().Get("Content-Type"), w.Body.String())
		}
	}
}
