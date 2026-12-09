package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

const maxDatagram = 65535
const maxQueuedUDPBytes = 32 << 20

// Allow one association to absorb a short ingress burst while its writer is
// busy. All queued packets still draw from the engine's shared 32 MiB budget.
// Each association allocates channel slots; payload storage is acquired on use.
//
// A QUIC peer (Hysteria2, HTTP/3) sends in bursts of dozens of datagrams, and
// treats a dropped one as loss: a 32-slot queue silently dropped those bursts
// whenever the writer was between batches. The depth now covers a burst plus a
// full writer batch, so an application-level drop only happens when the shared
// byte budget is exhausted. Slots cost a slice header each; payload memory is
// still bounded by maxQueuedUDPBytes.
const udpIngressQueueDepth = 256

// How many datagrams pass between lock-free authorization checks on the
// ingress read loop.
const udpServingCheck = 64

// Account for the queue entry and slice header even when a datagram has no
// payload. Otherwise empty datagrams bypass the shared memory budget.
const minQueuedUDPItemBytes = 64

func udpQueueCharge(n int) int64 { return int64(max(n, minQueuedUDPItemBytes)) }

// Each queued packet needs private storage until its write completes. Bound
// reusable storage across all listeners, including buffers currently in use.
const udpIngressBufferSize = 2048

// The pool must cover the datagrams in flight across every association. With
// 64 buffers, every packet above that fell back to a fresh allocation on the
// hot path, and the garbage it produced showed up as GC time instead of
// forwarding. 4096 buffers are 8 MiB, small next to the 32 MiB datagram budget.
const udpIngressPoolSize = 4096

var udpIngressBuffers = func() chan []byte {
	buffers := make(chan []byte, udpIngressPoolSize)
	for range cap(buffers) {
		buffers <- make([]byte, udpIngressBufferSize)
	}
	return buffers
}()

type udpIngressPacket struct {
	payload []byte
	pooled  bool
}

func copyUDPIngressPacket(src []byte) udpIngressPacket {
	if len(src) > 0 && len(src) <= udpIngressBufferSize {
		select {
		case buf := <-udpIngressBuffers:
			copy(buf, src)
			return udpIngressPacket{payload: buf[:len(src)], pooled: true}
		default:
		}
	}
	return udpIngressPacket{payload: append([]byte{}, src...)}
}

func (p udpIngressPacket) release() {
	if p.pooled {
		udpIngressBuffers <- p.payload[:udpIngressBufferSize]
	}
}

var errUDPRate = errors.New("UDP packet rate limited")

func networkIncludes(protocol, network string) bool {
	if protocol == "" {
		protocol = "tcp"
	}
	return protocol == network || protocol == "tcp_udp"
}

type udpListener struct {
	rule     *pb.Rule
	runtime  *ruleRuntime
	conn     *net.UDPConn
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	sessions map[netip.AddrPort]*udpAssociation
}
type udpAssociation struct {
	rate     int64
	listener *udpListener
	source   netip.AddrPort
	queue    chan udpIngressPacket
	ctx      context.Context
	cancel   context.CancelFunc
	// Set by each datagram queued or delivered. The association's ticker
	// clears it and times idleness, so datagrams never read the clock.
	active atomic.Bool
}

func (s *udpAssociation) markActive() {
	if !s.active.Load() {
		s.active.Store(true)
	}
}

func (a *Account) takeDatagram(n int) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if n < 0 || n > maxDatagram || !a.validLocked() {
		return ErrQuota
	}
	a.wanted = time.Now()
	if !a.policy.QuotaUnlimited && a.credit+(a.disk.Issued-a.disk.Spent-a.disk.Released) < int64(max(1, n)) {
		return ErrQuota
	}
	if a.limiter.Burst() < n {
		a.limiter.SetBurst(n)
	}
	if !a.limiter.AllowN(time.Now(), n) {
		return errUDPRate
	}
	if a.policy.QuotaUnlimited {
		if a.unlimitedCredit < int64(n) {
			block := min(int64(ReservationBlock), int64(^uint64(0)>>1)-a.disk.Spent-a.disk.UnlimitedSpent)
			if block < int64(n)-a.unlimitedCredit {
				return ErrQuota
			}
			a.disk.UnlimitedSpent += block
			if err := a.persist(); err != nil {
				return err
			}
			a.unlimitedCredit += block
		}
		a.unlimitedCredit -= int64(n)
		return nil
	}
	if a.credit < int64(n) {
		block := min(int64(ReservationBlock), a.disk.Issued-a.disk.Spent-a.disk.Released)
		if block < int64(n)-a.credit {
			return ErrQuota
		}
		a.disk.Spent += block
		if err := a.persist(); err != nil {
			return err
		}
		a.credit += block
	}
	a.credit -= int64(n)
	return nil
}

func (e *Engine) configureUDP(c *pb.ControlMessage) []string {
	wanted := map[int64]*pb.Rule{}
	for _, r := range c.Rules {
		a := e.users[r.UserId]
		if networkIncludes(r.Protocol, "udp") && r.Enabled && a != nil && a.valid() && (c.Node == nil && e.maxConnections.Load() > 0 || c.Node != nil && c.Node.Enabled) {
			wanted[r.Id] = r
		}
	}
	for id, l := range e.udpListeners {
		if wanted[id] == nil || !sameRuntimeRule(l.rule, wanted[id]) {
			l.cancel()
			l.conn.Close()
			delete(e.udpListeners, id)
		}
	}
	var failures []string
	for id, r := range wanted {
		if e.udpListeners[id] != nil {
			e.udpListeners[id].runtime.group.Store(r)
			continue
		}
		addr, err := net.ResolveUDPAddr("udp", net.JoinHostPort(r.ListenHost, strconv.Itoa(int(r.ListenPort))))
		if err != nil {
			failures = append(failures, fmt.Sprintf("UDP rule %d: %v", id, err))
			continue
		}
		conn, err := net.ListenUDP("udp", addr)
		if err != nil {
			failures = append(failures, fmt.Sprintf("UDP rule %d: %v", id, err))
			continue
		}
		setUDPBuffers(conn, udpSharedBuffer)
		ctx, cancel := context.WithCancel(context.Background())
		l := &udpListener{rule: r, runtime: newRuleRuntime(r), conn: conn, ctx: ctx, cancel: cancel, sessions: map[netip.AddrPort]*udpAssociation{}}
		l.runtime.configureNode(e.nodeConfiguration())
		l.runtime.dialTarget = e.dialTarget
		l.runtime.egress = e.egress
		l.runtime.h2 = e.h2
		e.udpListeners[id] = l
		counter := e.ruleCounter(id)
		e.wg.Add(1)
		go e.readUDP(l, e.users[r.UserId], counter)
	}
	return failures
}

func (e *Engine) readUDP(l *udpListener, a *Account, count *atomic.Int64) {
	defer e.wg.Done()
	defer func() {
		l.mu.Lock()
		for _, s := range l.sessions {
			s.cancel()
		}
		l.mu.Unlock()
	}()
	buffer := make([]byte, maxDatagram)
	// The lock-free authorization snapshot replaces a per-datagram account
	// lock: that mutex was contended with the quota accounting of every
	// association actually moving bytes. It is re-read every udpServingCheck
	// packets, so a disabled or expired account loses at most a few dozen
	// datagrams before the connection check ends its associations.
	serving, seen := a.serving(), 0
	for {
		n, source, err := l.conn.ReadFromUDPAddrPort(buffer)
		if err != nil {
			return
		}
		if seen++; seen >= udpServingCheck || !serving {
			serving, seen = a.serving(), 0
		}
		if !serving {
			continue
		}
		source = netip.AddrPortFrom(source.Addr().Unmap(), source.Port())
		l.mu.Lock()
		session := l.sessions[source]
		if session == nil && len(l.sessions) < 65536 {
			// A scan or a spoofed source burst must not turn every port into a
			// session with an exit dial behind it.
			if e.udpSessions != nil && !e.udpSessions.allow(source.Addr().Unmap().String()) {
				l.mu.Unlock()
				continue
			}
			active := e.connections.Add(1)
			if cap := e.maxConnections.Load(); cap > 0 && active > cap {
				e.connections.Add(-1)
				l.mu.Unlock()
				continue
			}
			ip := source.Addr().String()
			if !a.acquire() {
				e.connections.Add(-1)
				l.mu.Unlock()
				continue
			}
			if !l.runtime.open() {
				a.active.Add(-1)
				e.connections.Add(-1)
				l.mu.Unlock()
				continue
			}
			if !a.addIP(ip) {
				l.runtime.close()
				a.active.Add(-1)
				e.connections.Add(-1)
				l.mu.Unlock()
				continue
			}
			if !l.runtime.addIP(ip) {
				a.removeIP(ip)
				l.runtime.close()
				a.active.Add(-1)
				e.connections.Add(-1)
				l.mu.Unlock()
				continue
			}
			ctx, cancel := context.WithCancel(l.ctx)
			session = &udpAssociation{listener: l, source: source, queue: make(chan udpIngressPacket, udpIngressQueueDepth), ctx: ctx, cancel: cancel}
			l.sessions[source] = session
			e.wg.Add(1)
			go e.runUDP(session, a, count)
		}
		if session != nil {
			charge := udpQueueCharge(n)
			if e.udpQueued.Add(charge) <= maxQueuedUDPBytes {
				packet := copyUDPIngressPacket(buffer[:n])
				select {
				case session.queue <- packet:
					session.markActive()
				default:
					packet.release()
					e.udpQueued.Add(-charge)
				}
			} else {
				e.udpQueued.Add(-charge)
			}
		}
		l.mu.Unlock()
	}
}

func (r *ruleRuntime) dialDatagram(ctx context.Context, clientIP string, queued *atomic.Int64) (net.Conn, func(), error) {
	tried := map[int]bool{}
	for len(tried) < len(r.targets) {
		i := r.selectTarget(clientIP, tried)
		tried[i] = true
		dialCtx, cancel := context.WithTimeout(ctx, r.dialTimeout)
		var conn net.Conn
		var err error
		var releaseExit func()
		if r.policy.EgressGroupId != 0 {
			conn, releaseExit, err = r.egress.dial(dialCtx, ctx, r.group.Load(), clientIP, r.targets[i], true)
		} else if r.policy.EgressNodeId == 0 {
			conn, err = r.dialTarget(dialCtx, "udp", r.targets[i])
		} else {
			conn, err = dialDatagramTunnel(dialCtx, ctx, r.policy, r.targets[i], r.h2, queued)
		}
		cancel()
		if err == nil {
			if r.policy.EgressGroupId == 0 {
				conn = &billedConn{Conn: conn, rate: ruleRate(r.policy)}
			}
			return conn, func() {
				if releaseExit != nil {
					releaseExit()
				}
				r.releaseTarget(i)
			}, nil
		}
		r.releaseTarget(i)
	}
	return nil, nil, errors.New("UDP target unavailable")
}

func (e *Engine) runUDP(s *udpAssociation, a *Account, count *atomic.Int64) {
	l := s.listener
	defer e.wg.Done()
	defer func() {
		s.cancel()
		l.mu.Lock()
		delete(l.sessions, s.source)
		for {
			select {
			case p := <-s.queue:
				e.udpQueued.Add(-udpQueueCharge(len(p.payload)))
				p.release()
			default:
				l.mu.Unlock()
				a.removeIP(s.source.Addr().String())
				l.runtime.removeIP(s.source.Addr().String())
				l.runtime.close()
				a.active.Add(-1)
				e.connections.Add(-1)
				return
			}
		}
	}()
	target, release, err := l.runtime.dialDatagram(s.ctx, s.source.Addr().String(), &e.udpQueued)
	if err != nil {
		return
	}
	defer release()
	s.rate = connectionRate(target, l.rule)
	defer a.beginMeter(s.rate)()
	defer target.Close()
	stop := context.AfterFunc(s.ctx, func() { target.Close() })
	defer stop()
	timeout := 60 * time.Second
	if cfg := e.node.Load(); cfg != nil && cfg.UdpIdleTimeoutSeconds > 0 {
		timeout = time.Duration(cfg.UdpIdleTimeoutSeconds) * time.Second
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer s.cancel()
		read := datagramReader(target)
		write := replyWriter(l.conn, s.source)
		var batch udpBillingBatch
		for {
			datagrams, err := read.readBatch()
			if err != nil {
				return
			}
			delivered, err := batch.send(s, a, datagrams, write)
			count.Add(delivered)
			e.forwarded.download.Add(delivered)
			if err != nil {
				return
			}
		}
	}()
	defer func() { s.cancel(); target.Close(); <-done }()
	write := datagramBatchWriterFor(datagramStream(target))
	if write == nil {
		write = deadlineDatagramWriter(target, 10*time.Second)
	}
	var batch udpBillingBatch
	queued := make([]udpIngressPacket, 0, datagramBatchSize)
	payloads := make([][]byte, 0, datagramBatchSize)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	// Datagrams queued while the target was dialed have set the flag.
	lastActive := time.Now()
	previous := lastActive
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
			// A long write delays this tick, so read the clock instead of using
			// the tick's scheduled time. Activity flagged since the previous
			// check is credited to that check, or to one period ago if the
			// check is late, so a long write never makes the association idle.
			now := time.Now()
			if s.active.Swap(false) {
				lastActive = previous
				if recent := now.Add(-time.Second); recent.After(lastActive) {
					lastActive = recent
				}
			}
			previous = now
			if !a.billingAllowed(s.rate) || now.Sub(lastActive) > timeout || l.rule.EgressNodeId == 0 && l.rule.EgressGroupId == 0 && !e.targetAllowed(target) {
				return
			}
		case p := <-s.queue:
			// Whatever else is already queued goes out in the same write.
			queued = append(queued[:0], p)
		drain:
			for len(queued) < cap(queued) {
				select {
				case p := <-s.queue:
					queued = append(queued, p)
				default:
					break drain
				}
			}
			payloads = payloads[:0]
			for _, p := range queued {
				payloads = append(payloads, p.payload)
			}
			delivered, err := batch.send(s, a, payloads, write)
			count.Add(delivered)
			e.forwarded.upload.Add(delivered)
			clear(payloads)
			// Queued datagrams count against the node budget until written.
			charge := int64(0)
			for i := range queued {
				charge += udpQueueCharge(len(queued[i].payload))
				queued[i].release()
				queued[i] = udpIngressPacket{}
			}
			e.udpQueued.Add(-charge)
			if err != nil {
				return
			}
		}
	}
}

// udpBillingBatch authorizes, sends and settles a batch of datagrams with the
// per-datagram outcomes of reserving, writing and finishing each in turn.
type udpBillingBatch struct {
	sizes        []int
	reservations []trafficReservation
	ok           []bool
	written      []int
	sendable     [][]byte
	index        []int // sendable position -> datagram position
}

// send writes the datagrams the account and rule admit, in order. It returns
// the payload bytes of datagrams delivered completely and the write error. A
// refusal that ends the association still sends the datagrams admitted before
// it, as datagram-by-datagram forwarding would have.
func (b *udpBillingBatch) send(s *udpAssociation, a *Account, datagrams [][]byte, w datagramBatchWriter) (int64, error) {
	if s.ctx.Err() != nil {
		return 0, nil
	}
	n := len(datagrams)
	if cap(b.sizes) < n {
		b.sizes = make([]int, n)
		b.reservations = make([]trafficReservation, n)
		b.ok = make([]bool, n)
		b.written = make([]int, n)
		b.sendable = make([][]byte, 0, n)
		b.index = make([]int, 0, n)
	}
	b.sizes, b.reservations, b.ok, b.written = b.sizes[:n], b.reservations[:n], b.ok[:n], b.written[:n]
	for i, p := range datagrams {
		b.sizes[i] = len(p)
	}
	refused := a.reserveUDPBatch(b.sizes, s.rate, s.listener.runtime.limiter, b.reservations, b.ok)
	if refused != nil {
		defer s.cancel()
	}
	b.sendable, b.index = b.sendable[:0], b.index[:0]
	for i, p := range datagrams {
		b.written[i] = 0
		if b.ok[i] {
			b.sendable = append(b.sendable, p)
			b.index = append(b.index, i)
		}
	}
	if len(b.sendable) == 0 {
		return 0, nil
	}
	complete, partial, err := w.writeBatch(b.sendable, &s.active)
	var delivered int64
	for j, i := range b.index {
		switch {
		case j < complete:
			b.written[i] = b.sizes[i]
			delivered += int64(b.sizes[i])
		case j == complete && err != nil:
			b.written[i] = partial
		}
	}
	a.finishUDPBatch(b.reservations, b.ok, b.written)
	clear(b.sendable)
	return delivered, err
}
