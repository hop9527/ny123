//go:build linux

package terminal

import (
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

// readUntilExit collects output frames until the exit frame.
func readUntilExit(t *testing.T, conn net.Conn) (output, exit string) {
	t.Helper()
	var b strings.Builder
	_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))
	for {
		typ, payload, err := ReadFrame(conn)
		if err != nil {
			t.Fatalf("session ended without an exit frame: %v; output %q", err, b.String())
		}
		switch typ {
		case FrameOutput:
			b.Write(payload)
		case FrameExit:
			return b.String(), string(payload)
		case FrameError:
			t.Fatalf("error frame %q; output %q", payload, b.String())
		}
	}
}

func TestShellRunsOnAPseudoTerminal(t *testing.T) {
	f := newHelperFixture(t)
	f.cfg.Shell = "/bin/sh"
	conn, done := f.serve(t)
	for _, frame := range []struct {
		typ     byte
		payload []byte
	}{
		{FrameTicket, f.ticket(t, nil)},
		{FrameResize, ResizePayload(100, 40)},
		{FrameInput, []byte("stty size; tty; echo marker-$((6*7)) $TERM; exit 3\n")},
	} {
		if err := WriteFrame(conn, frame.typ, frame.payload); err != nil {
			t.Fatal(err)
		}
	}
	output, exit := readUntilExit(t, conn)
	for _, want := range []string{"40 100", "/dev/pts/", "marker-42 xterm-256color"} {
		if !strings.Contains(output, want) {
			t.Errorf("output lacks %q: %q", want, output)
		}
	}
	if exit != "会话已结束（退出码 3）" {
		t.Errorf("exit message %q", exit)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestClosingTheConnectionHangsUpTheShell(t *testing.T) {
	f := newHelperFixture(t)
	f.cfg.Shell = "/bin/sh"
	conn, done := f.serve(t)
	if err := WriteFrame(conn, FrameTicket, f.ticket(t, nil)); err != nil {
		t.Fatal(err)
	}
	if err := WriteFrame(conn, FrameInput, []byte("echo started; exec sleep 600\n")); err != nil {
		t.Fatal(err)
	}
	var seen strings.Builder
	_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))
	for !strings.Contains(seen.String(), "started\r\n") {
		typ, payload, err := ReadFrame(conn)
		if err != nil {
			t.Fatalf("no output: %v %q", err, seen.String())
		}
		if typ == FrameOutput {
			seen.Write(payload)
		}
	}
	began := time.Now()
	conn.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("shell kept running after the connection closed")
	}
	if elapsed := time.Since(began); elapsed > 5*time.Second {
		t.Fatalf("hang-up took %v", elapsed)
	}
}

// As root (the panel test host), the default configuration starts root's
// login shell in /root. Login profiles may change the locale, so only the
// identity and directory are checked.
func TestRootLoginShell(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root, like the installed helper")
	}
	f := newHelperFixture(t)
	conn, done := f.serve(t)
	if err := WriteFrame(conn, FrameTicket, f.ticket(t, nil)); err != nil {
		t.Fatal(err)
	}
	if err := WriteFrame(conn, FrameInput, []byte("echo \"id=$(id -u) home=$HOME user=$USER pwd=$(pwd)\"; exit\n")); err != nil {
		t.Fatal(err)
	}
	output, _ := readUntilExit(t, conn)
	if !strings.Contains(output, "id=0 home=/root user=root pwd=/root") {
		t.Fatalf("unexpected root shell environment: %q", output)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if shell := loginShell("/etc/passwd"); !usableShell(shell) {
		t.Fatalf("root login shell %q unusable", shell)
	}
}
