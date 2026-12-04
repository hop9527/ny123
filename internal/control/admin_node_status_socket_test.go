package control

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nekopass/nekopass/internal/wsconn"
)

// statusSocketServer serves serveStatusSocket with a fake inventory that
// counts its answers.
func statusSocketServer(t *testing.T, answer func(n int64) (string, bool)) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wsconn.Accept(w, r, wsconn.AcceptOptions{SameOrigin: true, MaxMessage: 64}, func(ws *wsconn.Conn) {
			serveStatusSocket(ws, func(context.Context) (string, bool) { return answer(calls.Add(1)) })
		})
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

// statusSocketServerWake is statusSocketServer with a wake channel, as the
// real socket uses for samples that arrive between pulls.
func statusSocketServerWake(t *testing.T, answer func() (string, bool), wake chan struct{}) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wsconn.Accept(w, r, wsconn.AcceptOptions{SameOrigin: true, MaxMessage: 64}, func(ws *wsconn.Conn) {
			serveStatusSocketWake(ws, func(context.Context) (string, bool) { return answer() }, wake)
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func dialStatus(t *testing.T, srv *httptest.Server) *wsconn.Conn {
	t.Helper()
	ws, err := wsconn.Dial(t.Context(), "ws"+strings.TrimPrefix(srv.URL, "http")+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	return ws
}

func pull(t *testing.T, ws *wsconn.Conn) {
	t.Helper()
	if err := wsconn.SendText(ws, "pull"); err != nil {
		t.Fatal(err)
	}
}

// receiveStatus returns the next answer, or "" when none arrives in time or
// the socket closed.
func receiveStatus(ws *wsconn.Conn, within time.Duration) (string, error) {
	_ = ws.SetReadDeadline(time.Now().Add(within))
	data, text, err := wsconn.Receive(ws)
	if err != nil {
		return "", err
	}
	if !text {
		return "", fmt.Errorf("binary answer %q", data)
	}
	return string(data), nil
}

func TestStatusSocketPaceAndSharedAnswers(t *testing.T) {
	srv, calls := statusSocketServer(t, func(n int64) (string, bool) { return fmt.Sprintf(`[{"answer":%d}]`, n), true })
	ws := dialStatus(t, srv)
	pull(t, ws)
	first, err := receiveStatus(ws, 3*time.Second)
	if err != nil || first != `[{"answer":1}]` {
		t.Fatalf("first answer %q: %v", first, err)
	}
	firstAt := time.Now()
	pull(t, ws)
	second, err := receiveStatus(ws, 3*time.Second)
	if err != nil || second != `[{"answer":2}]` {
		t.Fatalf("second answer %q: %v", second, err)
	}
	if gap := time.Since(firstAt); gap < statusPullInterval-50*time.Millisecond {
		t.Fatalf("answers %v apart, want at least %v", gap, statusPullInterval)
	}
	// Other messages are no pulls; pulls sent together share answers.
	if err = wsconn.SendBinary(ws, []byte("pull")); err != nil {
		t.Fatal(err)
	}
	if err = wsconn.SendText(ws, "refresh"); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		pull(t, ws)
	}
	answers := 0
	for {
		if _, err = receiveStatus(ws, 1500*time.Millisecond); err != nil {
			break
		}
		answers++
	}
	if answers < 1 || answers > 2 || calls.Load() != int64(2+answers) {
		t.Fatalf("4 pulls got %d answers from %d inventory reads", answers, calls.Load()-2)
	}
}

func TestStatusSocketClosesWithoutPulls(t *testing.T) {
	saved := statusIdleTimeout
	statusIdleTimeout = time.Second
	t.Cleanup(func() { statusIdleTimeout = saved })
	srv, _ := statusSocketServer(t, func(n int64) (string, bool) { return "[]", true })
	ws := dialStatus(t, srv)
	// Pulls, answered every statusPullInterval, keep the socket open past
	// the idle timeout.
	started := time.Now()
	for time.Since(started) < 2500*time.Millisecond {
		pull(t, ws)
		if _, err := receiveStatus(ws, 3*time.Second); err != nil {
			t.Fatalf("socket closed while pulled: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	silent := time.Now()
	if answer, err := receiveStatus(ws, 4*time.Second); err == nil {
		t.Fatalf("unexpected answer %q", answer)
	}
	if waited := time.Since(silent); waited < 300*time.Millisecond || waited > 3*time.Second {
		t.Fatalf("idle socket closed after %v", waited)
	}
}

func TestStatusSocketEndsWithAccess(t *testing.T) {
	srv, calls := statusSocketServer(t, func(n int64) (string, bool) {
		if n == 1 {
			return "[]", true
		}
		return statusError("登录已失效，请重新登录"), false
	})
	ws := dialStatus(t, srv)
	pull(t, ws)
	if answer, err := receiveStatus(ws, 3*time.Second); err != nil || answer != "[]" {
		t.Fatalf("answer %q: %v", answer, err)
	}
	pull(t, ws)
	answer, err := receiveStatus(ws, 3*time.Second)
	var refusal struct{ Error string }
	if err != nil || json.Unmarshal([]byte(answer), &refusal) != nil || refusal.Error != "登录已失效，请重新登录" {
		t.Fatalf("refusal %q: %v", answer, err)
	}
	if more, err := receiveStatus(ws, 3*time.Second); err == nil {
		t.Fatalf("socket stayed open: %q", more)
	}
	if calls.Load() != 2 {
		t.Fatalf("%d inventory reads", calls.Load())
	}
}

func TestStatusSocketRefusesOtherSites(t *testing.T) {
	srv, calls := statusSocketServer(t, func(int64) (string, bool) { return "[]", true })
	req, _ := http.NewRequest("GET", srv.URL+"/", nil)
	for k, v := range map[string]string{"Connection": "Upgrade", "Upgrade": "websocket", "Sec-WebSocket-Version": "13",
		"Sec-WebSocket-Key": "AAAAAAAAAAAAAAAAAAAAAA==", "Origin": "https://attacker.example"} {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden || calls.Load() != 0 {
		t.Fatalf("cross-site upgrade: %d, %d reads", res.StatusCode, calls.Load())
	}
}

func TestProbeBootTime(t *testing.T) {
	boot := probeBootTime(json.RawMessage(`{"sampled_at":1764680000,"uptime_seconds":86400,"uptime_ready":true}`))
	if boot == nil || boot.Unix() != 1764680000-86400 {
		t.Fatalf("boot time %v", boot)
	}
	for _, metrics := range []string{``, `null`, `{"sampled_at":1764680000,"uptime_seconds":5}`, `{"uptime_seconds":5,"uptime_ready":true}`,
		`{"sampled_at":100,"uptime_seconds":100,"uptime_ready":true}`, `{"sampled_at":100,"uptime_seconds":-1,"uptime_ready":true}`, `{"sampled_at":"x"}`} {
		if boot := probeBootTime(json.RawMessage(metrics)); boot != nil {
			t.Errorf("%s: boot time %v", metrics, boot)
		}
	}
}
