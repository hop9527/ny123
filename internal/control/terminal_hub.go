package control

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/terminal"
	"github.com/nekopass/nekopass/internal/wsconn"
)

// A web terminal session joins two WebSocket connections the panel accepts:
// the administrator's browser and the Agent of the server, which carries the
// session to the root terminal helper on that machine. The panel creates
// the session, offers it to the server in its control messages with a
// ticket the helper verifies, and bridges the two connections once both
// have arrived.
//
// Agent messages are [type][payload] with the helper's frame types (input,
// resize and keepalive to the Agent; output, exit, error and keepalive from
// it). The browser sends input as binary messages and JSON text messages
// {"type":"resize","cols":N,"rows":N} or {"type":"ping"}; it receives
// output as binary messages and {"type":"ready"|"ping"} or
// {"type":"exit"|"error","message":"..."} text messages.
const (
	terminalPerServer    = 4
	terminalPerAdmin     = 10
	terminalWriteTimeout = 30 * time.Second
	// Large pastes reach the helper in frames below its payload limit.
	terminalInputChunk = 32 << 10
)

var (
	errTerminalServerBusy = errors.New("此服务器已打开 4 个终端，请先关闭其他终端")
	errTerminalAdminBusy  = errors.New("您已打开 10 个终端，请先关闭其他终端")
)

type terminalHub struct {
	mu       sync.Mutex
	sessions map[string]*terminalSession
	count    atomic.Int32

	// offerFor is how long a request is offered to the server, and the
	// lifetime of its ticket.
	offerFor time.Duration
	// connectWithin is how long a session waits for both connections.
	connectWithin time.Duration
	// keepalive spaces messages on idle connections: Cloudflare closes
	// WebSockets idle for 100 s.
	keepalive time.Duration
	// A side silent for this long is gone. Both send keepalives every 25 s;
	// background browser tabs may fire timers only once a minute.
	agentIdle, browserIdle time.Duration
	maxDuration            time.Duration
}

func newTerminalHub() *terminalHub {
	return &terminalHub{
		sessions:      map[string]*terminalSession{},
		offerFor:      60 * time.Second,
		connectWithin: 75 * time.Second,
		keepalive:     25 * time.Second,
		agentIdle:     90 * time.Second,
		browserIdle:   3 * time.Minute,
		// The helper ends its shell at 12 h; this only cleans up after it.
		maxDuration: 12*time.Hour + time.Minute,
	}
}

type terminalSession struct {
	id        string
	tokenHash [32]byte
	ticket    string
	relayURL  string
	serverID  int64
	nodeID    int64
	adminID   int64
	clientIP  string
	created   time.Time

	// Guarded by the hub's mutex: each side attaches once.
	agentClaimed, browserClaimed bool

	agentCh, browserCh chan *terminalPeer
	done               chan struct{}
	// failed carries the reason the server's Agent gave for not carrying
	// the session.
	failed chan string

	// authorized re-checks, while the session runs, that the browser's admin
	// login still exists and is an enabled administrator. Set before the
	// browser is handed to the session.
	authorized func(context.Context) bool

	// Used only by the session's own goroutine.
	opened        time.Time
	input, output int64
}

func newTerminalSession(id, token string) *terminalSession {
	return &terminalSession{id: id, tokenHash: sha256.Sum256([]byte(token)), created: time.Now(),
		agentCh: make(chan *terminalPeer, 1), browserCh: make(chan *terminalPeer, 1), done: make(chan struct{}), failed: make(chan string, 1)}
}

// add registers a session within the per-server and per-administrator
// limits and starts it.
func (h *terminalHub) add(s *terminalSession) error {
	h.mu.Lock()
	perServer, perAdmin := 0, 0
	for _, other := range h.sessions {
		if other.serverID == s.serverID {
			perServer++
		}
		if other.adminID == s.adminID {
			perAdmin++
		}
	}
	switch {
	case perServer >= terminalPerServer:
		h.mu.Unlock()
		return errTerminalServerBusy
	case perAdmin >= terminalPerAdmin:
		h.mu.Unlock()
		return errTerminalAdminBusy
	}
	h.sessions[s.id] = s
	h.count.Add(1)
	h.mu.Unlock()
	go h.run(s)
	return nil
}

// requests lists the sessions to offer to serverID in its next control
// message: those its Agent has not attached to, while their ticket is fresh.
// Every connected server calls it for every report, so it costs one atomic
// load while no session exists.
func (h *terminalHub) requests(serverID int64) []*pb.TerminalRequest {
	if h == nil || h.count.Load() == 0 {
		return nil
	}
	now := time.Now()
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []*pb.TerminalRequest
	for _, s := range h.sessions {
		if s.serverID == serverID && !s.agentClaimed && now.Sub(s.created) < h.offerFor {
			out = append(out, &pb.TerminalRequest{SessionId: s.id, Ticket: s.ticket, RelayUrl: s.relayURL})
		}
	}
	// A stable order keeps repeated messages identical.
	sort.Slice(out, func(i, j int) bool { return out[i].SessionId < out[j].SessionId })
	return out
}

// agentFailed ends the sessions serverID's Agent reports it cannot carry,
// with its reason, instead of letting the administrator wait for it.
func (h *terminalHub) agentFailed(serverID int64, failures []*pb.TerminalFailure) {
	if h == nil || len(failures) == 0 || h.count.Load() == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, f := range failures[:min(len(failures), 16)] {
		s := h.sessions[f.GetSessionId()]
		if s == nil || s.serverID != serverID || s.agentClaimed {
			continue
		}
		// Not offered again.
		s.agentClaimed = true
		select {
		case s.failed <- terminalFailureText(f.GetMessage()):
		default:
		}
	}
}

// terminalFailureText is an Agent's reason as shown to the administrator:
// one line of printable text.
func terminalFailureText(message string) string {
	message = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || r == utf8.RuneError {
			return -1
		}
		return r
	}, strings.ToValidUTF8(message, ""))
	if runes := []rune(message); len(runes) > 300 {
		message = string(runes[:300]) + "…"
	}
	if strings.TrimSpace(message) == "" {
		return "服务器无法打开终端"
	}
	return message
}

// awaitsAgent reports whether serverID's Agent may attach to session sid.
func (h *terminalHub) awaitsAgent(sid string, serverID int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[sid]
	return s != nil && s.serverID == serverID && !s.agentClaimed
}

func (h *terminalHub) claimAgent(sid string, serverID int64) *terminalSession {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[sid]
	if s == nil || s.serverID != serverID || s.agentClaimed {
		return nil
	}
	s.agentClaimed = true
	return s
}

// claimBrowser attaches the browser of the administrator who created the
// session, once, with the session's token.
func (h *terminalHub) claimBrowser(sid string, adminID int64, token string) *terminalSession {
	sum := sha256.Sum256([]byte(token))
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[sid]
	if s == nil {
		return nil
	}
	if subtle.ConstantTimeCompare(sum[:], s.tokenHash[:]) != 1 || s.adminID != adminID || s.browserClaimed {
		return nil
	}
	s.browserClaimed = true
	return s
}

// serveAgent attaches serverID's Agent connection to session sid until the
// session ends.
func (h *terminalHub) serveAgent(ws *wsconn.Conn, sid string, serverID int64) {
	if s := h.claimAgent(sid, serverID); s != nil {
		s.attach(s.agentCh, ws)
	}
}

// serveBrowser attaches an administrator's browser connection to session
// sid until the session ends, or tells it the session is unknown.
// serveBrowser attaches an administrator's browser. authorized reports
// whether that admin login is still valid; the session ends when it is not.
func (h *terminalHub) serveBrowser(ws *wsconn.Conn, sid string, adminID int64, token string, authorized func(context.Context) bool) {
	s := h.claimBrowser(sid, adminID, token)
	if s == nil {
		p := &terminalPeer{ws: ws}
		_ = p.sendJSON("error", "终端会话不存在或已过期，请重新连接")
		return
	}
	s.authorized = authorized
	s.attach(s.browserCh, ws)
}

// terminalPeer is one attached connection.
type terminalPeer struct {
	ws   *wsconn.Conn
	in   chan terminalMessage
	gone chan struct{} // closed when the connection ends
	last atomic.Int64  // UnixNano of the last received message
}

type terminalMessage struct {
	data []byte
	text bool
}

// attach hands ws to the session and returns when the session has ended;
// the session closes ws.
func (s *terminalSession) attach(side chan *terminalPeer, ws *wsconn.Conn) {
	p := &terminalPeer{ws: ws, in: make(chan terminalMessage, 64), gone: make(chan struct{})}
	p.last.Store(time.Now().UnixNano())
	go p.read(s.done)
	select {
	case side <- p:
	case <-s.done:
		return
	}
	<-s.done
}

func (p *terminalPeer) read(done <-chan struct{}) {
	defer close(p.gone)
	for {
		data, text, err := wsconn.Receive(p.ws)
		if err != nil {
			return
		}
		p.last.Store(time.Now().UnixNano())
		select {
		case p.in <- terminalMessage{data: data, text: text}:
		case <-done:
			return
		}
	}
}

func (p *terminalPeer) send(data []byte, text bool) error {
	_ = p.ws.SetWriteDeadline(time.Now().Add(terminalWriteTimeout))
	if text {
		return wsconn.SendText(p.ws, string(data))
	}
	return wsconn.SendBinary(p.ws, data)
}

func (p *terminalPeer) sendJSON(kind, message string) error {
	v := map[string]string{"type": kind}
	if message != "" {
		v["message"] = message
	}
	data, _ := json.Marshal(v)
	return p.send(data, true)
}

func (p *terminalPeer) idle(now time.Time, limit time.Duration) bool {
	return now.Sub(time.Unix(0, p.last.Load())) > limit
}

// close sends a close frame, without waiting long on a peer that stopped
// reading.
func (p *terminalPeer) close() { _ = wsconn.CloseNow(p.ws) }

func gone(p *terminalPeer) <-chan struct{} {
	if p == nil {
		return nil
	}
	return p.gone
}

// run waits for both connections, then bridges them until either ends.
func (h *terminalHub) run(s *terminalSession) {
	var agent, browser *terminalPeer
	reason := "not connected in time"
	defer func() { h.finish(s, agent, browser, reason) }()
	connect := time.NewTimer(h.connectWithin)
	defer connect.Stop()
	tick := time.NewTicker(h.keepalive)
	defer tick.Stop()
	agentLeft, browserLeft := gone(nil), gone(nil)
	failure := ""
	for agent == nil || browser == nil {
		select {
		case agent = <-s.agentCh:
			agentLeft = agent.gone
		case browser = <-s.browserCh:
			browserLeft = browser.gone
		case failure = <-s.failed:
		case <-agentLeft:
			// The Agent may have left with the reason (a refused ticket);
			// the bridge delivers it once the browser arrives.
			agentLeft = nil
		case <-browserLeft:
			reason = "browser left before the server connected"
			return
		case <-connect.C:
			if browser != nil {
				_ = browser.sendJSON("error", "服务器未响应：请确认服务器在线、网络可以访问面板地址，然后重新连接")
			}
			return
		case <-tick.C:
			s.keepalive(agent, browser)
		}
		if failure != "" && browser != nil {
			_ = browser.sendJSON("error", failure)
			reason = "the server could not carry the session"
			return
		}
	}
	connect.Stop()
	select {
	case <-agent.gone:
		reason = s.agentLeft(agent, browser)
		return
	default:
	}
	s.opened = time.Now()
	slog.Info("terminal session opened", "session_id", s.id, "admin_id", s.adminID, "node_id", s.nodeID, "server_id", s.serverID, "client_ip", s.clientIP)
	if browser.sendJSON("ready", "") != nil {
		reason = "browser unreachable"
		return
	}
	limit := time.NewTimer(h.maxDuration)
	defer limit.Stop()
	// Logging out, being forced out, disabled or demoted ends the session.
	// The check runs beside the relay so a slow database never stalls it.
	authResult := make(chan bool, 1)
	checking := false
	for {
		select {
		case ok := <-authResult:
			checking = false
			if !ok {
				_ = browser.sendJSON("error", "管理员登录已失效，终端已关闭")
				reason = "admin login no longer valid"
				return
			}
		case m := <-agent.in:
			if end, why := s.fromAgent(m, browser); end {
				reason = why
				return
			}
		case m := <-browser.in:
			if s.fromBrowser(m, agent) != nil {
				_ = browser.sendJSON("error", "服务器连接已断开")
				reason = "server unreachable"
				return
			}
		case <-agent.gone:
			reason = s.agentLeft(agent, browser)
			return
		case <-browser.gone:
			reason = "browser closed the session"
			return
		case now := <-tick.C:
			if agent.idle(now, h.agentIdle) {
				_ = browser.sendJSON("error", "服务器连接超时")
				reason = "server timed out"
				return
			}
			if browser.idle(now, h.browserIdle) {
				reason = "browser timed out"
				return
			}
			s.keepalive(agent, browser)
			if s.authorized != nil && !checking {
				checking = true
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					authResult <- s.authorized(ctx)
				}()
			}
		case <-limit.C:
			_ = browser.sendJSON("error", "终端会话已达 12 小时上限")
			reason = "time limit"
			return
		}
	}
}

func (s *terminalSession) keepalive(agent, browser *terminalPeer) {
	if agent != nil {
		_ = agent.send([]byte{terminal.FrameKeepalive}, false)
	}
	if browser != nil {
		_ = browser.sendJSON("ping", "")
	}
}

// agentLeft delivers what the Agent sent before its connection ended, and
// tells the browser itself if the Agent did not say why.
func (s *terminalSession) agentLeft(agent, browser *terminalPeer) string {
	for {
		select {
		case m := <-agent.in:
			if end, why := s.fromAgent(m, browser); end {
				return why
			}
		default:
			_ = browser.sendJSON("error", "服务器连接已断开")
			return "server closed the session"
		}
	}
}

// fromAgent forwards an Agent message to the browser and reports whether
// it ended the session.
func (s *terminalSession) fromAgent(m terminalMessage, browser *terminalPeer) (bool, string) {
	if m.text || len(m.data) == 0 {
		return false, ""
	}
	switch m.data[0] {
	case terminal.FrameOutput:
		s.output += int64(len(m.data) - 1)
		if browser.send(m.data[1:], false) != nil {
			return true, "browser unreachable"
		}
	case terminal.FrameExit:
		_ = browser.sendJSON("exit", terminalText(m.data[1:]))
		return true, "shell exited"
	case terminal.FrameError:
		_ = browser.sendJSON("error", terminalText(m.data[1:]))
		return true, "refused by the server"
	}
	return false, ""
}

// fromBrowser forwards input and size changes to the Agent.
func (s *terminalSession) fromBrowser(m terminalMessage, agent *terminalPeer) error {
	if !m.text {
		s.input += int64(len(m.data))
		for p := m.data; len(p) > 0; {
			n := min(len(p), terminalInputChunk)
			if err := agent.send(append([]byte{terminal.FrameInput}, p[:n]...), false); err != nil {
				return err
			}
			p = p[n:]
		}
		return nil
	}
	var v struct {
		Type string `json:"type"`
		Cols int    `json:"cols"`
		Rows int    `json:"rows"`
	}
	if json.Unmarshal(m.data, &v) != nil || v.Type != "resize" || v.Cols < 1 || v.Cols > 1000 || v.Rows < 1 || v.Rows > 1000 {
		return nil
	}
	frame := []byte{terminal.FrameResize, 0, 0, 0, 0}
	binary.BigEndian.PutUint16(frame[1:3], uint16(v.Cols))
	binary.BigEndian.PutUint16(frame[3:5], uint16(v.Rows))
	return agent.send(frame, false)
}

// terminalText is a message from the server, made safe to show.
func terminalText(b []byte) string {
	text := strings.ToValidUTF8(string(b), "�")
	if utf8.RuneCountInString(text) > 500 {
		text = string([]rune(text)[:500])
	}
	return text
}

func (h *terminalHub) finish(s *terminalSession, agent, browser *terminalPeer, reason string) {
	h.mu.Lock()
	delete(h.sessions, s.id)
	h.count.Add(-1)
	h.mu.Unlock()
	for _, p := range []*terminalPeer{agent, browser} {
		if p != nil {
			p.close()
		}
	}
	close(s.done)
	if s.opened.IsZero() {
		slog.Info("terminal session not opened", "session_id", s.id, "admin_id", s.adminID, "node_id", s.nodeID, "server_id", s.serverID, "client_ip", s.clientIP, "reason", reason)
		return
	}
	slog.Info("terminal session closed", "session_id", s.id, "admin_id", s.adminID, "node_id", s.nodeID, "server_id", s.serverID, "client_ip", s.clientIP,
		"reason", reason, "duration", time.Since(s.opened).Round(time.Second), "input_bytes", s.input, "output_bytes", s.output)
}
