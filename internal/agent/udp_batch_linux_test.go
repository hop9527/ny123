//go:build linux

package agent

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// streamRecorder stands in for the TCP stream that finishes a partial batch.
type streamRecorder struct {
	net.Conn
	deadlines []time.Time
	written   []byte
	room      int // bytes accepted before timeouts; negative is unlimited
}

type timeoutError struct{}

func (timeoutError) Error() string { return "i/o timeout" }
func (timeoutError) Timeout() bool { return true }

func (c *streamRecorder) SetWriteDeadline(d time.Time) error {
	c.deadlines = append(c.deadlines, d)
	return nil
}

func (c *streamRecorder) Write(p []byte) (int, error) {
	if c.room < 0 {
		c.written = append(c.written, p...)
		return len(p), nil
	}
	n := min(len(p), c.room)
	c.room -= n
	c.written = append(c.written, p[:n]...)
	if n < len(p) {
		return n, timeoutError{}
	}
	return n, nil
}

func frameStream(datagrams [][]byte) []byte {
	var stream []byte
	for _, p := range datagrams {
		stream = appendFrame(stream, p)
	}
	return stream
}

// finishingWriter prepares the frame headers a partial send leaves behind.
func finishingWriter(rec *streamRecorder, datagrams [][]byte) *framedBatchWriter {
	w := newFramedBatchWriter(&framedDatagram{Conn: rec}, rec, nil)
	for i, p := range datagrams {
		w.headers[i] = [4]byte(appendFrame(nil, p)[:4])
	}
	return w
}

func TestFramedBatchWriterResumesAnywhere(t *testing.T) {
	datagrams := [][]byte{[]byte("abc"), nil, []byte("hello"), bytes.Repeat([]byte{7}, 300)}
	want := frameStream(datagrams)
	for accepted := range len(want) {
		rec := &streamRecorder{room: -1}
		w := finishingWriter(rec, datagrams)
		complete, partial, err := w.finish(datagrams, accepted, nil)
		if err != nil || complete != len(datagrams) || partial != 0 {
			t.Fatalf("accepted %d: complete=%d partial=%d err=%v", accepted, complete, partial, err)
		}
		if !bytes.Equal(rec.written, want[accepted:]) {
			t.Fatalf("accepted %d: wrote %d bytes, want %d", accepted, len(rec.written), len(want)-accepted)
		}
		if n := len(rec.deadlines); n != 2 || !rec.deadlines[n-1].IsZero() {
			t.Fatalf("accepted %d: deadlines %v", accepted, rec.deadlines)
		}
	}
}

func TestFramedBatchWriterStopsWhenAFrameStalls(t *testing.T) {
	datagrams := [][]byte{[]byte("first"), []byte("second"), []byte("third")}
	want := frameStream(datagrams)
	// The stream accepts the first frame and part of the second, then times
	// out without completing another frame.
	rec := &streamRecorder{room: 15}
	w := finishingWriter(rec, datagrams)
	var progress atomic.Bool
	complete, partial, err := w.finish(datagrams, 2, &progress)
	var timeout interface{ Timeout() bool }
	if !errors.As(err, &timeout) || complete != 1 || partial != 4 {
		t.Fatalf("complete=%d partial=%d err=%v", complete, partial, err)
	}
	if !progress.Load() {
		t.Fatal("a completed frame did not count as activity")
	}
	if !bytes.Equal(rec.written, want[2:2+15]) || !rec.deadlines[len(rec.deadlines)-1].IsZero() {
		t.Fatalf("wrote %q", rec.written)
	}
}

func TestFramedBatchWriterKernelPartialSend(t *testing.T) {
	// A small socketpair buffer forces a partial send without depending on a
	// TCP peer's window.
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
	var datagrams [][]byte
	for i := range 40 {
		datagrams = append(datagrams, bytes.Repeat([]byte{byte(i)}, 1500+i))
	}
	want := frameStream(datagrams)
	rec := &streamRecorder{room: -1}
	w := newFramedBatchWriter(&framedDatagram{Conn: rec}, rec, raw)
	complete, partial, err := w.writeBatch(datagrams, nil)
	if err != nil || complete != len(datagrams) || partial != 0 {
		t.Fatalf("complete=%d partial=%d err=%v", complete, partial, err)
	}
	prefix := len(want) - len(rec.written)
	if prefix < 1 || prefix >= len(want) {
		t.Fatalf("expected a partial kernel send, kernel took %d of %d bytes", prefix, len(want))
	}
	got := make([]byte, 0, len(want))
	buf := make([]byte, 64<<10)
	for len(got) < prefix {
		n, err := unix.Read(pair[1], buf)
		if err != nil || n == 0 {
			t.Fatalf("kernel prefix: %d, %v", n, err)
		}
		got = append(got, buf[:n]...)
	}
	got = append(got, rec.written...)
	if !bytes.Equal(got, want) {
		t.Fatal("batch duplicated or lost bytes")
	}
}

func tcpPair(t *testing.T) (*net.TCPConn, *net.TCPConn) {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	local, err := net.DialTCP("tcp4", nil, ln.Addr().(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { local.Close() })
	remote, err := ln.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { remote.Close() })
	return local, remote
}

func TestFramedBatchWriterSharesStreamWithWrite(t *testing.T) {
	local, remote := tcpPair(t)
	writer := &framedDatagram{Conn: &bufferedConn{Conn: local}}
	w := datagramBatchWriterFor(writer)
	if _, ok := w.(*framedBatchWriter); !ok {
		t.Fatalf("plain TCP frames use %T", w)
	}
	if w := datagramBatchWriterFor(&framedDatagram{Conn: &streamRecorder{}}); w != nil {
		t.Fatalf("wrapped stream must keep its own Write, got %T", w)
	}
	want := batchTestDatagrams()
	done := make(chan error, 1)
	go func() {
		// Alternate batches with the regular single-frame Write.
		for i := 0; i < len(want); {
			if i%3 == 1 {
				if _, err := writer.Write(want[i]); err != nil {
					done <- err
					return
				}
				i++
				continue
			}
			end := min(len(want), i+7)
			if _, _, err := w.writeBatch(want[i:end], nil); err != nil {
				done <- err
				return
			}
			i = end
		}
		done <- nil
	}()
	remote.SetReadDeadline(time.Now().Add(5 * time.Second))
	receiver := &framedDatagram{Conn: remote}
	buf := make([]byte, maxDatagram)
	for i, p := range want {
		n, err := receiver.Read(buf)
		if err != nil || !bytes.Equal(buf[:n], p) {
			t.Fatalf("datagram %d: %d bytes, %v", i, n, err)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// datagramRecorder stands in for a connected UDP socket's bounded write.
type datagramRecorder struct {
	net.Conn
	deadlines []time.Time
	packets   [][]byte
}

func (c *datagramRecorder) SetWriteDeadline(d time.Time) error {
	c.deadlines = append(c.deadlines, d)
	return nil
}

func (c *datagramRecorder) Write(p []byte) (int, error) {
	c.packets = append(c.packets, bytes.Clone(p))
	return len(p), nil
}

// A full socket buffer sends the next datagram on the bounded write path,
// keeping order, then batching resumes.
func TestUDPSendBatchWouldBlockUsesBoundedWrite(t *testing.T) {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	file := os.NewFile(uintptr(pair[0]), "datagram socket")
	defer file.Close()
	defer unix.Close(pair[1])
	if err := unix.SetsockoptInt(pair[0], unix.SOL_SOCKET, unix.SO_SNDBUF, 4096); err != nil {
		t.Fatal(err)
	}
	raw, err := file.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	rec := new(datagramRecorder)
	w := newUDPSendBatch(rec, raw)
	var want [][]byte
	for i := range 40 {
		p := bytes.Repeat([]byte{byte(i)}, 1000)
		p[0] = byte(i)
		want = append(want, p)
	}
	complete, partial, err := w.writeBatch(want, nil)
	if err != nil || complete != len(want) || partial != 0 {
		t.Fatalf("complete=%d partial=%d err=%v", complete, partial, err)
	}
	var kernel [][]byte
	buf := make([]byte, 2048)
	for {
		n, err := unix.Read(pair[1], buf)
		if err != nil {
			break
		}
		kernel = append(kernel, bytes.Clone(buf[:n]))
	}
	if len(kernel) == 0 || len(rec.packets) == 0 {
		t.Fatalf("socket took %d datagrams, bounded path %d; want both", len(kernel), len(rec.packets))
	}
	got := append(kernel, rec.packets...)
	if len(got) != len(want) {
		t.Fatalf("%d datagrams delivered, want %d", len(got), len(want))
	}
	for i := range want {
		if !bytes.Equal(got[i], want[i]) {
			t.Fatalf("datagram %d out of order", i)
		}
	}
	if len(rec.deadlines) != 2*len(rec.packets) {
		t.Fatalf("%d deadline changes for %d bounded writes", len(rec.deadlines), len(rec.packets))
	}
	for i := 0; i < len(rec.deadlines); i += 2 {
		if rec.deadlines[i].IsZero() || !rec.deadlines[i+1].IsZero() {
			t.Fatalf("bounded write %d: deadlines %v", i/2, rec.deadlines[i:i+2])
		}
	}
}

func TestUDPSendBatchErrors(t *testing.T) {
	_, conn := udpPair(t)
	w := datagramBatchWriterFor(conn)
	// IPv4 UDP carries at most 65507 payload bytes.
	if complete, _, err := w.writeBatch([][]byte{[]byte("ok"), make([]byte, 65508)}, nil); err == nil || complete != 1 {
		t.Fatalf("oversized datagram: complete=%d err=%v", complete, err)
	}
	conn.Close()
	if complete, _, err := w.writeBatch([][]byte{[]byte("late")}, nil); err == nil || complete != 0 {
		t.Fatalf("write after close: complete=%d err=%v", complete, err)
	}
}

func udpPair(t *testing.T) (*net.UDPConn, *net.UDPConn) {
	t.Helper()
	a, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	b, err := net.DialUDP("udp4", nil, a.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return a, b
}

func TestUDPSendAndReceiveBatches(t *testing.T) {
	sink, conn := udpPair(t)
	_ = sink.SetReadBuffer(4 << 20)
	w := datagramBatchWriterFor(&billedConn{Conn: conn})
	if w != nil {
		t.Fatal("billing wrapper must be removed by the caller")
	}
	w = datagramBatchWriterFor(conn)
	if _, ok := w.(*udpSendBatch); !ok {
		t.Fatalf("connected UDP uses %T", w)
	}
	if datagramBatchWriterFor(sink) != nil {
		t.Fatal("unconnected socket must not use the connected writer")
	}
	src := conn.LocalAddr().(*net.UDPAddr).AddrPort()
	reply := replyWriter(sink, src)
	if _, ok := reply.(*udpReplyBatch); !ok {
		t.Fatalf("reply writer %T", reply)
	}
	r := datagramReader(conn)
	if _, ok := r.(*udpRecvBatch); !ok {
		t.Fatalf("connected UDP reads with %T", r)
	}
	// Groups stay well inside default socket buffers, so loopback never drops.
	groups := [][][]byte{{nil, []byte("first")}, {bytes.Repeat([]byte{9}, 65000), []byte("after large")}}
	for g := range 6 {
		var group [][]byte
		for i := range 25 {
			group = append(group, bytes.Repeat([]byte{byte(g*25 + i)}, (g*25+i)*97%1500))
		}
		groups = append(groups, group)
	}
	buf := make([]byte, maxDatagram)
	sent, reads := 0, 0
	for g, group := range groups {
		complete, partial, err := w.writeBatch(group, nil)
		if err != nil || complete != len(group) || partial != 0 {
			t.Fatalf("group %d: complete=%d partial=%d err=%v", g, complete, partial, err)
		}
		for i, p := range group {
			sink.SetReadDeadline(time.Now().Add(5 * time.Second))
			n, from, err := sink.ReadFromUDPAddrPort(buf)
			if err != nil || !bytes.Equal(buf[:n], p) || from != src {
				t.Fatalf("group %d datagram %d: %d bytes from %v, %v", g, i, n, from, err)
			}
		}
		// Reply with the same datagrams and read them back in batches.
		if complete, _, err := reply.writeBatch(group, nil); err != nil || complete != len(group) {
			t.Fatalf("group %d reply: complete=%d err=%v", g, complete, err)
		}
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		for i := 0; i < len(group); reads++ {
			batch, err := r.readBatch()
			if err != nil {
				t.Fatalf("group %d after %d datagrams: %v", g, i, err)
			}
			for _, p := range batch {
				if !bytes.Equal(p, group[i]) {
					t.Fatalf("group %d datagram %d: %d bytes, want %d", g, i, len(p), len(group[i]))
				}
				i++
			}
		}
		sent += len(group)
	}
	if reads >= sent {
		t.Fatalf("%d datagrams took %d reads", sent, reads)
	}
}

func TestUDPReplyBatchAddressesDualStackSockets(t *testing.T) {
	listener, err := net.ListenUDP("udp", &net.UDPAddr{})
	if err != nil {
		t.Skip("dual-stack UDP unavailable:", err)
	}
	defer listener.Close()
	port := listener.LocalAddr().(*net.UDPAddr).Port
	client, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	listener.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, from, err := listener.ReadFromUDPAddrPort(buf)
	if err != nil {
		t.Fatal(err)
	}
	// readUDP unmaps sources before keying associations.
	source := netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
	w := replyWriter(listener, source)
	if _, ok := w.(*udpReplyBatch); !ok {
		t.Fatalf("reply writer %T", w)
	}
	if complete, _, err := w.writeBatch([][]byte{[]byte("one"), []byte("two")}, nil); err != nil || complete != 2 {
		t.Fatalf("complete=%d err=%v", complete, err)
	}
	for _, want := range []string{"one", "two"} {
		client.SetReadDeadline(time.Now().Add(5 * time.Second))
		n, err := client.Read(buf)
		if err != nil || string(buf[:n]) != want {
			t.Fatalf("got %q, %v", buf[:n], err)
		}
	}
	if w := replyWriter(listener, netip.MustParseAddrPort("[fe80::1%lo]:9")); w == nil {
		t.Fatal("scoped address needs the generic writer")
	} else if _, ok := w.(*udpReplyBatch); ok {
		t.Fatal("scoped address must not use the batch writer")
	}
}

// The exit relay moves datagrams between a plain TCP frame stream and a
// connected UDP target in batches, in order, in both directions.
func TestRelayDatagramsBatchesFramesAndUDP(t *testing.T) {
	var e Engine
	local, remote := tcpPair(t)
	sink, target := udpPair(t)
	_ = sink.SetReadBuffer(4 << 20)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.relayDatagrams(ctx, &framedDatagram{Conn: &bufferedConn{Conn: remote}}, target, func() bool { return true })
	}()
	peer := &framedDatagram{Conn: local}
	// Few enough datagrams for default socket buffers, so loopback never drops.
	var want [][]byte
	for i := range 60 {
		want = append(want, bytes.Repeat([]byte{byte(i)}, 1+i*61%1400))
	}
	for _, p := range want {
		if _, err := peer.Write(p); err != nil {
			t.Fatal(err)
		}
	}
	buf := make([]byte, maxDatagram)
	var targetAddr netip.AddrPort
	for i, p := range want {
		sink.SetReadDeadline(time.Now().Add(5 * time.Second))
		n, from, err := sink.ReadFromUDPAddrPort(buf)
		if err != nil || !bytes.Equal(buf[:n], p) {
			t.Fatalf("upload %d: %d bytes, %v", i, n, err)
		}
		targetAddr = from
	}
	for _, p := range want {
		if _, err := sink.WriteToUDPAddrPort(p, targetAddr); err != nil {
			t.Fatal(err)
		}
	}
	local.SetReadDeadline(time.Now().Add(5 * time.Second))
	for i, p := range want {
		n, err := peer.Read(buf)
		if err != nil || !bytes.Equal(buf[:n], p) {
			t.Fatalf("download %d: %d bytes, %v", i, n, err)
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("relay did not stop")
	}
}
