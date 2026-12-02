package agent

import (
	"bufio"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/release"
	"github.com/nekopass/nekopass/internal/terminal"
	"github.com/nekopass/nekopass/internal/wsconn"
)

// Web terminal sessions reach this Agent as ControlMessage.terminal_requests.
// For each, the Agent connects the root terminal helper's socket to the
// panel's relay URL and copies frames. It cannot open a shell by itself: the
// helper starts one only for a ticket the panel signed for this machine. The
// Agent first checks the same ticket with the pinned panel key: it connects
// the helper only to the relay the ticket names, so an altered control
// message cannot send the shell anywhere else.
const (
	maxTerminalRelays = 4
	// Requests the Agent could not carry, reported with the next report.
	maxTerminalFailures = 16
	// A request is repeated until the Agent attaches, so handled sessions
	// are remembered well past the panel's 60 s offer.
	terminalSeenRetention = 5 * time.Minute
	maxTerminalSeen       = 1024
	terminalKeepalive     = 25 * time.Second
	// The panel sends a keepalive every 25 s.
	terminalIdleTimeout  = 90 * time.Second
	terminalWriteTimeout = 30 * time.Second
	terminalHelperDial   = 5 * time.Second
)

var terminalSessionID = regexp.MustCompile(`^[0-9a-f]{32}$`)

type terminalRelays struct {
	mu       sync.Mutex
	active   int
	seen     map[string]time.Time
	failures []*pb.TerminalFailure
	// dial connects to the helper; tests replace it.
	dial func(ctx context.Context) (net.Conn, error)
}

// failLocked records why session id cannot be carried. t.mu is held.
func (t *terminalRelays) failLocked(id, message string) {
	if len(t.failures) < maxTerminalFailures {
		t.failures = append(t.failures, &pb.TerminalFailure{SessionId: id, Message: message})
	}
}

func (t *terminalRelays) fail(id, message string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.failLocked(id, message)
}

// takeFailures returns the failures to report and forgets them.
func (t *terminalRelays) takeFailures() []*pb.TerminalFailure {
	t.mu.Lock()
	defer t.mu.Unlock()
	failures := t.failures
	t.failures = nil
	return failures
}

// startTerminals starts a relay for each request not handled before. token
// is the credential of the current control session, which the relay URL
// requires.
func (e *Engine) startTerminals(ctx context.Context, requests []*pb.TerminalRequest, token string) {
	if len(requests) == 0 {
		return
	}
	t := &e.terminals
	now := time.Now()
	key, keyErr := terminal.LoadPublicKey(e.identity.terminalKey)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.seen == nil {
		t.seen = map[string]time.Time{}
	}
	for id, at := range t.seen {
		if now.Sub(at) > terminalSeenRetention {
			delete(t.seen, id)
		}
	}
	for _, r := range requests {
		id := r.GetSessionId()
		if !terminalSessionID.MatchString(id) {
			continue
		}
		if _, handled := t.seen[id]; handled || len(t.seen) >= maxTerminalSeen {
			continue
		}
		t.seen[id] = now
		relayURL, err := terminalRelayURL(r.GetRelayUrl(), id)
		if err == nil {
			err = keyErr
		}
		if err == nil {
			err = terminal.CheckRequest(key, r.GetTicket(), id, relayURL, now, e.identity.machineID)
		}
		if err != nil {
			// Nothing is dialled for a request the panel did not sign.
			slog.Warn("terminal request refused before connecting its relay", "session_id", id, "error", err)
			t.failLocked(id, terminal.Refusal(err))
			continue
		}
		if t.active >= maxTerminalRelays {
			slog.Warn("terminal session refused: too many sessions open", "session_id", id)
			go refuseTerminal(ctx, relayURL, token, "此服务器已打开 4 个终端，请先关闭其他终端")
			continue
		}
		t.active++
		ticket := r.GetTicket()
		go func() {
			defer func() {
				t.mu.Lock()
				t.active--
				t.mu.Unlock()
			}()
			e.relayTerminal(ctx, id, relayURL, ticket, token)
		}()
	}
}

// terminalRelayURL accepts only the panel's relay endpoint for this session.
func terminalRelayURL(raw, sessionID string) (string, error) {
	u, err := url.Parse(raw)
	if !terminalSessionID.MatchString(sessionID) || err != nil || u.Scheme != "ws" && u.Scheme != "wss" || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || strings.ContainsAny(raw, "\r\n\x00\\ ") ||
		!strings.HasSuffix(u.Path, "/api/v1/agent/terminal/"+sessionID) {
		return "", errors.New("relay URL must be ws(s)://panel/api/v1/agent/terminal/<session>")
	}
	return raw, nil
}

func dialTerminalRelay(ctx context.Context, relayURL, token string) (*wsconn.Conn, error) {
	ws, err := wsconn.Dial(ctx, relayURL, http.Header{
		"Authorization": {"Bearer " + token},
		"User-Agent":    {"nekopass-agent/" + release.Version},
	})
	if err != nil {
		return nil, err
	}
	ws.MaxPayloadBytes = terminal.MaxPayload + 1
	return ws, nil
}

// refuseTerminal tells the administrator why a session cannot start.
func refuseTerminal(ctx context.Context, relayURL, token, reason string) {
	ws, err := dialTerminalRelay(ctx, relayURL, token)
	if err != nil {
		return
	}
	defer wsconn.CloseNow(ws)
	_ = ws.SetWriteDeadline(time.Now().Add(terminalWriteTimeout))
	_ = wsconn.SendBinary(ws, append([]byte{terminal.FrameError}, reason...))
}

func (t *terminalRelays) dialHelper(ctx context.Context, socket string) (net.Conn, error) {
	if t.dial != nil {
		return t.dial(ctx)
	}
	if socket == "" {
		return nil, fs.ErrNotExist
	}
	ctx, cancel := context.WithTimeout(ctx, terminalHelperDial)
	defer cancel()
	var d net.Dialer
	return d.DialContext(ctx, "unix", socket)
}

// relayTerminal carries one session until either side ends it.
func (e *Engine) relayTerminal(ctx context.Context, id, relayURL, ticket, token string) {
	ws, err := dialTerminalRelay(ctx, relayURL, token)
	if err != nil {
		slog.Warn("terminal relay unreachable", "session_id", id, "error", err)
		e.terminals.fail(id, "服务器无法连接面板的终端地址："+err.Error()+"（请检查服务器的网络、DNS 或代理设置）")
		return
	}
	defer wsconn.CloseNow(ws)
	helper, err := e.terminals.dialHelper(ctx, e.identity.terminalSocket)
	if err != nil {
		reason := "无法连接终端服务：" + err.Error()
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
			reason = "未启用终端：请在服务器上重新运行升级命令"
		}
		slog.Warn("terminal helper unavailable", "session_id", id, "error", err)
		_ = ws.SetWriteDeadline(time.Now().Add(terminalWriteTimeout))
		_ = wsconn.SendBinary(ws, append([]byte{terminal.FrameError}, reason...))
		return
	}
	defer helper.Close()
	_ = helper.SetWriteDeadline(time.Now().Add(terminalHelperDial))
	if err = terminal.WriteFrame(helper, terminal.FrameTicket, []byte(ticket)); err != nil {
		slog.Warn("terminal helper not answering", "session_id", id, "error", err)
		return
	}
	_ = helper.SetWriteDeadline(time.Time{})
	began := time.Now()
	slog.Info("terminal session started", "session_id", id)
	input, output := copyTerminal(ctx, ws, helper)
	slog.Info("terminal session ended", "session_id", id, "duration", time.Since(began).Round(time.Second), "input_bytes", input, "output_bytes", output)
}

// copyTerminal moves frames until either connection ends: panel messages are
// [type][payload] with input, resize or keepalive for the helper; helper
// output, exit and error frames go to the panel the same way.
func copyTerminal(ctx context.Context, ws *wsconn.Conn, helper net.Conn) (input, output int64) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Ending the context closes both connections, which unblocks every read
	// and write below.
	context.AfterFunc(ctx, func() {
		helper.Close()
		wsconn.CloseNow(ws)
	})
	var in, out atomic.Int64
	var sendMu sync.Mutex
	send := func(message []byte) error {
		sendMu.Lock()
		defer sendMu.Unlock()
		_ = ws.SetWriteDeadline(time.Now().Add(terminalWriteTimeout))
		return wsconn.SendBinary(ws, message)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer cancel()
		for {
			_ = ws.SetReadDeadline(time.Now().Add(terminalIdleTimeout))
			data, text, err := wsconn.Receive(ws)
			if err != nil {
				return
			}
			if text || len(data) == 0 {
				continue
			}
			switch typ, payload := data[0], data[1:]; typ {
			case terminal.FrameInput:
				if terminal.WriteFrame(helper, typ, payload) != nil {
					return
				}
				in.Add(int64(len(payload)))
			case terminal.FrameResize, terminal.FrameKeepalive:
				if terminal.WriteFrame(helper, typ, payload) != nil {
					return
				}
			}
		}
	}()
	go func() {
		defer wg.Done()
		defer cancel()
		frames := bufio.NewReaderSize(helper, terminal.MaxPayload+5)
		for {
			typ, payload, err := terminal.ReadFrame(frames)
			if err != nil {
				return
			}
			switch typ {
			case terminal.FrameOutput, terminal.FrameExit, terminal.FrameError:
				if send(append([]byte{typ}, payload...)) != nil {
					return
				}
				if typ != terminal.FrameOutput {
					return
				}
				out.Add(int64(len(payload)))
			}
		}
	}()
	keepalive := time.NewTicker(terminalKeepalive)
	defer keepalive.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-keepalive.C:
			if send([]byte{terminal.FrameKeepalive}) != nil {
				cancel()
			}
		}
	}
	wg.Wait()
	return in.Load(), out.Load()
}
