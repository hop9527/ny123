//go:build linux

package agent

import (
	"bytes"
	"net"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type fallbackPacketRecorder struct {
	net.Conn
	deadlines []time.Time
	packets   [][]byte
}

func (c *fallbackPacketRecorder) SetWriteDeadline(d time.Time) error {
	c.deadlines = append(c.deadlines, d)
	return nil
}
func (c *fallbackPacketRecorder) Write(p []byte) (int, error) {
	c.packets = append(c.packets, bytes.Clone(p))
	return len(p), nil
}

func TestImmediateFramedWriteResumesWithinHeaderAndPayload(t *testing.T) {
	payload := []byte{1, 2, 3, 4, 5}
	frame := append([]byte{0, 0, 0, 5}, payload...)
	for committed := 0; committed < len(frame); committed++ {
		fallback := new(fallbackPacketRecorder)
		n, err := finishPartialFrame(fallback, frame[:4], frame[4:], committed)
		if err != nil || n != len(payload) || !bytes.Equal(bytes.Join(fallback.packets, nil), frame[committed:]) || len(fallback.deadlines) != 2 || !fallback.deadlines[1].IsZero() {
			t.Fatalf("resume at %d: n=%d err=%v", committed, n, err)
		}
	}
}

func TestImmediateFramedKernelPartialSend(t *testing.T) {
	// A small socketpair buffer forces a partial stream send without relying
	// on the remote host's TCP congestion/window or scheduler.
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	file := os.NewFile(uintptr(pair[0]), "test stream")
	defer file.Close()
	defer unix.Close(pair[1])
	if err := unix.SetsockoptInt(pair[0], unix.SOL_SOCKET, unix.SO_SNDBUF, 4096); err != nil {
		t.Fatal(err)
	}
	raw, err := file.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	storage := make([]byte, 4+64000)
	for i := 4; i < len(storage); i++ {
		storage[i] = byte(i * 13)
	}
	fallback := new(fallbackPacketRecorder)
	framed := &framedDatagram{Conn: fallback}
	write := immediateFramedTCPWriter(framed, fallback, raw)
	n, err := write(storage[4:])
	if err != nil || n != 64000 || len(fallback.packets) != 1 {
		t.Fatalf("expected partial write+one fallback: %d, %v, %d", n, err, len(fallback.packets))
	}
	dst := make([]byte, len(storage))
	prefix := len(storage) - len(fallback.packets[0])
	if prefix < 1 || prefix >= len(storage) {
		t.Fatalf("expected kernel partial acceptance, got %d", prefix)
	}
	for off := 0; off < prefix; {
		n, err := unix.Read(pair[1], dst[off:prefix])
		if err != nil || n == 0 {
			t.Fatalf("kernel prefix %d %v", n, err)
		}
		off += n
	}
	copy(dst[prefix:], fallback.packets[0])
	copy(storage[:4], framed.writeHeader[:])
	if !bytes.Equal(dst, storage) {
		t.Fatal("partial frame duplicated or lost bytes")
	}
}

func TestImmediateFramedNormalTCP(t *testing.T) {
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	tcp, err := net.DialTCP("tcp4", nil, ln.Addr().(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	remote, err := ln.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	remote.SetReadDeadline(time.Now().Add(2 * time.Second))
	writer := &framedDatagram{Conn: &bufferedConn{Conn: tcp}}
	receiver := &framedDatagram{Conn: remote}
	write := socketDatagramWriter(writer)
	if write == nil {
		t.Fatal("missing plain TCP writer")
	}
	for i, p := range [][]byte{nil, []byte("alpha"), bytes.Repeat([]byte{172}, 65000), []byte("omega")} {
		var n int
		if i == 1 {
			n, err = writer.Write(p)
		} else {
			n, err = write(p)
		}
		if err != nil || n != len(p) {
			t.Fatalf("send %d: %d, %v", i, n, err)
		}
		recv := make([]byte, maxDatagram)
		n, err = receiver.Read(recv)
		if err != nil || !bytes.Equal(p, recv[:n]) {
			t.Fatalf("read %d: %d, %v", i, n, err)
		}
	}
}
