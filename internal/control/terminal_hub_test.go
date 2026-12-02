package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/terminal"
	"github.com/nekopass/nekopass/internal/wsconn"
)

func testTerminalHub() *terminalHub {
	h := newTerminalHub()
	h.connectWithin = 3 * time.Second
	return h
}

func addTerminalSession(t *testing.T, h *terminalHub, serverID, adminID int64) (*terminalSession, string) {
	t.Helper()
	token := Secret()
	s := newTerminalSession(randomHex(16), token)
	s.serverID, s.nodeID, s.adminID = serverID, serverID, adminID
	s.ticket, s.relayURL = "v1.ticket", "ws://panel.example.test/api/v1/agent/terminal/"+s.id
	if err := h.add(s); err != nil {
		t.Fatal(err)
	}
	return s, token
}

func waitTerminalSessions(t *testing.T, h *terminalHub, want int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for h.count.Load() != want {
		if time.Now().After(deadline) {
			t.Fatalf("%d terminal sessions open, want %d", h.count.Load(), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTerminalHubLimits(t *testing.T) {
	h := testTerminalHub()
	h.connectWithin = time.Second
	for range terminalPerServer {
		addTerminalSession(t, h, 1, 1)
	}
	if err := h.add(newTerminalSession(randomHex(16), Secret())); err != nil {
		t.Fatalf("unrelated session refused: %v", err)
	}
	extra := newTerminalSession(randomHex(16), Secret())
	extra.serverID, extra.adminID = 1, 2
	if err := h.add(extra); !errors.Is(err, errTerminalServerBusy) {
		t.Fatalf("fifth session on a server: %v", err)
	}
	for server := int64(2); server < 2+terminalPerAdmin-terminalPerServer; server++ {
		addTerminalSession(t, h, server, 1)
	}
	extra.serverID, extra.adminID = 99, 1
	if err := h.add(extra); !errors.Is(err, errTerminalAdminBusy) {
		t.Fatalf("eleventh session of an administrator: %v", err)
	}
	// Sessions nobody attaches to expire and free their places.
	waitTerminalSessions(t, h, 0)
	addTerminalSession(t, h, 1, 1)
}

func TestTerminalHubOffersRequestsUntilTheAgentAttaches(t *testing.T) {
	h := testTerminalHub()
	if got := h.requests(5); got != nil {
		t.Fatalf("requests without sessions: %v", got)
	}
	var nilHub *terminalHub
	if nilHub.requests(5) != nil {
		t.Fatal("nil hub offered requests")
	}
	s, _ := addTerminalSession(t, h, 5, 1)
	got := h.requests(5)
	if len(got) != 1 || got[0].SessionId != s.id || got[0].Ticket != s.ticket || got[0].RelayUrl != s.relayURL {
		t.Fatalf("offered %v", got)
	}
	if len(h.requests(6)) != 0 {
		t.Fatal("request offered to another server")
	}
	if h.claimAgent(s.id, 6) != nil || !h.awaitsAgent(s.id, 5) {
		t.Fatal("another server's Agent claimed the session")
	}
	if h.claimAgent(s.id, 5) != s || h.claimAgent(s.id, 5) != nil || h.awaitsAgent(s.id, 5) {
		t.Fatal("Agent attachment is not one-time")
	}
	if len(h.requests(5)) != 0 {
		t.Fatal("attached session still offered")
	}
	stale, _ := addTerminalSession(t, h, 7, 1)
	h.mu.Lock()
	stale.created = time.Now().Add(-h.offerFor)
	h.mu.Unlock()
	if len(h.requests(7)) != 0 {
		t.Fatal("request offered after its ticket expired")
	}
}

func TestTerminalHubBrowserClaims(t *testing.T) {
	h := testTerminalHub()
	s, token := addTerminalSession(t, h, 5, 1)
	for name, claim := range map[string]func() *terminalSession{
		"wrong token":   func() *terminalSession { return h.claimBrowser(s.id, 1, Secret()) },
		"empty token":   func() *terminalSession { return h.claimBrowser(s.id, 1, "") },
		"other admin":   func() *terminalSession { return h.claimBrowser(s.id, 2, token) },
		"other session": func() *terminalSession { return h.claimBrowser(randomHex(16), 1, token) },
	} {
		if claim() != nil {
			t.Errorf("%s attached a browser", name)
		}
	}
	if h.claimBrowser(s.id, 1, token) != s || h.claimBrowser(s.id, 1, token) != nil {
		t.Fatal("browser attachment is not one-time")
	}
}

// terminalTestServer serves the hub's two endpoints without authentication:
// the Agent of server 7 and the browser of administrator 1, whose login is
// valid while adminValid is true.
func terminalTestServer(t *testing.T, h *terminalHub) (agent, browser func(sid, token string) *wsconn.Conn) {
	return terminalTestServerWithLogin(t, h, nil)
}

func terminalTestServerWithLogin(t *testing.T, h *terminalHub, adminValid *atomic.Bool) (agent, browser func(sid, token string) *wsconn.Conn) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /agent/{sid}", func(w http.ResponseWriter, r *http.Request) {
		wsconn.Accept(w, r, wsconn.AcceptOptions{MaxMessage: terminal.MaxPayload + 1}, func(ws *wsconn.Conn) {
			h.serveAgent(ws, r.PathValue("sid"), 7)
		})
	})
	mux.HandleFunc("GET /browser/{sid}", func(w http.ResponseWriter, r *http.Request) {
		wsconn.Accept(w, r, wsconn.AcceptOptions{SameOrigin: true}, func(ws *wsconn.Conn) {
			authorized := func(context.Context) bool { return adminValid == nil || adminValid.Load() }
			h.serveBrowser(ws, r.PathValue("sid"), 1, r.URL.Query().Get("token"), authorized)
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	dial := func(path string) *wsconn.Conn {
		ws, err := wsconn.Dial(context.Background(), strings.Replace(srv.URL, "http://", "ws://", 1)+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ws.Close() })
		return ws
	}
	return func(sid, _ string) *wsconn.Conn { return dial("/agent/" + sid) },
		func(sid, token string) *wsconn.Conn { return dial("/browser/" + sid + "?token=" + token) }
}

func receiveTerminal(t *testing.T, ws *wsconn.Conn) ([]byte, bool) {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	data, text, err := wsconn.Receive(ws)
	if err != nil {
		t.Fatalf("receive: %v", err)
	}
	return data, text
}

// browserEvent returns the next JSON event, skipping keepalives.
func browserEvent(t *testing.T, ws *wsconn.Conn) map[string]string {
	t.Helper()
	for {
		data, text := receiveTerminal(t, ws)
		if !text {
			t.Fatalf("expected an event, got output %q", data)
		}
		var v map[string]string
		if err := json.Unmarshal(data, &v); err != nil {
			t.Fatal(err)
		}
		if v["type"] != "ping" {
			return v
		}
	}
}

// agentFrame returns the next message for the Agent, skipping keepalives.
func agentFrame(t *testing.T, ws *wsconn.Conn) []byte {
	t.Helper()
	for {
		data, text := receiveTerminal(t, ws)
		if text || len(data) == 0 {
			t.Fatalf("unexpected Agent message %q", data)
		}
		if data[0] != terminal.FrameKeepalive {
			return data
		}
	}
}

func expectClosed(t *testing.T, ws *wsconn.Conn) {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		_, _, err := wsconn.Receive(ws)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "timeout") {
				t.Fatal("connection still open")
			}
			return
		}
	}
}

func TestTerminalBridge(t *testing.T) {
	h := testTerminalHub()
	h.keepalive = 200 * time.Millisecond
	s, token := addTerminalSession(t, h, 7, 1)
	dialAgent, dialBrowser := terminalTestServer(t, h)
	browser := dialBrowser(s.id, token)
	// Sent before the server arrives: delivered once it does.
	if err := wsconn.SendText(browser, `{"type":"resize","cols":132,"rows":43}`); err != nil {
		t.Fatal(err)
	}
	for _, ignored := range []string{`{"type":"resize","cols":0,"rows":10}`, `{"type":"ping"}`, `not json`} {
		if err := wsconn.SendText(browser, ignored); err != nil {
			t.Fatal(err)
		}
	}
	agent := dialAgent(s.id, "")
	if got := agentFrame(t, agent); !bytes.Equal(got, append([]byte{terminal.FrameResize}, terminal.ResizePayload(132, 43)...)) {
		t.Fatalf("resize frame %v", got)
	}
	if ev := browserEvent(t, browser); ev["type"] != "ready" {
		t.Fatalf("first event %v", ev)
	}
	if err := wsconn.SendBinary(agent, append([]byte{terminal.FrameOutput}, "root@edge:~# "...)); err != nil {
		t.Fatal(err)
	}
	for {
		data, text := receiveTerminal(t, browser)
		if !text {
			if string(data) != "root@edge:~# " {
				t.Fatalf("output %q", data)
			}
			break
		}
	}
	paste := bytes.Repeat([]byte("x"), 3*terminalInputChunk+5)
	if err := wsconn.SendBinary(browser, paste); err != nil {
		t.Fatal(err)
	}
	var received []byte
	for len(received) < len(paste) {
		frame := agentFrame(t, agent)
		if frame[0] != terminal.FrameInput || len(frame)-1 > terminalInputChunk {
			t.Fatalf("input frame type %d, %d bytes", frame[0], len(frame)-1)
		}
		received = append(received, frame[1:]...)
	}
	if !bytes.Equal(received, paste) {
		t.Fatal("pasted input changed in transit")
	}
	// Keepalives flow both ways while the session is idle.
	_ = browser.SetReadDeadline(time.Now().Add(5 * time.Second))
	if data, text, err := wsconn.Receive(browser); err != nil || !text || string(data) != `{"type":"ping"}` {
		t.Fatalf("browser keepalive %q %v", data, err)
	}
	_ = agent.SetReadDeadline(time.Now().Add(5 * time.Second))
	if data, _, err := wsconn.Receive(agent); err != nil || !bytes.Equal(data, []byte{terminal.FrameKeepalive}) {
		t.Fatalf("agent keepalive %q %v", data, err)
	}
	if err := wsconn.SendBinary(agent, append([]byte{terminal.FrameExit}, "会话已结束（退出码 0）"...)); err != nil {
		t.Fatal(err)
	}
	if ev := browserEvent(t, browser); ev["type"] != "exit" || ev["message"] != "会话已结束（退出码 0）" {
		t.Fatalf("exit event %v", ev)
	}
	expectClosed(t, browser)
	expectClosed(t, agent)
	waitTerminalSessions(t, h, 0)
	if s.input != int64(len(paste)) || s.output != int64(len("root@edge:~# ")) {
		t.Fatalf("counted %d input and %d output bytes", s.input, s.output)
	}
}

// A refusal the Agent sends before the browser arrives still reaches it.
func TestTerminalRefusalReachesALateBrowser(t *testing.T) {
	h := testTerminalHub()
	s, token := addTerminalSession(t, h, 7, 1)
	dialAgent, dialBrowser := terminalTestServer(t, h)
	agent := dialAgent(s.id, "")
	if err := wsconn.SendBinary(agent, append([]byte{terminal.FrameError}, "终端授权已使用，请重新连接"...)); err != nil {
		t.Fatal(err)
	}
	agent.Close()
	time.Sleep(100 * time.Millisecond)
	browser := dialBrowser(s.id, token)
	if ev := browserEvent(t, browser); ev["type"] != "error" || ev["message"] != "终端授权已使用，请重新连接" {
		t.Fatalf("event %v", ev)
	}
	expectClosed(t, browser)
	waitTerminalSessions(t, h, 0)
}

func TestTerminalBrowserLeavingEndsTheSession(t *testing.T) {
	h := testTerminalHub()
	s, token := addTerminalSession(t, h, 7, 1)
	dialAgent, dialBrowser := terminalTestServer(t, h)
	browser := dialBrowser(s.id, token)
	agent := dialAgent(s.id, "")
	if ev := browserEvent(t, browser); ev["type"] != "ready" {
		t.Fatalf("event %v", ev)
	}
	browser.Close()
	expectClosed(t, agent)
	waitTerminalSessions(t, h, 0)
}

func TestTerminalUnansweredSessionsExpire(t *testing.T) {
	h := testTerminalHub()
	h.connectWithin = 300 * time.Millisecond
	s, token := addTerminalSession(t, h, 7, 1)
	_, dialBrowser := terminalTestServer(t, h)
	browser := dialBrowser(s.id, token)
	if ev := browserEvent(t, browser); ev["type"] != "error" || !strings.Contains(ev["message"], "服务器未响应") {
		t.Fatalf("event %v", ev)
	}
	expectClosed(t, browser)
	waitTerminalSessions(t, h, 0)
	// The token cannot attach again.
	late := dialBrowser(s.id, token)
	if ev := browserEvent(t, late); ev["type"] != "error" || !strings.Contains(ev["message"], "不存在或已过期") {
		t.Fatalf("late browser %v", ev)
	}
}

func TestTerminalSilentAgentTimesOut(t *testing.T) {
	h := testTerminalHub()
	h.keepalive, h.agentIdle = 100*time.Millisecond, 400*time.Millisecond
	s, token := addTerminalSession(t, h, 7, 1)
	dialAgent, dialBrowser := terminalTestServer(t, h)
	browser := dialBrowser(s.id, token)
	dialAgent(s.id, "")
	if ev := browserEvent(t, browser); ev["type"] != "ready" {
		t.Fatalf("event %v", ev)
	}
	if ev := browserEvent(t, browser); ev["type"] != "error" || ev["message"] != "服务器连接超时" {
		t.Fatalf("event %v", ev)
	}
	waitTerminalSessions(t, h, 0)
}

// Logging out, being forced out, disabled or demoted ends an open terminal.
func TestTerminalEndsWhenTheAdminLoginIsRevoked(t *testing.T) {
	h := testTerminalHub()
	h.keepalive = 100 * time.Millisecond
	var valid atomic.Bool
	valid.Store(true)
	s, token := addTerminalSession(t, h, 7, 1)
	dialAgent, dialBrowser := terminalTestServerWithLogin(t, h, &valid)
	browser := dialBrowser(s.id, token)
	agent := dialAgent(s.id, "")
	if ev := browserEvent(t, browser); ev["type"] != "ready" {
		t.Fatalf("event %v", ev)
	}
	// Keepalive answers keep both sides alive while the login is checked.
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
				_ = wsconn.SendBinary(agent, []byte{terminal.FrameKeepalive})
				_ = wsconn.SendText(browser, `{"type":"ping"}`)
			}
		}
	}()
	time.Sleep(400 * time.Millisecond)
	if n := h.count.Load(); n != 1 {
		t.Fatalf("session ended while the login was valid (%d open)", n)
	}
	valid.Store(false)
	if ev := browserEvent(t, browser); ev["type"] != "error" || ev["message"] != "管理员登录已失效，终端已关闭" {
		t.Fatalf("event %v", ev)
	}
	waitTerminalSessions(t, h, 0)
}

func TestTerminalText(t *testing.T) {
	if got := terminalText([]byte("bad \xff byte")); got != "bad � byte" {
		t.Fatalf("invalid UTF-8 kept: %q", got)
	}
	if got := terminalText([]byte(strings.Repeat("终", 600))); len([]rune(got)) != 500 {
		t.Fatalf("long message kept %d runes", len([]rune(got)))
	}
}

// An Agent that cannot carry a session reports why in its next report: the
// administrator sees the reason at once, whether the browser is already
// there or arrives later, and the session is no longer offered. Reports from
// another server change nothing.
func TestTerminalFailureReportedByTheAgentEndsTheSession(t *testing.T) {
	h := testTerminalHub()
	h.connectWithin = 10 * time.Second
	_, dialBrowser := terminalTestServer(t, h)

	waiting, token := addTerminalSession(t, h, 7, 1)
	browser := dialBrowser(waiting.id, token)
	time.Sleep(100 * time.Millisecond)
	h.agentFailed(8, []*pb.TerminalFailure{{SessionId: waiting.id, Message: "其他服务器"}})
	if len(h.requests(7)) != 1 {
		t.Fatal("another server's report changed the session")
	}
	h.agentFailed(7, []*pb.TerminalFailure{{SessionId: waiting.id, Message: "未启用终端：请在服务器上重新运行升级命令\x1b[2J"}})
	if ev := browserEvent(t, browser); ev["type"] != "error" || ev["message"] != "未启用终端：请在服务器上重新运行升级命令[2J" {
		t.Fatalf("event %v", ev)
	}
	expectClosed(t, browser)
	waitTerminalSessions(t, h, 0)

	late, lateToken := addTerminalSession(t, h, 7, 1)
	h.agentFailed(7, []*pb.TerminalFailure{{SessionId: late.id, Message: ""}})
	if len(h.requests(7)) != 0 {
		t.Fatal("failed session still offered")
	}
	browser = dialBrowser(late.id, lateToken)
	if ev := browserEvent(t, browser); ev["type"] != "error" || ev["message"] != "服务器无法打开终端" {
		t.Fatalf("late browser %v", ev)
	}
	waitTerminalSessions(t, h, 0)
}
