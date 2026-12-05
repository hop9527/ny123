package agent

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"sync/atomic"
	"time"
)

// A relay never meters at the exit: the ingress charges each payload once.
// Every batch of datagrams is authorized before it is written.
func (e *Engine) relayDatagrams(ctx context.Context, peer, target net.Conn, allowed func() bool) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { peer.Close(); target.Close() })
	defer stop()
	start := time.Now()
	// Writers raise this flag as datagrams complete; the ticker timestamps it.
	var active atomic.Bool
	finished := make(chan struct{}, 2)
	copyPackets := func(dst, src net.Conn, forwarded *atomic.Int64) {
		defer func() { cancel(); finished <- struct{}{} }()
		read := datagramReader(src)
		write := datagramBatchWriterFor(dst)
		if write == nil {
			write = deadlineDatagramWriter(dst, 10*time.Second)
		}
		var policy targetPolicyCache
		for {
			datagrams, err := read.readBatch()
			if err != nil || ctx.Err() != nil || !allowed() || !policy.check(e, target) {
				return
			}
			complete, _, err := write.writeBatch(datagrams, &active)
			forwarded.Add(datagramBytes(datagrams, complete))
			if err != nil {
				return
			}
		}
	}
	go copyPackets(target, peer, &e.forwarded.upload)
	go copyPackets(peer, target, &e.forwarded.download)
	timeout := 60 * time.Second
	if cfg := e.node.Load(); cfg != nil && cfg.UdpIdleTimeoutSeconds > 0 {
		timeout = time.Duration(cfg.UdpIdleTimeoutSeconds) * time.Second
	}
	// One tick a second: datagram streams are short-lived and few next to TCP
	// relays, and the tick is what notices an authorization that expires while
	// the stream is silent, which no revision broadcast announces.
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	lastActive, previous := start, start
	for {
		select {
		case <-ctx.Done():
			peer.Close()
			target.Close()
			<-finished
			<-finished
			return
		case now := <-tick.C:
			// This goroutine only checks ticks, so tick times are current. A
			// write flagged now happened after the previous tick.
			if active.Swap(false) {
				lastActive = previous
			}
			previous = now
			if now.Sub(lastActive) > timeout || !allowed() || !e.targetAllowed(target) {
				cancel()
			}
		}
	}
}

// deadlineDatagramWriter writes datagrams one at a time to a destination that
// has no batch writer, such as a TLS or padded tunnel. The write deadline is
// renewed off the shared millisecond clock rather than per datagram: on a host
// without a fast clock source every time.Now() traps to the hypervisor, and
// this runs once per datagram. The refresh interval is half the deadline, so
// the armed deadline has never expired when a write skips the renewal.
func deadlineDatagramWriter(dst net.Conn, timeout time.Duration) datagramBatchWriter {
	refresh := max(timeout/2, time.Millisecond).Milliseconds()
	armAt := int64(0)
	return singleDatagramWriter(func(p []byte) (int, error) {
		if now := wallMillis(); armAt == 0 || now-armAt >= refresh {
			if err := dst.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
				return 0, err
			}
			armAt = now
		}
		return dst.Write(p)
	})
}

type httpDatagramConn struct {
	r      io.ReadCloser
	w      io.Writer
	flush  func() error
	cancel context.CancelFunc
}

func (c *httpDatagramConn) Read(p []byte) (int, error) { return c.r.Read(p) }
func (c *httpDatagramConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	var head [4]byte
	binary.BigEndian.PutUint32(head[:], uint32(len(p)))
	if _, err := c.w.Write(head[:]); err != nil {
		return 0, err
	}
	n, err := c.w.Write(p)
	if err == nil {
		err = c.flush()
	}
	return n, err
}
func (c *httpDatagramConn) Close() error                     { c.cancel(); return c.r.Close() }
func (c *httpDatagramConn) LocalAddr() net.Addr              { return datagramAddr("HTTP/2") }
func (c *httpDatagramConn) RemoteAddr() net.Addr             { return datagramAddr("HTTP/2") }
func (c *httpDatagramConn) SetDeadline(time.Time) error      { return nil }
func (c *httpDatagramConn) SetReadDeadline(time.Time) error  { return nil }
func (c *httpDatagramConn) SetWriteDeadline(time.Time) error { return nil }

type datagramAddr string

func (a datagramAddr) Network() string { return "udp" }
func (a datagramAddr) String() string  { return string(a) }
