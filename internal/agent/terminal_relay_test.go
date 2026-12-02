package agent

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/terminal"
	"github.com/nekopass/nekopass/internal/wsconn"
	"google.golang.org/protobuf/proto"
)

// terminalPanel is a panel that asks for terminal sessions in every control
// message and accepts the Agent's relay connections.
type terminalPanel struct {
	srv      *httptest.Server
	mu       sync.Mutex
	requests []*pb.TerminalRequest
	relays   chan terminalRelayConn
	attempts atomic.Int32
}

type terminalRelayConn struct {
	sid  string
	ws   *wsconn.Conn
	done chan struct{}
}

func newTerminalPanel(t *testing.T) *terminalPanel {
	t.Helper()
	p := &terminalPanel{relays: make(chan terminalRelayConn, 16)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/agent/connect", func(w http.ResponseWriter, r *http.Request) {
		wsconn.Accept(w, r, wsconn.AcceptOptions{MaxMessage: maxControlSize}, func(ws *wsconn.Conn) {
			for {
				if _, _, err := wsconn.Receive(ws); err != nil {
					return
				}
				p.mu.Lock()
				requests := p.requests
				p.mu.Unlock()
				out, _ := proto.Marshal(&pb.ControlMessage{Revision: 1, Node: &pb.NodeConfig{NodeId: 1, Enabled: true}, TerminalRequests: requests})
				if wsconn.SendBinary(ws, out) != nil {
					return
				}
			}
		})
	})
	mux.HandleFunc("GET /api/v1/agent/terminal/{sid}", func(w http.ResponseWriter, r *http.Request) {
		p.attempts.Add(1)
		if r.Header.Get("Authorization") != "Bearer fixture-node-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		wsconn.Accept(w, r, wsconn.AcceptOptions{}, func(ws *wsconn.Conn) {
			done := make(chan struct{})
			p.relays <- terminalRelayConn{sid: r.PathValue("sid"), ws: ws, done: done}
			<-done
		})
	})
	p.srv = httptest.NewServer(mux)
	t.Cleanup(p.srv.Close)
	return p
}

func (p *terminalPanel) endpoint() string { return strings.Replace(p.srv.URL, "http://", "ws://", 1) }

func (p *terminalPanel) request(n int) []string {
	ids := make([]string, n)
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range ids {
		ids[i] = fmt.Sprintf("%032x", time.Now().UnixNano()+int64(i))
		p.requests = append(p.requests, &pb.TerminalRequest{SessionId: ids[i], Ticket: "v1.ticket-" + ids[i], RelayUrl: p.endpoint() + "/api/v1/agent/terminal/" + ids[i]})
	}
	return ids
}

func (p *terminalPanel) awaitRelay(t *testing.T) terminalRelayConn {
	t.Helper()
	select {
	case relay := <-p.relays:
		t.Cleanup(func() { close(relay.done) })
		return relay
	case <-time.After(10 * time.Second):
		t.Fatal("the Agent did not open the relay")
	}
	return terminalRelayConn{}
}

func receiveMessage(t *testing.T, ws *wsconn.Conn) []byte {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	data, text, err := wsconn.Receive(ws)
	if err != nil || text {
		t.Fatalf("relay message %q text=%v err=%v", data, text, err)
	}
	return data
}

// pipeHelpers replaces the helper socket with in-memory connections.
func pipeHelpers(e *Engine) chan net.Conn {
	helpers := make(chan net.Conn, 16)
	e.terminals.dial = func(context.Context) (net.Conn, error) {
		agentSide, helperSide := net.Pipe()
		helpers <- helperSide
		return agentSide, nil
	}
	return helpers
}

func helperFrame(t *testing.T, conn net.Conn, want byte) []byte {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	typ, payload, err := terminal.ReadFrame(conn)
	if err != nil || typ != want {
		t.Fatalf("helper expected frame %d, got %d %q %v", want, typ, payload, err)
	}
	return payload
}

func TestTerminalRequestIsRelayedOnce(t *testing.T) {
	_, e := resilienceEngine(t)
	helpers := pipeHelpers(e)
	panel := newTerminalPanel(t)
	sid := panel.request(1)[0]
	runAgent(t, e, panel.endpoint())
	relay := panel.awaitRelay(t)
	var helper net.Conn
	select {
	case helper = <-helpers:
	case <-time.After(5 * time.Second):
		t.Fatal("helper not dialled")
	}
	if relay.sid != sid || string(helperFrame(t, helper, terminal.FrameTicket)) != "v1.ticket-"+sid {
		t.Fatal("ticket not handed to the helper")
	}
	// Panel to helper: input, resize and keepalive pass; anything else is dropped.
	for _, m := range [][]byte{{terminal.FrameOutput, 'x'}, {}, append([]byte{terminal.FrameInput}, "ls\r"...), append([]byte{terminal.FrameResize}, terminal.ResizePayload(90, 30)...), {terminal.FrameKeepalive}} {
		if err := wsconn.SendBinary(relay.ws, m); err != nil {
			t.Fatal(err)
		}
	}
	if err := wsconn.SendText(relay.ws, `{"type":"resize"}`); err != nil {
		t.Fatal(err)
	}
	if got := helperFrame(t, helper, terminal.FrameInput); string(got) != "ls\r" {
		t.Fatalf("input %q", got)
	}
	if got := helperFrame(t, helper, terminal.FrameResize); !bytes.Equal(got, terminal.ResizePayload(90, 30)) {
		t.Fatalf("resize %v", got)
	}
	helperFrame(t, helper, terminal.FrameKeepalive)
	// Helper to panel: output, then the exit that ends the session.
	for _, f := range []struct {
		typ     byte
		payload string
	}{{terminal.FrameOutput, "total 0\r\n"}, {terminal.FrameKeepalive, ""}, {terminal.FrameExit, "会话已结束"}} {
		if err := terminal.WriteFrame(helper, f.typ, []byte(f.payload)); err != nil {
			t.Fatal(err)
		}
	}
	if got := receiveMessage(t, relay.ws); string(got) != "\x04total 0\r\n" {
		t.Fatalf("output %q", got)
	}
	if got := receiveMessage(t, relay.ws); string(got) != "\x05会话已结束" {
		t.Fatalf("exit %q", got)
	}
	_ = relay.ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, _, err := wsconn.Receive(relay.ws); err == nil {
		t.Fatal("relay stayed open after the shell ended")
	}
	// The panel keeps listing the request in later messages; it is not
	// started again.
	time.Sleep(2500 * time.Millisecond)
	if n := panel.attempts.Load(); n != 1 {
		t.Fatalf("relay opened %d times", n)
	}
	if len(helpers) != 0 {
		t.Fatal("helper dialled twice")
	}
}

func TestTerminalWithoutHelperIsReported(t *testing.T) {
	_, e := resilienceEngine(t)
	e.SetIdentity("", filepath.Join(t.TempDir(), "nekopass-agent-terminal.sock"))
	panel := newTerminalPanel(t)
	panel.request(1)
	runAgent(t, e, panel.endpoint())
	relay := panel.awaitRelay(t)
	got := receiveMessage(t, relay.ws)
	if got[0] != terminal.FrameError {
		t.Fatalf("expected an error, got %q", got)
	}
	if runtime.GOOS == "linux" && string(got[1:]) != "未启用终端：请在服务器上重新运行升级命令" {
		t.Fatalf("reason %q", got[1:])
	}
}

func TestTerminalRelaysAreLimited(t *testing.T) {
	_, e := resilienceEngine(t)
	helpers := pipeHelpers(e)
	panel := newTerminalPanel(t)
	panel.request(maxTerminalRelays + 1)
	runAgent(t, e, panel.endpoint())
	refused := 0
	for range maxTerminalRelays + 1 {
		relay := panel.awaitRelay(t)
		_ = relay.ws.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
		if data, _, err := wsconn.Receive(relay.ws); err == nil && data[0] == terminal.FrameError && strings.Contains(string(data), "4 个终端") {
			refused++
		}
	}
	if refused != 1 || len(helpers) != maxTerminalRelays {
		t.Fatalf("%d refused, %d helpers dialled", refused, len(helpers))
	}
}

func TestTerminalRelayThroughHelperSocket(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "t.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Skip("unix sockets unavailable:", err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		if typ, _, err := terminal.ReadFrame(conn); err == nil && typ == terminal.FrameTicket {
			_ = terminal.WriteFrame(conn, terminal.FrameError, []byte("终端授权已使用，请重新连接"))
		}
	}()
	_, e := resilienceEngine(t)
	e.SetIdentity("", socket)
	panel := newTerminalPanel(t)
	panel.request(1)
	runAgent(t, e, panel.endpoint())
	relay := panel.awaitRelay(t)
	if got := receiveMessage(t, relay.ws); string(got) != "\x06终端授权已使用，请重新连接" {
		t.Fatalf("helper refusal not relayed: %q", got)
	}
}

func TestTerminalRelayURLs(t *testing.T) {
	const sid = "0123456789abcdef0123456789abcdef"
	for raw, ok := range map[string]bool{
		"wss://ny333.fluxapi.pro/api/v1/agent/terminal/" + sid:        true,
		"ws://192.0.2.1:8080/panel/api/v1/agent/terminal/" + sid:      true,
		"https://ny333.fluxapi.pro/api/v1/agent/terminal/" + sid:      false,
		"wss://ny333.fluxapi.pro/api/v1/agent/terminal/" + sid + "x":  false,
		"wss://ny333.fluxapi.pro/api/v1/agent/connect":                false,
		"wss://user@ny333.fluxapi.pro/api/v1/agent/terminal/" + sid:   false,
		"wss://ny333.fluxapi.pro/api/v1/agent/terminal/" + sid + "?a": false,
		"wss:///api/v1/agent/terminal/" + sid:                         false,
	} {
		if _, err := terminalRelayURL(raw, sid); (err == nil) != ok {
			t.Errorf("%s: accepted=%v", raw, err == nil)
		}
	}
	if _, err := terminalRelayURL("wss://panel.example/api/v1/agent/terminal/../x", "../x"); err == nil {
		t.Error("invalid session id accepted")
	}
}
