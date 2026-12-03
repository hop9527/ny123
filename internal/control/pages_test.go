package control

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestPageRoutesAndSafeReturns(t *testing.T) {
	if route, ok := resolvePage("/admin/orders"); !ok || !route.admin {
		t.Fatal("administrator order page route invalid")
	}
	if safeNext("/admin/orders?user_id=5", false) != "/" || safeNext("/admin/orders?user_id=5", true) != "/admin/orders?user_id=5" {
		t.Fatal("administrator order return scope invalid")
	}
	if route, ok := resolvePage("/admin/nodes/123/protocols"); !ok || !route.admin || route.nodeID != 123 {
		t.Fatal("protocol page route invalid")
	}
	for _, path := range []string{"/admin/nodes/0/protocols", "/admin/nodes/01/protocols", "/admin/nodes/-1/protocols"} {
		if _, ok := resolvePage(path); ok {
			t.Fatal("invalid protocol page accepted")
		}
	}
	if safeNext("/admin/nodes/123/protocols", false) != "/" || safeNext("/admin/nodes/123/protocols", true) != "/admin/nodes/123/protocols" {
		t.Fatal("protocol page return scope invalid")
	}
	if route, ok := resolvePage("/admin/nodes/123/ddns"); !ok || !route.admin || route.nodeID != 123 {
		t.Fatal("DDNS page route invalid")
	}
	for _, path := range []string{"/admin/nodes/0/ddns", "/admin/nodes/01/ddns", "/admin/nodes/-1/ddns", "/admin/nodes/999999999999999999999/ddns"} {
		if _, ok := resolvePage(path); ok {
			t.Fatal("invalid DDNS page route accepted")
		}
	}
	if safeNext("/admin/nodes/123/ddns", false) != "/" || safeNext("/admin/nodes/123/ddns", true) != "/admin/nodes/123/ddns" {
		t.Fatal("DDNS return scope invalid")
	}
	for path, want := range map[string]pageRoute{
		"/": {}, "/profile": {}, "/forward_rules": {}, "/node_status": {}, "/tickets": {}, "/referrals": {}, "/shop": {}, "/orders": {},
		"/login": {guestOnly: true}, "/register": {guestOnly: true},
		"/admin": {admin: true}, "/admin/announcements": {admin: true}, "/admin/users": {admin: true},
		"/admin/plans": {admin: true}, "/admin/nodes": {admin: true}, "/admin/node_groups": {admin: true},
		"/admin/tickets": {admin: true}, "/admin/payment_gateways": {admin: true}, "/admin/settings": {admin: true},
		"/admin/users/123/forward_rules": {admin: true, userID: 123}, "/admin/nodes/123/ip-recovery": {admin: true, nodeID: 123},
	} {
		p, ok := resolvePage(path)
		if !ok || p != want {
			t.Fatalf("bad page %s: %+v", path, p)
		}
	}
	for _, path := range []string{"/unknown", "/pages/admin.html", "/admin/users/0/forward_rules", "/admin/users/-1/forward_rules", "/admin/users/01/forward_rules", "/admin/users/999999999999999999999999/forward_rules"} {
		if _, ok := resolvePage(path); ok {
			t.Fatalf("unexpected route %s", path)
		}
	}
	for _, raw := range []string{"https://evil.example", "//evil.example", "/\\evil.example", "/login", "/unknown", "/admin#fragment", "/admin\r\nLocation: https://evil.example"} {
		if got := safeNext(raw, true); got != "/" {
			t.Fatalf("unsafe redirect %q => %q", raw, got)
		}
	}
	if safeNext("/admin/users/123/forward_rules", false) != "/" {
		t.Fatal("regular user can return to admin")
	}
	if safeNext("/admin/users/123/forward_rules?test=1", true) != "/admin/users/123/forward_rules?test=1" {
		t.Fatal("valid deep return rejected")
	}
	if safeNext("/forward_rules", false) != "/forward_rules" {
		t.Fatal("valid user return rejected")
	}
}

func TestPublicAppEntry(t *testing.T) {
	dir := t.TempDir()
	const app = "<!doctype html><title>Panel</title>"
	handler := New(nil).Handler(WebFiles(os.DirFS(dir)))
	missing := httptest.NewRecorder()
	handler.ServeHTTP(missing, httptest.NewRequest(http.MethodGet, "/login", nil))
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing application document: %d", missing.Code)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(app), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/login?next=%2Fprofile", "/register"} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(method, path, nil))
			if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
				t.Fatalf("%s %s: %d %v", method, path, w.Code, w.Header())
			}
			if method == http.MethodGet && w.Body.String() != app || method == http.MethodHead && w.Body.Len() != 0 {
				t.Fatalf("%s %s: unexpected document %q", method, path, w.Body.String())
			}
		}
	}
	settingsPage := httptest.NewRecorder()
	handler.ServeHTTP(settingsPage, httptest.NewRequest(http.MethodGet, "/admin/nodes/1/servers/1/terminal?settings=1", nil))
	if settingsPage.Code != http.StatusNotFound {
		t.Fatalf("removed terminal settings page returned %d", settingsPage.Code)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/index.html", nil))
	if w.Code != http.StatusPermanentRedirect || w.Header().Get("Location") != "/" {
		t.Fatalf("index.html: %d %v", w.Code, w.Header())
	}
}

func TestPublicFavicon(t *testing.T) {
	const icon = "\x00\x00\x01\x00icon"
	files := fstest.MapFS{"favicon.ico": {Data: []byte(icon)}}
	handler := New(nil).Handler(WebFiles(files))
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, "/favicon.ico", nil))
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/x-icon" || w.Header().Get("Cache-Control") != "public, no-cache" {
			t.Fatalf("%s favicon: %d %v", method, w.Code, w.Header())
		}
		if method == http.MethodGet && w.Body.String() != icon || method == http.MethodHead && w.Body.Len() != 0 {
			t.Fatalf("%s favicon: unexpected body %q", method, w.Body.String())
		}
	}
}

func TestAgentDownloadAllowlist(t *testing.T) {
	handler := New(nil).Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for path, status := range map[string]int{
		testUpdateCommit + "/nekopass-agent-linux-amd64": 200,
		testUpdateCommit + "/nekopass-agent-linux-arm64": 200,
		testUpdateCommit + "/SHA256SUMS":                 200,
		testUpdateCommit + "/install-agent.sh":           200,
		testUpdateCommit + "/config.env":                 404,
		testUpdateCommit + "/subdir/SHA256SUMS":          404,
		"latest/install-agent.sh":                        404,
	} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest("GET", "/downloads/ny123/"+path, nil))
		if res.Code != status {
			t.Errorf("%s: got %d, want %d", path, res.Code, status)
		}
	}
}

func TestPublishedVersionFile(t *testing.T) {
	dir := t.TempDir()
	const content = `{"version":"` + testUpdateCommit + `"}`
	if err := os.WriteFile(filepath.Join(dir, "version.json"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	handler := New(nil).Handler(http.FileServer(http.Dir(dir)))
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, "/version.json", nil))
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("%s version.json: status %d, headers %v", method, w.Code, w.Header())
		}
		if method == http.MethodGet && w.Body.String() != content || method == http.MethodHead && w.Body.Len() != 0 {
			t.Fatalf("%s returned unexpected body %q", method, w.Body.String())
		}
	}
}
func TestPageAccessAndProfileScope(t *testing.T) {
	p := testDB(t)
	ctx := context.Background()
	adminID, _ := testUser(t, p, 1<<20, 10, true)
	uid, _ := testUser(t, p, 1<<20, 10, false)
	tokens := map[int64]string{}
	for _, id := range []int64{adminID, uid} {
		token := Secret()
		if _, err := p.Exec(ctx, "INSERT INTO sessions(token_hash,user_id,expires_at) VALUES($1,$2,now()+interval '1 hour')", Hash(token), id); err != nil {
			t.Fatal(err)
		}
		tokens[id] = token
	}
	s := New(p)
	h := s.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.Method != "HEAD" {
			fmt.Fprint(w, "document:"+r.URL.Path)
		}
	}))
	request := func(actor int64, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		if actor != 0 {
			r.AddCookie(&http.Cookie{Name: "nekopass_session_http", Value: tokens[actor]})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, path := range []string{"/", "/profile", "/forward_rules", "/node_status", "/admin", "/admin/users"} {
		w := request(0, path)
		if w.Code != 303 {
			t.Fatalf("anonymous %s: %d", path, w.Code)
		}
		location, err := url.Parse(w.Header().Get("Location"))
		if err != nil || location.Path != "/login" || location.Query().Get("next") != path {
			t.Fatal("return destination lost", w.Header())
		}
	}
	if w := request(0, "/login"); w.Code != 200 || w.Body.String() != "document:/" {
		t.Fatal("login document missing")
	}
	for _, path := range []string{"/", "/profile", "/forward_rules", "/node_status"} {
		w := request(uid, path)
		if w.Code != 200 || w.Body.String() != "document:/" {
			t.Fatalf("user page %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	for _, path := range []string{"/admin", "/admin/users", "/admin/plans", "/admin/nodes", "/admin/node_groups", "/admin/announcements", fmt.Sprintf("/admin/users/%d/forward_rules", uid)} {
		if w := request(uid, path); w.Code != 403 || strings.Contains(w.Body.String(), "document:") {
			t.Fatalf("admin HTML exposed: %s", path)
		}
		if w := request(adminID, path); w.Code != 200 || w.Body.String() != "document:/" {
			t.Fatalf("admin page unavailable %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	for _, path := range []string{"/pages/admin_users.html", "/pages/home.html", "/not-found", "/admin/users/9223372036854775807/forward_rules"} {
		if w := request(adminID, path); w.Code != 404 {
			t.Fatalf("unexpected fallback %s: %d", path, w.Code)
		}
	}
	if w := request(adminID, "/login?next=%2Fadmin%2Fplans"); w.Code != 303 || w.Header().Get("Location") != "/admin/plans" {
		t.Fatal("logged-in redirect failed")
	}
	if w := request(uid, "/admin/"); w.Code != 308 || w.Header().Get("Location") != "/admin" {
		t.Fatal("canonical route missing")
	}
	if w := request(0, "/assets/test.js"); w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Fatal("shared static assets unavailable")
	}
	if w := request(uid, "/api/v1/admin/users"); w.Code != 403 {
		t.Fatal("admin user API leaked")
	}
	if w := request(uid, "/api/v1/admin/announcement"); w.Code != 403 {
		t.Fatal("admin announcement API leaked")
	}
	w := request(adminID, "/api/v1/profile")
	if w.Code != 200 || strings.Count(w.Body.String(), "\"username\"") != 1 {
		t.Fatalf("user-facing profile loads other users: %s", w.Body.String())
	}
	if w = request(adminID, fmt.Sprintf("/api/v1/admin/users/%d", uid)); w.Code != 200 || !strings.Contains(w.Body.String(), fmt.Sprintf("\"id\":%d", uid)) {
		t.Fatal("managed profile unavailable", w.Body.String())
	}
}
