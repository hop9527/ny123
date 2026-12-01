//go:build linux

package agent

import (
	"bytes"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestImmediateUDPDatagrams(t *testing.T) {
	sink, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	if socketDatagramWriter(sink) != nil {
		t.Fatal("unconnected listener must use generic writer")
	}
	conn, err := net.DialUDP("udp4", nil, sink.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	write := socketDatagramWriter(conn)
	if write == nil {
		t.Fatal("connected UDP writer unavailable")
	}
	if err := sink.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	for _, packet := range [][]byte{nil, []byte("first"), bytes.Repeat([]byte{130}, 64000), []byte("last")} {
		n, err := write(packet)
		if err != nil || n != len(packet) {
			t.Fatalf("send %d: %d, %v", len(packet), n, err)
		}
		var recv [65535]byte
		got, _, err := sink.ReadFromUDP(recv[:])
		if err != nil || !bytes.Equal(recv[:got], packet) {
			t.Fatalf("receive %d: %d, %v", len(packet), got, err)
		}
	}
	if n, err := write(make([]byte, 65536)); n != 0 || !errors.Is(err, unix.EMSGSIZE) {
		t.Fatalf("oversized %d, %v", n, err)
	}
	conn.Close()
	if _, err := write([]byte("closed")); err == nil {
		t.Fatal("write to closed UDP socket succeeded")
	}
}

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

func TestImmediateUDPWouldBlockUsesOriginalDeadline(t *testing.T) {
	// A local Unix datagram queue can be filled deterministically. UDP loopback
	// can instead drop a packet at the receiver when the sender is congested.
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	file := os.NewFile(uintptr(pair[0]), "test datagram")
	defer file.Close()
	defer unix.Close(pair[1])
	if err := unix.SetsockoptInt(pair[0], unix.SOL_SOCKET, unix.SO_SNDBUF, 4096); err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte{9}, 1024)
	for i := 0; ; i++ {
		err := unix.Sendto(pair[0], data, unix.MSG_DONTWAIT, nil)
		if errors.Is(err, unix.EAGAIN) {
			break
		}
		if err != nil || i > 500 {
			t.Fatalf("failed to fill queue: %v", err)
		}
	}
	raw, err := file.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	c := new(fallbackPacketRecorder)
	write := immediateUDPWriter(c, raw)
	start := time.Now()
	n, err := write(data)
	if err != nil || n != len(data) || len(c.packets) != 1 || !bytes.Equal(data, c.packets[0]) {
		t.Fatalf("fallback lost or duplicated datagram")
	}
	if len(c.deadlines) != 2 || c.deadlines[0].Before(start.Add(time.Second)) || c.deadlines[0].After(time.Now().Add(time.Second)) || !c.deadlines[1].IsZero() {
		t.Fatal("fallback did not install and clear full write deadline")
	}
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
