package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	mathrand "math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"golang.org/x/time/rate"
	"google.golang.org/protobuf/proto"
)

func appendFrame(stream, p []byte) []byte {
	stream = binary.BigEndian.AppendUint32(stream, uint32(len(p)))
	return append(stream, p...)
}

func batchTestDatagrams() [][]byte {
	datagrams := [][]byte{nil, []byte("alpha"), bytes.Repeat([]byte{0xa5}, maxDatagram), {}, []byte("omega")}
	for i := range 100 {
		datagrams = append(datagrams, bytes.Repeat([]byte{byte(i)}, 1+i*37%1400))
	}
	return datagrams
}

func readAllFrames(t *testing.T, r datagramBatchReader) ([][]byte, error) {
	t.Helper()
	var got [][]byte
	for {
		batch, err := r.readBatch()
		if err != nil {
			return got, err
		}
		if len(batch) == 0 || len(batch) > datagramBatchSize {
			t.Fatalf("batch of %d datagrams", len(batch))
		}
		for _, p := range batch {
			got = append(got, bytes.Clone(p))
		}
	}
}

func TestFrameBatchReaderKeepsOrderAcrossChunking(t *testing.T) {
	want := batchTestDatagrams()
	var stream []byte
	for _, p := range want {
		stream = appendFrame(stream, p)
	}
	for name, src := range map[string]io.Reader{
		"whole":    bytes.NewReader(stream),
		"one byte": iotest.OneByteReader(bytes.NewReader(stream)),
		"half":     iotest.HalfReader(bytes.NewReader(stream)),
		"data err": iotest.DataErrReader(bytes.NewReader(stream)),
	} {
		got, err := readAllFrames(t, newFrameBatchReader(src))
		if err != io.EOF {
			t.Fatalf("%s: final error %v", name, err)
		}
		if len(got) != len(want) {
			t.Fatalf("%s: %d datagrams, want %d", name, len(got), len(want))
		}
		for i := range want {
			if !bytes.Equal(got[i], want[i]) {
				t.Fatalf("%s: datagram %d differs (%d bytes, want %d)", name, i, len(got[i]), len(want[i]))
			}
		}
	}
}

func TestFrameBatchReaderBatchesBacklog(t *testing.T) {
	var stream []byte
	for i := range datagramBatchSize + 3 {
		stream = appendFrame(stream, []byte{byte(i)})
	}
	r := newFrameBatchReader(bytes.NewReader(stream))
	first, err := r.readBatch()
	if err != nil || len(first) != datagramBatchSize {
		t.Fatalf("first batch: %d datagrams, %v", len(first), err)
	}
	second, err := r.readBatch()
	if err != nil || len(second) != 3 || second[2][0] != byte(datagramBatchSize+2) {
		t.Fatalf("second batch: %d datagrams, %v", len(second), err)
	}
}

func TestFrameBatchReaderRejectsBadStreams(t *testing.T) {
	oversized := binary.BigEndian.AppendUint32(nil, maxDatagram+1)
	if _, err := newFrameBatchReader(bytes.NewReader(oversized)).readBatch(); !errors.Is(err, errInvalidDatagramLength) {
		t.Fatalf("oversized frame: %v", err)
	}
	truncated := appendFrame(nil, []byte("complete"))
	truncated = append(appendFrame(truncated, []byte("lost tail")), 0)[:len(truncated)+6]
	r := newFrameBatchReader(bytes.NewReader(truncated))
	if batch, err := r.readBatch(); err != nil || len(batch) != 1 || string(batch[0]) != "complete" {
		t.Fatalf("complete frame before truncation: %q, %v", batch, err)
	}
	if _, err := r.readBatch(); err != io.ErrUnexpectedEOF {
		t.Fatalf("truncated frame: %v", err)
	}
	if _, err := newFrameBatchReader(iotest.ErrReader(io.ErrClosedPipe)).readBatch(); err != io.ErrClosedPipe {
		t.Fatalf("read error: %v", err)
	}
}

type emptyReader struct{}

func (emptyReader) Read([]byte) (int, error) { return 0, nil }

func TestFrameBatchReaderStopsWithoutProgress(t *testing.T) {
	if _, err := newFrameBatchReader(emptyReader{}).readBatch(); err != io.ErrNoProgress {
		t.Fatalf("endless empty reads: %v", err)
	}
}

func TestFrameProgress(t *testing.T) {
	datagrams := [][]byte{[]byte("abc"), nil, []byte("hello")}
	for _, tc := range []struct{ accepted, complete, partial int }{
		{0, 0, 0}, {3, 0, 0}, {4, 0, 0}, {6, 0, 2}, {7, 1, 0}, {10, 1, 0}, {11, 2, 0},
		{14, 2, 0}, {15, 2, 0}, {17, 2, 2}, {20, 3, 0},
	} {
		complete, partial := frameProgress(datagrams, tc.accepted)
		if complete != tc.complete || partial != tc.partial {
			t.Fatalf("accepted %d: %d complete, %d partial; want %d, %d", tc.accepted, complete, partial, tc.complete, tc.partial)
		}
	}
}

type limitedWriter struct {
	written [][]byte
	room    int
}

func (w *limitedWriter) write(p []byte) (int, error) {
	if len(p) > w.room {
		n := w.room
		w.room = 0
		return n, errors.New("full")
	}
	w.room -= len(p)
	w.written = append(w.written, p)
	return len(p), nil
}

func TestSingleDatagramWriterReportsProgress(t *testing.T) {
	w := &limitedWriter{room: 10}
	complete, partial, err := singleDatagramWriter(w.write).writeBatch([][]byte{[]byte("1234"), []byte("5678"), []byte("9abc")}, nil)
	if err == nil || complete != 2 || partial != 2 || len(w.written) != 2 {
		t.Fatalf("complete=%d partial=%d err=%v", complete, partial, err)
	}
	short := singleDatagramWriter(func(p []byte) (int, error) { return len(p) - 1, nil })
	var progress atomic.Bool
	if complete, partial, err := short.writeBatch([][]byte{[]byte("xy")}, &progress); err != io.ErrShortWrite || complete != 0 || partial != 1 || progress.Load() {
		t.Fatalf("short write: complete=%d partial=%d err=%v progress=%v", complete, partial, err, progress.Load())
	}
	if _, _, err := singleDatagramWriter(func(p []byte) (int, error) { return len(p), nil }).writeBatch([][]byte{nil}, &progress); err != nil || !progress.Load() {
		t.Fatalf("delivered datagram not counted as activity: %v", err)
	}
}

func TestUDPBatchReservationMatchesDatagramOrder(t *testing.T) {
	a := meteredAccount(t, 3000)
	a.limiter.SetLimit(rate.Inf)
	sizes := []int{1000, 1000, 1000, 1000}
	out := make([]trafficReservation, len(sizes))
	ok := make([]bool, len(sizes))
	// The rule limiter admits the first two datagrams only. Refusals there must
	// not take account allowance or account limiter tokens.
	rule := rate.NewLimiter(rate.Every(time.Hour), 2000)
	if err := a.reserveUDPBatch(sizes, 10000, rule, out, ok); err != nil {
		t.Fatal(err)
	}
	if !ok[0] || !ok[1] || ok[2] || ok[3] {
		t.Fatalf("admitted %v", ok)
	}
	a.finishUDPBatch(out, ok, []int{1000, 400, 0, 0})
	if a.disk.Traffic != 1400 || a.disk.Charged != 1400 {
		t.Fatalf("settled traffic=%d charged=%d", a.disk.Traffic, a.disk.Charged)
	}
	// 1600 bytes of allowance remain: one more datagram fits, the next ends
	// the association, and nothing after it is reserved.
	if err := a.reserveUDPBatch(sizes, 10000, nil, out, ok); !errors.Is(err, ErrQuota) {
		t.Fatalf("quota exhaustion: %v", err)
	}
	if !ok[0] || ok[1] || ok[2] || ok[3] {
		t.Fatalf("admitted after exhaustion %v", ok)
	}
	a.finishUDPBatch(out, ok, []int{1000, 0, 0, 0})
	if a.disk.Traffic != 2400 {
		t.Fatalf("traffic %d", a.disk.Traffic)
	}
}

func TestUDPBatchReservationDropsWhileAccountInvalid(t *testing.T) {
	a := meteredAccount(t, 3000)
	a.mu.Lock()
	a.policy.Enabled = false
	a.mu.Unlock()
	ok := []bool{true}
	if err := a.reserveUDPBatch([]int{10}, 10000, nil, make([]trafficReservation, 1), ok); err != nil || ok[0] {
		t.Fatalf("invalid account: ok=%v err=%v", ok, err)
	}
}

// A refused datagram is dropped without ending the association, and the
// association still forwards the datagrams that follow it.
func TestUDPBillingBatchSendsAdmittedDatagramsInOrder(t *testing.T) {
	a := meteredAccount(t, 1<<20)
	a.limiter.SetLimit(rate.Inf)
	l := &udpListener{rule: &pb.Rule{}, runtime: &ruleRuntime{limiter: rate.NewLimiter(rate.Every(time.Hour), 5)}}
	s := &udpAssociation{listener: l, rate: 10000}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	defer s.cancel()
	var got [][]byte
	w := singleDatagramWriter(func(p []byte) (int, error) { got = append(got, p); return len(p), nil })
	var batch udpBillingBatch
	delivered, err := batch.send(s, a, [][]byte{[]byte("ab"), []byte("toolong"), []byte("cde")}, w)
	if err != nil || delivered != 5 || len(got) != 2 || string(got[0]) != "ab" || string(got[1]) != "cde" || !s.active.Load() {
		t.Fatalf("delivered=%d err=%v got=%q active=%v", delivered, err, got, s.active.Load())
	}
	if s.ctx.Err() != nil {
		t.Fatal("rate refusal ended the association")
	}
}

// failingTarget blocks its first write until released, then fails it.
type failingTarget struct {
	writing chan struct{}
	release chan struct{}
	closed  chan struct{}
	once    sync.Once
}

func (c *failingTarget) Read([]byte) (int, error) { <-c.closed; return 0, net.ErrClosed }
func (c *failingTarget) Write([]byte) (int, error) {
	select {
	case c.writing <- struct{}{}:
	default:
	}
	<-c.release
	return 0, errors.New("tunnel failed")
}
func (c *failingTarget) Close() error        { c.once.Do(func() { close(c.closed) }); return nil }
func (c *failingTarget) LocalAddr() net.Addr { return &net.UDPAddr{} }
func (c *failingTarget) RemoteAddr() net.Addr {
	return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9}
}
func (c *failingTarget) SetDeadline(time.Time) error      { return nil }
func (c *failingTarget) SetReadDeadline(time.Time) error  { return nil }
func (c *failingTarget) SetWriteDeadline(time.Time) error { return nil }

// A write error ends the association after its in-flight batch and queue
// return their node budget and pooled buffers. Datagrams being written stay
// charged until the write returns.
func TestUDPIngressWriteErrorReturnsBudget(t *testing.T) {
	const size = 1200
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	rule := &pb.Rule{Protocol: "udp", Targets: []string{"127.0.0.1:9"}}
	r := newRuleRuntime(rule)
	r.dialTimeout = time.Minute
	target := &failingTarget{writing: make(chan struct{}, 1), release: make(chan struct{}), closed: make(chan struct{})}
	r.dialTarget = func(context.Context, string, string) (net.Conn, error) { return target, nil }
	l := &udpListener{rule: rule, runtime: r, conn: conn, ctx: ctx, sessions: map[netip.AddrPort]*udpAssociation{}}
	a := meteredAccount(t, 1<<30)
	e := &Engine{}
	e.wg.Add(1)
	go e.readUDP(l, a, new(atomic.Int64))
	t.Cleanup(func() {
		cancel()
		conn.Close()
		e.wg.Wait()
	})
	client, err := net.DialUDP("udp4", nil, conn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	payload := bytes.Repeat([]byte{1}, size)
	if _, err := client.Write(payload); err != nil {
		t.Fatal(err)
	}
	select {
	case <-target.writing:
	case <-time.After(5 * time.Second):
		t.Fatal("association never wrote")
	}
	const queued = 20
	for range queued {
		if _, err := client.Write(payload); err != nil {
			t.Fatal(err)
		}
	}
	want := int64(queued+1) * udpQueueCharge(size)
	deadline := time.Now().Add(5 * time.Second)
	for e.udpQueued.Load() != want {
		if time.Now().After(deadline) {
			t.Fatalf("charge %d while writing, want %d", e.udpQueued.Load(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(target.release)
	for {
		l.mu.Lock()
		open := len(l.sessions)
		l.mu.Unlock()
		if open == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("association survived its write error")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := e.udpQueued.Load(); got != 0 || len(udpIngressBuffers) != cap(udpIngressBuffers) {
		t.Fatalf("after the write error: charge=%d, available buffers=%d", got, len(udpIngressBuffers))
	}
	if a.disk.Traffic != 0 {
		t.Fatalf("failed write billed %d bytes", a.disk.Traffic)
	}
}

// sequentialReserveUDP is the per-datagram admission that batches replace.
func sequentialReserveUDP(a *Account, n int, rate int64, out *trafficReservation) (*trafficReservation, error) {
	a.mu.Lock()
	if !a.validLocked() {
		a.mu.Unlock()
		return nil, ErrQuota
	}
	if a.limiter.Burst() < n {
		a.limiter.SetBurst(n)
	}
	allowed := a.limiter.AllowN(time.Now(), n)
	a.mu.Unlock()
	if !allowed {
		return nil, errUDPRate
	}
	r, err := a.reserveTraffic(n, rate, out, true)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, ErrQuota
	}
	if r.n != n {
		r.finish(0)
		return nil, ErrQuota
	}
	return r, nil
}

// Batched admission and settlement leave an account exactly as reserving,
// writing and settling each datagram in turn would.
func TestUDPBatchBillingMatchesSequential(t *testing.T) {
	for _, unlimited := range []bool{false, true} {
		t.Run(fmt.Sprintf("unlimited=%v", unlimited), func(t *testing.T) {
			policy := &pb.UserPolicy{Id: 1, Enabled: true, Issued: 300000, MeteringConfigured: true, QuotaUnlimited: unlimited}
			accounts := [2]*Account{}
			for i := range accounts {
				state, err := OpenState(filepath.Join(t.TempDir(), fmt.Sprintf("state%d.db", i)))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { state.Close() })
				accounts[i] = newAccount(1, DiskUser{}, state)
				if err := accounts[i].configure(proto.Clone(policy).(*pb.UserPolicy)); err != nil {
					t.Fatal(err)
				}
			}
			batched, sequential := accounts[0], accounts[1]
			rng := mathrand.New(mathrand.NewPCG(1, 2))
			rates := []int64{0, 1, 5000, 10000, 15000, 25000}
			for round := range 400 {
				n := 1 + rng.IntN(20)
				sizes := make([]int, n)
				for i := range sizes {
					if rng.IntN(5) > 0 {
						sizes[i] = rng.IntN(2500)
					}
				}
				rate := rates[rng.IntN(len(rates))]
				out := make([]trafficReservation, n)
				ok := make([]bool, n)
				batchErr := batched.reserveUDPBatch(sizes, rate, nil, out, ok)
				refOut := make([]trafficReservation, n)
				refOK := make([]bool, n)
				var refErr error
				for i, size := range sizes {
					_, err := sequentialReserveUDP(sequential, size, rate, &refOut[i])
					if errors.Is(err, errUDPRate) {
						continue
					}
					if err != nil {
						refErr = err
						break
					}
					refOK[i] = true
				}
				if (batchErr != nil) != (refErr != nil) {
					t.Fatalf("round %d: batch error %v, sequential error %v", round, batchErr, refErr)
				}
				// A write completes some datagrams, may cut the next one short,
				// and leaves the rest unsent.
				var admitted []int
				for i := range ok {
					if ok[i] != refOK[i] {
						t.Fatalf("round %d: datagram %d admitted %v, sequentially %v", round, i, ok[i], refOK[i])
					}
					if ok[i] {
						admitted = append(admitted, i)
					}
				}
				written := make([]int, n)
				complete := rng.IntN(len(admitted) + 1)
				for j, i := range admitted {
					switch {
					case j < complete:
						written[i] = sizes[i]
					case j == complete && sizes[i] > 0:
						written[i] = rng.IntN(sizes[i])
					}
				}
				batched.finishUDPBatch(out, ok, written)
				for _, i := range admitted {
					refOut[i].finish(written[i])
				}
				if batched.disk != sequential.disk || batched.credit != sequential.credit || batched.weightCredit != sequential.weightCredit || batched.unlimitedCredit != sequential.unlimitedCredit {
					t.Fatalf("round %d: batched %+v credit=%d weight=%d unlimited=%d; sequential %+v credit=%d weight=%d unlimited=%d", round,
						batched.disk, batched.credit, batched.weightCredit, batched.unlimitedCredit,
						sequential.disk, sequential.credit, sequential.weightCredit, sequential.unlimitedCredit)
				}
			}
			if !unlimited && batched.disk.Spent < policy.Issued {
				t.Fatalf("allowance never ran out (spent %d of %d)", batched.disk.Spent, policy.Issued)
			}
		})
	}
}

// The tunnel handshake's buffered reader may already hold the first frames.
func TestFrameBatchReaderDrainsHandshakeReadAhead(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	stream := []byte("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
	for i := range 20 {
		stream = appendFrame(stream, []byte(fmt.Sprintf("frame-%d", i)))
	}
	go client.Write(stream)
	reader := bufio.NewReaderSize(server, 8192)
	response, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if reader.Buffered() == 0 {
		t.Fatal("handshake read no frames ahead")
	}
	r := datagramReader(&framedDatagram{Conn: &bufferedConn{Conn: server, reader: reader}})
	for i := 0; i < 20; {
		batch, err := r.readBatch()
		if err != nil {
			t.Fatalf("after %d frames: %v", i, err)
		}
		for _, p := range batch {
			if want := fmt.Sprintf("frame-%d", i); string(p) != want {
				t.Fatalf("frame %d: %q, want %q", i, p, want)
			}
			i++
		}
	}
}

// slowTarget completes each datagram write after a delay and never replies.
type slowTarget struct {
	delay  time.Duration
	closed chan struct{}
	once   sync.Once
}

func (c *slowTarget) Read([]byte) (int, error) { <-c.closed; return 0, net.ErrClosed }
func (c *slowTarget) Write(p []byte) (int, error) {
	select {
	case <-c.closed:
		return 0, net.ErrClosed
	case <-time.After(c.delay):
		return len(p), nil
	}
}
func (c *slowTarget) Close() error                     { c.once.Do(func() { close(c.closed) }); return nil }
func (c *slowTarget) LocalAddr() net.Addr              { return &net.UDPAddr{} }
func (c *slowTarget) RemoteAddr() net.Addr             { return &net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 9} }
func (c *slowTarget) SetDeadline(time.Time) error      { return nil }
func (c *slowTarget) SetReadDeadline(time.Time) error  { return nil }
func (c *slowTarget) SetWriteDeadline(time.Time) error { return nil }

// A slow but progressing tunnel keeps an ingress association open: each batch
// write can outlast the idle timeout, but its datagrams keep completing. Once
// the client stops, the association still expires.
func TestUDPIngressSlowTunnelIsNotIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rule := &pb.Rule{Protocol: "udp", Targets: []string{"192.0.2.1:9"}, MeteringConfigured: true}
		r := newRuleRuntime(rule)
		r.dialTimeout = time.Second
		target := &slowTarget{delay: 125 * time.Millisecond, closed: make(chan struct{})}
		r.dialTarget = func(context.Context, string, string) (net.Conn, error) { return target, nil }
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		l := &udpListener{rule: rule, runtime: r, ctx: ctx, sessions: map[netip.AddrPort]*udpAssociation{}}
		a := newAccount(1, DiskUser{}, nil)
		if err := a.configure(&pb.UserPolicy{Id: 1, Enabled: true}); err != nil {
			t.Fatal(err)
		}
		e := &Engine{}
		e.node.Store(&pb.NodeConfig{UdpIdleTimeoutSeconds: 10})
		source := netip.MustParseAddrPort("127.0.0.1:4000")
		s := &udpAssociation{listener: l, source: source, queue: make(chan udpIngressPacket, udpIngressQueueDepth)}
		s.ctx, s.cancel = context.WithCancel(ctx)
		if !a.acquire() || !r.open() || !a.addIP("127.0.0.1") || !r.addIP("127.0.0.1") {
			t.Fatal("admission failed")
		}
		l.sessions[source] = s
		e.wg.Add(1)
		go e.runUDP(s, a, new(atomic.Int64))
		// The client sends a datagram every 20 ms, as readUDP queues them.
		stopClient := make(chan struct{})
		go func() {
			for {
				select {
				case <-stopClient:
					return
				case <-time.After(20 * time.Millisecond):
				}
				p := udpIngressPacket{payload: make([]byte, 1350)}
				charge := udpQueueCharge(len(p.payload))
				e.udpQueued.Add(charge)
				l.mu.Lock()
				select {
				case s.queue <- p:
					s.markActive()
				default:
					e.udpQueued.Add(-charge)
				}
				l.mu.Unlock()
			}
		}()
		time.Sleep(2 * time.Minute)
		if s.ctx.Err() != nil {
			t.Fatal("an association with steady traffic was closed as idle")
		}
		close(stopClient)
		// The queue may be holding a full depth of backlog when the client
		// stops; the slow target drains one datagram per write delay before the
		// idle timer can start.
		time.Sleep(time.Duration(udpIngressQueueDepth)*target.delay + 20*time.Second)
		synctest.Wait()
		if s.ctx.Err() == nil {
			t.Fatal("an idle association stayed open")
		}
		e.wg.Wait()
		if got := e.udpQueued.Load(); got != 0 {
			t.Fatalf("queue charge %d left after shutdown", got)
		}
	})
}

// The exit side likewise counts each completed datagram of a slow batch as
// activity.
func TestUDPExitSlowTargetIsNotIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var e Engine
		e.node.Store(&pb.NodeConfig{UdpIdleTimeoutSeconds: 10})
		client, server := net.Pipe()
		defer client.Close()
		target := &slowTarget{delay: 125 * time.Millisecond, closed: make(chan struct{})}
		done := make(chan struct{})
		go func() {
			defer close(done)
			e.relayDatagrams(context.Background(), &framedDatagram{Conn: server}, target, func() bool { return true })
		}()
		stopClient := make(chan struct{})
		go func() {
			frame := appendFrame(nil, make([]byte, 1350))
			for {
				select {
				case <-stopClient:
					return
				case <-time.After(20 * time.Millisecond):
				}
				if _, err := client.Write(frame); err != nil {
					return
				}
			}
		}()
		time.Sleep(2 * time.Minute)
		select {
		case <-done:
			t.Fatal("a relay with steady traffic was closed as idle")
		default:
		}
		close(stopClient)
		// One batch of backlogged datagrams drains at the target's delay each.
		time.Sleep(time.Duration(datagramBatchSize)*target.delay + 20*time.Second)
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("an idle relay stayed open")
		}
	})
}

// Relays use a reader per direction; framed streams are parsed in batches.
func TestDatagramReaderUsesFramesThroughBilling(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	r := datagramReader(&billedConn{Conn: &framedDatagram{Conn: server}})
	if _, ok := r.(*frameBatchReader); !ok {
		t.Fatalf("framed stream reader %T", r)
	}
	go func() {
		var stream []byte
		for _, p := range []string{"one", "two", "three"} {
			stream = appendFrame(stream, []byte(p))
		}
		client.Write(stream)
	}()
	var got []string
	for len(got) < 3 {
		batch, err := r.readBatch()
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range batch {
			got = append(got, string(p))
		}
	}
	if got[0] != "one" || got[1] != "two" || got[2] != "three" {
		t.Fatalf("got %q", got)
	}
	if _, ok := datagramReader(client).(*singleDatagramReader); !ok {
		t.Fatal("unframed stream must keep one datagram per Read")
	}
}
