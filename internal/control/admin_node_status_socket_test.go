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

// statusSocketServerPush serves serveStatusSocketPush with a metrics source,
// as the real status socket does for the one-second sample push.
func statusSocketServerPush(t *testing.T, answer func() (string, bool), metrics func() string) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wsconn.Accept(w, r, wsconn.AcceptOptions{SameOrigin: true, MaxMessage: 64}, func(ws *wsconn.Conn) {
			serveStatusSocketPush(ws, func(context.Context) (string, bool) { calls.Add(1); return answer() }, nil, metrics)
		})
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

// A viewer that never pulls still receives the samples: the push carries the
// metrics of every server without reading the inventory.
func TestStatusSocketPushesSamplesWithoutPulls(t *testing.T) {
	saved := statusPushInterval
	statusPushInterval = 40 * time.Millisecond
	t.Cleanup(func() { statusPushInterval = saved })
	srv, calls := statusSocketServerPush(t, func() (string, bool) { return "[]", true },
		func() string { return `{"type":"metrics","at":1,"servers":{}}` })
	ws := dialStatus(t, srv)
	for range 2 {
		message, err := receiveStatus(ws, 3*time.Second)
		if err != nil || !strings.Contains(message, `"type":"metrics"`) {
			t.Fatalf("pushed message %q: %v", message, err)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("%d inventory reads for a page that only followed pushes", calls.Load())
	}
}

// The push is the newest sample of every server; one that went stale is left
// out, so a page never shows an old sample as live.
func TestMetricsFrameFollowsFreshSamples(t *testing.T) {
	live := newLiveSamples()
	now := time.Now()
	live.store(7, liveSample{Data: json.RawMessage(`{"cpu_percent":12}`), At: now, SampledAt: now.Unix()})
	live.store(9, liveSample{Data: json.RawMessage(`{"cpu_percent":99}`), At: now.Add(-2 * liveSampleWindow), SampledAt: now.Unix()})
	frame := live.metricsFrame(now)
	var pushed struct {
		Type    string `json:"type"`
		Servers map[string]struct {
			Metrics struct {
				CPU float64 `json:"cpu_percent"`
			} `json:"metrics"`
		} `json:"servers"`
	}
	if err := json.Unmarshal([]byte(frame), &pushed); err != nil {
		t.Fatalf("frame %q: %v", frame, err)
	}
	if pushed.Type != "metrics" || len(pushed.Servers) != 1 || pushed.Servers["7"].Metrics.CPU != 12 {
		t.Fatalf("frame %q", frame)
	}
	if empty := (*liveSamples)(nil).metricsFrame(now); empty != "" {
		t.Fatalf("nil store produced %q", empty)
	}
}

// The page asks for its own pace, and an out-of-range request is clamped so a
// viewer cannot make the panel push faster than the servers sample.
func TestRequestedPushInterval(t *testing.T) {
	for _, c := range []struct {
		text string
		want time.Duration
		ok   bool
	}{
		{"interval:5000", 5 * time.Second, true},
		{"interval:60000", time.Minute, true},
		{"interval:1", time.Millisecond, true},
		{"interval:0", 0, false},
		{"interval:-5", 0, false},
		{"interval:", 0, false},
		{"interval:abc", 0, false},
		{"pull", 0, false},
		{"ping", 0, false},
	} {
		got, ok := requestedPushInterval(c.text)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("%q -> %v, %v; want %v, %v", c.text, got, ok, c.want, c.ok)
		}
	}
	if got := clampPushInterval(time.Millisecond); got != statusPushMin {
		t.Errorf("fast request clamped to %v, want %v", got, statusPushMin)
	}
	if got := clampPushInterval(time.Hour); got != statusPushMax {
		t.Errorf("slow request clamped to %v, want %v", got, statusPushMax)
	}
}

// A viewer that slows the push down stops receiving samples at the old pace.
func TestStatusSocketHonoursRequestedPace(t *testing.T) {
	saved := statusPushInterval
	statusPushInterval = 40 * time.Millisecond
	t.Cleanup(func() { statusPushInterval = saved })
	srv, _ := statusSocketServerPush(t, func() (string, bool) { return "[]", true },
		func() string { return `{"type":"metrics","at":1,"servers":{}}` })
	ws := dialStatus(t, srv)
	// The slowest allowed pace is still a minute, so five seconds is enough to
	// tell "paced" from "pushed every 40 ms".
	if err := wsconn.SendText(ws, "interval:5000"); err != nil {
		t.Fatal(err)
	}
	// The first sample may already be on its way; everything after it waits.
	if _, err := receiveStatus(ws, 3*time.Second); err != nil {
		t.Fatalf("no first push: %v", err)
	}
	start := time.Now()
	if message, err := receiveStatus(ws, 1200*time.Millisecond); err == nil {
		t.Fatalf("pushed %q again after %v, want the requested five seconds", message, time.Since(start))
	}
}
