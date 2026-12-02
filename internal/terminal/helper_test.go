package terminal

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// helperFixture is a helper configuration with a pinned key in a temporary
// directory.
type helperFixture struct {
	cfg     Config
	private ed25519.PrivateKey
}

func newHelperFixture(t *testing.T) *helperFixture {
	t.Helper()
	dir := t.TempDir()
	public, private := testKey(t)
	keyPath := filepath.Join(dir, "terminal.pub")
	if err := os.WriteFile(keyPath, []byte(EncodePublicKey(public)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	machinePath := filepath.Join(dir, "machine-id")
	if err := os.WriteFile(machinePath, []byte(testMachine+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return &helperFixture{private: private, cfg: Config{
		KeyPath: keyPath, NonceDir: filepath.Join(dir, "nonces"), MachineIDPath: machinePath,
		PasswdPath: "/etc/passwd", MaxDuration: time.Hour, TicketTimeout: 5 * time.Second, Now: time.Now,
	}}
}

func (f *helperFixture) ticket(t *testing.T, change func(*Claims)) []byte {
	t.Helper()
	c := testClaims(time.Now())
	c.SessionID = strings.Repeat("5a", 16)
	c.Nonce = newNonce()
	if change != nil {
		change(&c)
	}
	ticket, err := Sign(f.private, c)
	if err != nil {
		t.Fatal(err)
	}
	return []byte(ticket)
}

var nonceCounter atomic.Uint64

func newNonce() string { return fmt.Sprintf("%032x", nonceCounter.Add(1)) }

// serve runs the helper on one end of a pipe and returns the other end and
// the helper's result.
func (f *helperFixture) serve(t *testing.T) (net.Conn, <-chan error) {
	t.Helper()
	client, server := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- Serve(f.cfg, server) }()
	t.Cleanup(func() { client.Close() })
	return client, done
}

// fakeShell stands in for a shell on a terminal.
type fakeShell struct {
	output  chan []byte
	input   chan []byte
	resized chan [2]uint16
	signals chan bool
	exit    chan error
	// hupExits makes SIGHUP end the shell, as it does a real one.
	hupExits  bool
	closed    chan struct{}
	closeOnce sync.Once
}

func newFakeShell() *fakeShell {
	return &fakeShell{output: make(chan []byte, 16), input: make(chan []byte, 16), resized: make(chan [2]uint16, 4),
		signals: make(chan bool, 8), exit: make(chan error, 2), closed: make(chan struct{}), hupExits: true}
}

func (s *fakeShell) Read(b []byte) (int, error) {
	select {
	case data := <-s.output:
		return copy(b, data), nil
	case <-s.closed:
		return 0, io.EOF
	}
}
func (s *fakeShell) Write(b []byte) (int, error) {
	s.input <- append([]byte(nil), b...)
	return len(b), nil
}
func (s *fakeShell) Resize(cols, rows uint16) error {
	s.resized <- [2]uint16{cols, rows}
	return nil
}
func (s *fakeShell) Wait() error { return <-s.exit }
func (s *fakeShell) Signal(kill bool) {
	s.signals <- kill
	if kill || s.hupExits {
		select {
		case s.exit <- errors.New("signal"):
		default:
		}
	}
}
func (s *fakeShell) Close() error {
	s.closeOnce.Do(func() { close(s.closed) })
	return nil
}

func expectFrame(t *testing.T, conn net.Conn, want byte) []byte {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	typ, payload, err := ReadFrame(conn)
	if err != nil || typ != want {
		t.Fatalf("expected frame %d, got %d %q %v", want, typ, payload, err)
	}
	return payload
}

func TestHelperRelaysASession(t *testing.T) {
	f := newHelperFixture(t)
	shell := newFakeShell()
	f.cfg.start = func(Config, uint16, uint16) (process, error) { return shell, nil }
	conn, done := f.serve(t)
	if err := WriteFrame(conn, FrameTicket, f.ticket(t, nil)); err != nil {
		t.Fatal(err)
	}
	if err := WriteFrame(conn, FrameResize, ResizePayload(120, 40)); err != nil {
		t.Fatal(err)
	}
	if got := <-shell.resized; got != [2]uint16{120, 40} {
		t.Fatalf("resized to %v", got)
	}
	for _, frame := range []struct {
		typ     byte
		payload string
	}{{FrameKeepalive, ""}, {FrameInput, "uptime\r"}} {
		if err := WriteFrame(conn, frame.typ, []byte(frame.payload)); err != nil {
			t.Fatal(err)
		}
	}
	if got := <-shell.input; string(got) != "uptime\r" {
		t.Fatalf("shell got %q", got)
	}
	shell.output <- []byte("up 3 days\r\n")
	if got := expectFrame(t, conn, FrameOutput); string(got) != "up 3 days\r\n" {
		t.Fatalf("output %q", got)
	}
	shell.exit <- nil
	if got := expectFrame(t, conn, FrameExit); string(got) != "会话已结束" {
		t.Fatalf("exit message %q", got)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if kill := <-shell.signals; kill {
		t.Fatal("exited shell's group was killed instead of hung up")
	}
}

func TestHelperRefusals(t *testing.T) {
	f := newHelperFixture(t)
	started := 0
	f.cfg.start = func(Config, uint16, uint16) (process, error) {
		started++
		shell := newFakeShell()
		shell.exit <- nil
		return shell, nil
	}
	refused := func(name string, frameType byte, payload []byte, message string) {
		t.Helper()
		conn, done := f.serve(t)
		if err := WriteFrame(conn, frameType, payload); err != nil {
			t.Fatal(err)
		}
		if got := expectFrame(t, conn, FrameError); !strings.Contains(string(got), message) {
			t.Errorf("%s: refusal %q, want %q", name, got, message)
		}
		if err := <-done; err == nil {
			t.Errorf("%s: helper reported success", name)
		}
	}
	_, other := testKey(t)
	foreign, _ := Sign(other, testClaims(time.Now()))
	refused("first frame", FrameInput, []byte("id\r"), "终端请求无效")
	refused("foreign key", FrameTicket, []byte(foreign), "公钥")
	refused("expired", FrameTicket, f.ticket(t, func(c *Claims) { c.Expires = time.Now().Add(-time.Second).Unix() }), "已过期")
	refused("other machine", FrameTicket, f.ticket(t, func(c *Claims) { c.MachineID = strings.Repeat("e", 32) }), "machine-id")
	ticket := f.ticket(t, nil)
	conn, done := f.serve(t)
	if err := WriteFrame(conn, FrameTicket, ticket); err != nil {
		t.Fatal(err)
	}
	expectFrame(t, conn, FrameExit)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	refused("replay", FrameTicket, ticket, "已使用")
	if err := os.Remove(f.cfg.KeyPath); err != nil {
		t.Fatal(err)
	}
	refused("no key", FrameTicket, f.ticket(t, nil), "未启用终端")
	if started != 1 {
		t.Fatalf("%d shells started; only the valid ticket may start one", started)
	}
}

func TestHelperRefusesWritableKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	f := newHelperFixture(t)
	if err := os.Chmod(f.cfg.KeyPath, 0o666); err != nil {
		t.Fatal(err)
	}
	f.cfg.start = func(Config, uint16, uint16) (process, error) { t.Error("shell started"); return nil, ErrUnsupported }
	conn, done := f.serve(t)
	if err := WriteFrame(conn, FrameTicket, f.ticket(t, nil)); err != nil {
		t.Fatal(err)
	}
	expectFrame(t, conn, FrameError)
	if err := <-done; err == nil {
		t.Fatal("writable key accepted")
	}
}

func TestHelperHangsUpWhenTheConnectionCloses(t *testing.T) {
	f := newHelperFixture(t)
	shell := newFakeShell()
	shell.hupExits = false // ignores SIGHUP: needs SIGKILL
	f.cfg.start = func(Config, uint16, uint16) (process, error) { return shell, nil }
	conn, done := f.serve(t)
	if err := WriteFrame(conn, FrameTicket, f.ticket(t, nil)); err != nil {
		t.Fatal(err)
	}
	if err := WriteFrame(conn, FrameInput, []byte("x")); err != nil {
		t.Fatal(err)
	}
	<-shell.input
	conn.Close()
	if kill := <-shell.signals; kill {
		t.Fatal("first signal was SIGKILL")
	}
	select {
	case kill := <-shell.signals:
		if !kill {
			t.Fatal("second signal was not SIGKILL")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shell ignoring SIGHUP was not killed")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestHelperEndsSessionsAtTheTimeLimit(t *testing.T) {
	f := newHelperFixture(t)
	f.cfg.MaxDuration = 100 * time.Millisecond
	shell := newFakeShell()
	f.cfg.start = func(Config, uint16, uint16) (process, error) { return shell, nil }
	conn, done := f.serve(t)
	if err := WriteFrame(conn, FrameTicket, f.ticket(t, nil)); err != nil {
		t.Fatal(err)
	}
	if got := expectFrame(t, conn, FrameError); !strings.Contains(string(got), "上限") {
		t.Fatalf("limit message %q", got)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestHelperWaitsBrieflyForTheTicket(t *testing.T) {
	f := newHelperFixture(t)
	f.cfg.TicketTimeout = 50 * time.Millisecond
	_, done := f.serve(t)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("silent connection served")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("helper kept waiting for a ticket")
	}
}

func TestHelperConfiguration(t *testing.T) {
	cfg, err := HelperConfig("nekopass-agent", "")
	if err != nil || cfg.KeyPath != "/etc/nekopass/terminal.pub" || cfg.NonceDir != "/run/nekopass-agent-terminal-nonces" || cfg.MaxDuration != 12*time.Hour {
		t.Fatalf("default config %+v %v", cfg, err)
	}
	if cfg, err = HelperConfig("nekopass-agent-hk2", ""); err != nil || cfg.KeyPath != "/etc/nekopass-agent-hk2/terminal.pub" {
		t.Fatalf("named service config %+v %v", cfg, err)
	}
	for _, bad := range []string{"", "sshd", "nekopass-agent-../x", "nekopass-agent-UPPER"} {
		if _, err := HelperConfig(bad, ""); err == nil {
			t.Errorf("service %q accepted", bad)
		}
	}
	if _, err := HelperConfig("nekopass-agent", "relative/terminal.pub"); err == nil {
		t.Error("relative key path accepted")
	}
}

func TestRootShellLookup(t *testing.T) {
	accountEntries := "daemon:x:1:1::/usr/sbin:/usr/sbin/nologin\r\nroot:x:0:0:root:/root:/usr/bin/zsh\nuser:x:1000:1000::/home/u:/bin/bash\n"
	if got := rootShellField([]byte(accountEntries)); got != "/usr/bin/zsh" {
		t.Fatalf("root shell %q", got)
	}
	if got := rootShellField([]byte("rootless:x:0:0::/:/bin/sh\n")); got != "" {
		t.Fatalf("matched another account: %q", got)
	}
	for _, unusable := range []string{"", "bash", "/usr/sbin/nologin", "/bin/false", "/no/such/shell"} {
		if usableShell(unusable) {
			t.Errorf("shell %q considered usable", unusable)
		}
	}
	env := strings.Join(shellEnvironment("/bin/bash"), "\n")
	for _, want := range []string{"TERM=xterm-256color", "HOME=/root", "USER=root", "LOGNAME=root", "SHELL=/bin/bash", "LANG=C.UTF-8", "PATH=/usr/local/sbin:"} {
		if !strings.Contains(env, want) {
			t.Errorf("environment lacks %s", want)
		}
	}
}

// A program that stops reading its terminal fills the shell's input and then
// the helper's queue. The helper must keep seeing the connection: it ends
// the session and hangs up the shell instead of leaving a root shell behind
// an administrator who left.
func TestHelperEndsASessionWhoseProgramStopsReading(t *testing.T) {
	f := newHelperFixture(t)
	f.cfg.InputStall = 200 * time.Millisecond
	shell := newFakeShell()
	f.cfg.start = func(Config, uint16, uint16) (process, error) { return shell, nil }
	conn, done := f.serve(t)
	if err := WriteFrame(conn, FrameTicket, f.ticket(t, nil)); err != nil {
		t.Fatal(err)
	}
	// The fake shell takes 16 writes, one more blocks, then 64 are queued.
	go func() {
		for range 16 + 1 + 64 + 2 {
			if WriteFrame(conn, FrameInput, []byte("x")) != nil {
				return
			}
		}
	}()
	for {
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		typ, payload, err := ReadFrame(conn)
		if err != nil {
			t.Fatalf("session not ended: %v", err)
		}
		if typ == FrameError {
			if !strings.Contains(string(payload), "未读取输入") {
				t.Fatalf("reason %q", payload)
			}
			break
		}
	}
	select {
	case kill := <-shell.signals:
		if kill {
			t.Fatal("first signal was SIGKILL")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shell not hung up")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// Let the blocked write finish.
	for len(shell.input) > 0 {
		<-shell.input
	}
}
