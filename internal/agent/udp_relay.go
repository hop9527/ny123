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
			// This runs once per datagram, and a clock read traps to the
			// hypervisor on hosts without a fast clock source, so the deadline
			// is renewed off the shared millisecond clock and not per datagram.
			// The refresh interval is half the deadline, so the armed deadline
			// has never expired when a write skips the renewal, and a relay
			// that sat idle renews it before the next write.
			const refresh = 5 * time.Second
			deadlineAt := int64(0)
			write = singleDatagramWriter(func(p []byte) (int, error) {
				if now := wallMillis(); deadlineAt == 0 || now-deadlineAt >= refresh.Milliseconds() {
					if err := dst.SetWriteDeadline(time.Now().Add(2 * refresh)); err != nil {
						return 0, err
					}
					deadlineAt = now
				}
				return dst.Write(p)
			})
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

func writeDatagramWithDeadline(dst net.Conn, p []byte) (int, error) {
	_ = dst.SetWriteDeadline(time.Now().Add(time.Second))
	n, err := dst.Write(p)
	_ = dst.SetWriteDeadline(time.Time{})
	return n, err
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
