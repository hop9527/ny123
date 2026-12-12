package agent

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nekopass/nekopass/internal/ddns"
	"github.com/nekopass/nekopass/internal/iprecovery"
	"github.com/nekopass/nekopass/internal/networkpolicy"
	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/release"
	"github.com/quic-go/quic-go/brutal"
	"golang.org/x/time/rate"
	"google.golang.org/protobuf/proto"
)

type listener struct {
	runtime *ruleRuntime
	rule    *pb.Rule
	ln      net.Listener
	ctx     context.Context
	cancel  context.CancelFunc
}
type Engine struct {
	muxMu       sync.Mutex
	muxCarriers map[string]int
	muxTotal    int

	clientTCPBrutal *clientTCPBrutal
	brutalBudget    *brutal.Budget
	mu              sync.Mutex
	state           *State
	users           map[int64]*Account
	retired         map[string]*Account
	listeners       map[int64]*listener
	tlsInbounds     map[int64]*tlsInboundListener
	udpListeners    map[int64]*udpListener
	udpQueued       atomic.Int64
	udpNonceMu      sync.Mutex
	udpNonces       map[string]time.Time
	// probs keeps scanners from costing a goroutine per connection on the
	// public tunnel port; udpSessions caps new UDP associations per address.
	probes      *probeGuard
	udpSessions *udpSessionGuard
	// tunnelNonces refuses a replay of an accepted proof hello.
	tunnelNonces     *tunnelNonceGuard
	nativeUDP        *nativeUDPListener
	randomUDP        *randomUDPListener
	counters         map[int64]*atomic.Int64
	revision         int64
	syncError        string
	wg               sync.WaitGroup
	ticker           *relayTicker
	closed           bool
	maxConnections   atomic.Int64
	node             atomic.Pointer[pb.NodeConfig]
	targetPolicy     atomic.Pointer[networkpolicy.Policy]
	probe            atomic.Pointer[pb.Probe]
	forwarded        forwardedTraffic
	connections      atomic.Int64
	tunnel           *tunnelListener
	tunnelPolicy     atomic.Pointer[tunnelPolicy]
	egress           *egressManager
	h2               *h2Transport
	h3Listener       *h3Listener
	h2Certificate    atomic.Pointer[tls.Certificate]
	acmeAck          atomic.Int64
	challengeServers map[int32]*http.Server
	ipRecoveryConfig *pb.IPRecoveryConfig
	ipRecoveryCancel context.CancelFunc
	ipRecoveryDone   <-chan struct{}
	ipRecoveryStatus atomic.Pointer[pb.IPRecoveryStatus]
	ipRecoveryAPI    func() iprecovery.API
	ipRecoveryProbe  func(context.Context, string) (bool, error)
	ddnsWake         chan struct{}
	publicIPWake     chan struct{}
	ddnsConfig       *pb.DDNSConfig
	ddnsCancel       context.CancelFunc
	ddnsStatus       atomic.Pointer[pb.DDNSStatus]
	publicIP         atomic.Pointer[pb.PublicIPStatus]
	publicIPCancel   context.CancelFunc
	ddnsClient       func() *ddns.Client
	updateDirectory  string
	updateStatus     *pb.UpdateStatus

	// Inputs of the stored targetPolicy; recompiling replaces the pointer and
	// invalidates every relay session's cached verdict.
	targetPolicyCompiled   bool
	targetPolicyConfigured bool
	targetPolicyCIDRs      []string

	// Values the panel has recorded, by user and by rule, and the number of
	// reports built; see usage_report.go.
	ackedUsage     map[int64]usageSnapshot
	ackedRules     map[int64]int64
	reportSequence uint64
	// When the panel first listed a deleted rule's counter for dropping.
	ruleRemovedAt map[int64]time.Time
	// Machine details sent with every report; set before Run.
	identity agentIdentity
	// Web terminal sessions relayed to the root terminal helper.
	terminals terminalRelays

	// Rule diagnostics: the revision the running configuration came from, and
	// the single-run guard for the panel's Ping requests.
	diagnosticRevision int64
	diagnosticRunning  atomic.Bool
}

var buffers = sync.Pool{New: func() any { b := make([]byte, BufferSize); return &b }}

func NewEngine(s *State, maxConnections int64) (*Engine, error) {
	e := &Engine{state: s, users: map[int64]*Account{}, retired: map[string]*Account{}, listeners: map[int64]*listener{}, counters: map[int64]*atomic.Int64{}}
	e.h2 = newH2Transport()
	e.clientTCPBrutal = newClientTCPBrutal()
	e.brutalBudget = brutal.NewBudget(0)
	e.h2.h3.brutalBudget = e.brutalBudget
	e.h2.randomUDP.brutalBudget = e.brutalBudget
	e.udpListeners = map[int64]*udpListener{}
	e.udpNonces = map[string]time.Time{}
	e.probes = newProbeGuard()
	e.udpSessions = newUDPSessionGuard()
	e.tunnelNonces = newTunnelNonceGuard()
	e.ddnsClient = ddns.NewClient
	e.ipRecoveryAPI = iprecovery.NewClient
	e.ipRecoveryProbe = iprecovery.Ping
	e.ddnsWake = make(chan struct{}, 1)
	e.publicIPWake = make(chan struct{}, 1)
	e.maxConnections.Store(maxConnections)
	e.forwarded.start(time.Now())
	users, err := s.LoadUsers()
	if err != nil {
		return nil, err
	}
	for id, d := range users {
		e.users[id] = newAccount(id, d, s)
	}
	retired, err := s.LoadRetired()
	if err != nil {
		return nil, err
	}
	for key, d := range retired {
		parts := strings.Split(key, ":")
		if len(parts) != 2 {
			return nil, errors.New("invalid retired quota identity")
		}
		id, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil {
			return nil, err
		}
		e.retired[key] = newAccount(id, d, s)
	}
	counts, err := s.LoadRules()
	if err != nil {
		return nil, err
	}
	for id, n := range counts {
		v := &atomic.Int64{}
		v.Store(n)
		e.counters[id] = v
	}
	e.ticker = newRelayTicker()
	e.egress = newEgressManager(e.h2, &e.udpQueued)
	return e, nil
}

var errEngineClosed = errors.New("engine closed")

func (e *Engine) Apply(c *pb.ControlMessage) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return errEngineClosed
	}
	if err := e.apply(c); err != nil {
		// What was already running stays in force. The next report carries the
		// reason, so the panel shows it instead of an endless "pending".
		e.syncError = "apply failed: " + err.Error()
		return err
	}
	return nil
}

// apply runs with e.mu held.
func (e *Engine) apply(c *pb.ControlMessage) error {
	// A revision changes what relays are allowed to do, so each of them
	// re-checks its authorization as soon as it is applied instead of waiting
	// for the slow lane. That is what lets an idle connection poll rarely while
	// a revocation still takes effect immediately.
	defer e.ticker.wake()
	// An Agent too old for the rest of this configuration must still be able
	// to update itself.
	if err := e.configureUpdate(c.Update); err != nil {
		return err
	}
	// A diagnosis belongs to one configuration snapshot; a revision that fails
	// to apply keeps the previous one, so its tasks are refused.
	e.diagnosticRevision = 0
	if err := validateMuxControl(c); err != nil {
		return err
	}
	if err := validateBrutalControl(c); err != nil {
		return err
	}
	if c.Node != nil && (!e.targetPolicyCompiled || e.targetPolicyConfigured != c.Node.SecurityConfigured || !slices.Equal(e.targetPolicyCIDRs, c.Node.TargetDenyCidrs)) {
		policy, err := targetPolicy(c.Node.SecurityConfigured, c.Node.TargetDenyCidrs)
		if err != nil {
			return err
		}
		e.targetPolicy.Store(policy)
		e.targetPolicyCompiled, e.targetPolicyConfigured, e.targetPolicyCIDRs = true, c.Node.SecurityConfigured, slices.Clone(c.Node.TargetDenyCidrs)
	}
	if err := e.restoreState(c); err != nil {
		return err
	}
	for _, ack := range c.AcknowledgedUsage {
		key := epochKey(ack.UserId, ack.QuotaEpoch)
		a := e.retired[key]
		if a == nil {
			continue
		}
		a.mu.Lock()
		ackCharged := ack.ChargedBytes
		if ackCharged == 0 && a.disk.Charged == ack.Traffic {
			ackCharged = ack.Traffic
		}
		matches := a.active.Load() == 0 && a.disk.Spent == ack.Spent && a.disk.Released == ack.Released && a.disk.Traffic == ack.Traffic && a.disk.UnlimitedSpent == ack.UnlimitedSpent && a.disk.Charged == ackCharged
		a.mu.Unlock()
		if matches {
			if err := e.state.DropRetired(key); err != nil {
				return err
			}
			delete(e.retired, key)
		}
	}
	if err := e.state.SaveConfig(c); err != nil {
		return err
	}
	restartListeners := false
	if c.Node != nil {
		old := e.node.Load()
		restartListeners = old != nil && (old.DialTimeoutSeconds != c.Node.DialTimeoutSeconds || old.IdleTimeoutSeconds != c.Node.IdleTimeoutSeconds || !slices.Equal(old.ProxyTrustedCidrs, c.Node.ProxyTrustedCidrs) || old.SecurityConfigured != c.Node.SecurityConfigured)
		e.node.Store(proto.Clone(c.Node).(*pb.NodeConfig))
		if e.clientTCPBrutal != nil {
			e.clientTCPBrutal.update(c.Node)
		}
		e.brutalBudget.SetRate(c.Node.BandwidthUpBps)
		e.maxConnections.Store(c.Node.MaxConnections)
		e.configureIPRecovery(c.Node.IpRecovery)
		e.configureDDNS(c.Node.Ddns)
		e.configurePublicIP(c.Node.ReportPublicIp && (c.Node.Ddns == nil || !c.Node.Ddns.Enabled))
	} else {
		e.configureIPRecovery(nil)
		e.configureDDNS(nil)
		e.configurePublicIP(false)
	}

	var errs []string
	wantedUsers := map[int64]bool{}
	resetUsers := map[int64]bool{}
	for _, p := range c.Users {
		a := e.users[p.Id]
		if a != nil && a.disk.Epoch != p.QuotaEpoch {
			a.mu.Lock()
			if p.QuotaEpoch < a.disk.Epoch {
				// The panel's ledger went back in time, e.g. after a database
				// restore. Keep the newer local state and refuse only this user's
				// traffic until the panel catches up.
				a.hold = true
				a.mu.Unlock()
				errs = append(errs, fmt.Sprintf("user %d: quota epoch regressed", p.Id))
				continue
			}
			a.policy = nil
			a.publishLocked()
			if err := a.persist(); err != nil {
				a.mu.Unlock()
				return err
			}
			e.retired[epochKey(a.id, a.disk.Epoch)] = a
			a.mu.Unlock()
			a = nil
			resetUsers[p.Id] = true
		}
		if a == nil {
			a = newAccount(p.Id, DiskUser{Epoch: p.QuotaEpoch}, e.state)
			if err := e.state.SaveUser(p.Id, a.disk); err != nil {
				return err
			}
			e.users[p.Id] = a
		}
		if err := a.configure(p); err != nil {
			return err
		}
		wantedUsers[p.Id] = true
	}
	for id, a := range e.users {
		if !wantedUsers[id] {
			a.mu.Lock()
			a.policy = nil
			a.publishLocked()
			a.mu.Unlock()
		}
	}
	wanted := map[int64]*pb.Rule{}
	for _, r := range c.Rules {
		if r.TlsInboundId == 0 && (c.Node == nil || !c.Node.TlsInboundOnly) && networkIncludes(r.Protocol, "tcp") && (c.Node == nil && e.maxConnections.Load() > 0 || c.Node != nil && c.Node.Enabled) && r.Enabled && e.users[r.UserId] != nil && e.users[r.UserId].valid() {
			wanted[r.Id] = r
		}
	}
	for id, l := range e.listeners {
		r := wanted[id]
		if restartListeners || resetUsers[l.rule.UserId] || r == nil || !sameRuntimeRule(r, l.rule) {
			l.cancel()
			l.ln.Close()
			delete(e.listeners, id)
		}
	}
	activeGroupRules := make([]*pb.Rule, 0, len(c.Rules))
	for _, r := range c.Rules {
		if a := e.users[r.UserId]; a != nil && a.valid() && (c.Node == nil || c.Node.Enabled) {
			activeGroupRules = append(activeGroupRules, r)
		}
	}
	e.egress.update(activeGroupRules)
	e.h2.Prune(c.Rules)
	if err := e.configureACME(c); err != nil {
		errs = append(errs, "certificate validation port unavailable")
	}
	if err := e.configureTunnel(c); err != nil {
		errs = append(errs, "tunnel: "+err.Error())
	}
	for id, r := range wanted {
		if e.listeners[id] != nil {
			e.listeners[id].runtime.group.Store(r)
			continue
		}
		address := net.JoinHostPort(r.ListenHost, strconv.Itoa(int(r.ListenPort)))
		ln, err := net.Listen("tcp", address)
		if err != nil {
			errs = append(errs, fmt.Sprintf("rule %d: %v", id, err))
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		l := &listener{rule: r, runtime: newRuleRuntime(r), ln: ln, ctx: ctx, cancel: cancel}
		l.runtime.configureNode(e.nodeConfiguration())
		l.runtime.egress = e.egress
		l.runtime.h2 = e.h2
		l.runtime.dialTarget = e.dialTarget
		e.listeners[id] = l
		count := e.ruleCounter(id)
		a := e.users[r.UserId]
		e.wg.Add(1)
		go e.accept(l, a, count)
	}
	errs = append(errs, e.configureTLSInbounds(c, restartListeners)...)
	errs = append(errs, e.configureUDP(c)...)
	if err := e.forgetRuleCounters(c); err != nil {
		return err
	}
	e.syncError = strings.Join(errs, "; ")
	// An error naming one rule or user leaves the rest of the revision applied;
	// the panel marks only what the error names as failed.
	if !slices.ContainsFunc(errs, func(message string) bool { return !scopedSyncError(message) }) {
		e.revision = c.Revision
	}
	e.diagnosticRevision = c.Revision
	return nil
}

// scopedSyncError reports whether an Apply error concerns only the rule or
// user it names ("rule 5: …", "UDP rule 5: …", "TLS rule 5: …", "user 7: …").
func scopedSyncError(message string) bool {
	for _, prefix := range []string{"rule ", "UDP rule ", "TLS rule ", "user "} {
		if rest, ok := strings.CutPrefix(message, prefix); ok {
			digits := 0
			for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
				digits++
			}
			return digits > 0 && strings.HasPrefix(rest[digits:], ":")
		}
	}
	return false
}
func (e *Engine) accept(l *listener, a *Account, count *atomic.Int64) {
	defer e.wg.Done()
	for {
		c, err := l.ln.Accept()
		if err != nil {
			return
		}
		active := e.connections.Add(1)
		if cap := e.maxConnections.Load(); cap > 0 && active > cap {
			e.connections.Add(-1)
			c.Close()
			continue
		}
		if !a.acquire() {
			e.connections.Add(-1)
			c.Close()
			continue
		}
		if !l.runtime.open() {
			a.active.Add(-1)
			e.connections.Add(-1)
			c.Close()
			continue
		}
		e.wg.Add(1)
		go func() {
			defer l.runtime.close()
			defer e.wg.Done()
			defer e.connections.Add(-1)
			defer a.active.Add(-1)
			e.forward(l, c, a, count)
		}()
	}
}
func (e *Engine) forward(l *listener, client net.Conn, a *Account, count *atomic.Int64) {
	defer client.Close()
	trusted := l.rule.ProxyTrustedCidrs
	if node := e.node.Load(); node != nil && node.SecurityConfigured {
		trusted = node.ProxyTrustedCidrs
	}
	effective, addresses, err := readProxy(client, l.rule.ProxyAccept, trusted)
	if err != nil {
		return
	}
	e.forwardPrepared(l, effective, addresses, a, count)
}
func (e *Engine) forwardPrepared(l *listener, client net.Conn, addresses proxyAddresses, a *Account, count *atomic.Int64) {
	// A shared SNI listener must never terminate or wrap the client's TLS session.
	if l.rule.TlsInboundId != 0 && l.rule.OriginTls.GetEnabled() {
		return
	}

	// Activity is stamped from the shared clock: perf on a host without a fast
	// clocksource shows time.Now() as a syscall, and this is updated for every
	// chunk a relay moves.
	activity := &atomic.Int64{}
	activity.Store(wallMillis())
	ctx, cancel := context.WithCancel(context.WithValue(l.ctx, activityKey{}, activity))
	defer cancel()
	defer client.Close()
	ip := addresses.src.Addr().Unmap().String()
	if !a.addIP(ip) {
		return
	}
	defer a.removeIP(ip)
	if !l.runtime.addIP(ip) {
		return
	}
	defer l.runtime.removeIP(ip)
	if e.clientTCPBrutal != nil {
		stopBrutal := e.clientTCPBrutal.register(client)
		defer stopBrutal()
	}
	target, release, address, err := l.runtime.dialRoute(ctx, ip)
	if err != nil {
		return
	}
	defer release()
	rate := connectionRate(target, l.rule)
	defer a.beginMeter(rate)()
	ctx = context.WithValue(ctx, meteringKey{}, rate)
	if err = writeProxy(target, l.rule.ProxySend, addresses, e.node.Load().GetProxyNyanpassCompat()); err != nil {
		target.Close()
		return
	}
	if origin := l.rule.OriginTls; origin != nil && origin.Enabled {
		serverName := origin.ServerName
		if serverName == "" {
			serverName, _, _ = net.SplitHostPort(address)
		}
		tlsCfg := &tls.Config{ServerName: serverName, MinVersion: tls.VersionTLS12, NextProtos: origin.Alpn}
		if len(origin.Alpn) == 0 {
			if secured, ok := client.(*tls.Conn); ok && secured.ConnectionState().NegotiatedProtocol != "" {
				tlsCfg.NextProtos = []string{secured.ConnectionState().NegotiatedProtocol}
			}
		}
		if origin.RootCa != "" {
			roots, e := x509.SystemCertPool()
			if e != nil {
				roots = x509.NewCertPool()
			}
			if !roots.AppendCertsFromPEM([]byte(origin.RootCa)) {
				target.Close()
				return
			}
			tlsCfg.RootCAs = roots
		}
		secured := tls.Client(target, tlsCfg)
		timeout := l.runtime.dialTimeout
		if timeout <= 0 {
			timeout = 8 * time.Second
		}
		handshakeCtx, done := context.WithTimeout(ctx, timeout)
		err = secured.HandshakeContext(handshakeCtx)
		done()
		if err != nil {
			target.Close()
			return
		}
		if inbound, ok := client.(*tls.Conn); ok && inbound.ConnectionState().NegotiatedProtocol != "" && secured.ConnectionState().NegotiatedProtocol != inbound.ConnectionState().NegotiatedProtocol {
			secured.Close()
			return
		}
		target = secured
	}
	defer target.Close()
	activity.Store(wallMillis())
	stopped := make(chan struct{})
	defer close(stopped)
	wake, unsubscribe := e.ticker.subscribe()
	defer unsubscribe()
	go func() {
		// Authorization is re-checked only on a real event: a revision
		// broadcast, the account expiry or the idle timeout. An idle stream
		// therefore costs no timer, no wakeup and no lock.
		check := func() bool {
			if a.billingAllowed(rate) && (l.rule.EgressNodeId != 0 || l.rule.EgressGroupId != 0 || e.targetAllowed(target)) && (l.runtime.idleTimeout <= 0 || wallMillis()-activity.Load() < l.runtime.idleTimeout.Milliseconds()) {
				return true
			}
			cancel()
			return false
		}
		for {
			var timer *time.Timer
			var fire <-chan time.Time
			if wait, ok := relayWait(relayCheckAt(a.expiresAt(), activity.Load(), l.runtime.idleTimeout)); ok {
				timer = time.NewTimer(wait)
				fire = timer.C
			}
			select {
			case <-ctx.Done():
				client.Close()
				target.Close()
				if timer != nil {
					timer.Stop()
				}
				return
			case <-stopped:
				if timer != nil {
					timer.Stop()
				}
				return
			case <-wake:
				check()
			case <-fire:
				check()
			}
			if timer != nil {
				timer.Stop()
			}
			if ctx.Err() != nil {
				return
			}
		}
	}()
	result := make(chan error, 2)
	go func() { result <- copyData(ctx, target, client, a, count, &e.forwarded.upload, l.runtime.limiter) }()
	go func() { result <- copyData(ctx, client, target, a, count, &e.forwarded.download, l.runtime.limiter) }()
	first := <-result
	if first != nil {
		cancel()
		client.Close()
		target.Close()
	} else {
		// Preserve TCP half-close, but don't retain half-closed connections indefinitely.
		_ = client.SetDeadline(time.Now().Add(30 * time.Second))
		_ = target.SetDeadline(time.Now().Add(30 * time.Second))
	}
	<-result
}

type activityKey struct{}

// copyData relays src to dst for a rule, charging a and adding what it
// writes to the rule's count and to forwarded, the Agent's counter for this
// direction.
func copyData(ctx context.Context, dst, src net.Conn, a *Account, count, forwarded *atomic.Int64, limits ...*rate.Limiter) error {
	activity, _ := ctx.Value(activityKey{}).(*atomic.Int64)
	rate, ok := ctx.Value(meteringKey{}).(int64)
	if !ok {
		rate = 10000
	}
	// Arming a runtime timer for every few chunks is measurable at line rate,
	// and on a host without a fast clock source time.Now() is a syscall: this
	// one reads the clock 35 us per call. Refreshing only when the armed
	// deadline is older than writeDeadlineRefresh still bounds a stalled write
	// by the same 30 seconds, and it also renews the deadline of a connection
	// that sat idle, which a chunk counter could not: an expired deadline
	// would fail the first write after any pause longer than the timeout.
	const writeDeadlineRefresh = 5 * time.Second
	deadlineAt := int64(0)
	send := func(n int, write func(int) (int, error)) error {
		if activity != nil {
			activity.Store(wallMillis())
		}
		for remaining := n; remaining > 0; {
			// A splice read may exceed the minimum account or rule burst.
			reservation, err := a.takeTraffic(ctx, min(remaining, BufferSize), rate, new(trafficReservation))
			if err != nil {
				return err
			}
			size := reservation.n
			if err = a.waitTraffic(ctx, size); err != nil {
				reservation.finish(0)
				return err
			}
			for _, limiter := range limits {
				if limiter != nil {
					if err = limiter.WaitN(ctx, size); err != nil {
						reservation.finish(0)
						return err
					}
				}
			}
			if now := wallMillis(); deadlineAt == 0 || now-deadlineAt >= writeDeadlineRefresh.Milliseconds() {
				_ = dst.SetWriteDeadline(time.Now().Add(30 * time.Second))
				deadlineAt = now
			}
			written, err := write(size)
			reservation.finish(written)
			count.Add(int64(written))
			forwarded.Add(int64(written))
			remaining -= written
			if err != nil {
				return err
			}
			if written != size {
				return io.ErrShortWrite
			}
		}
		return nil
	}
	if activity != nil {
		if handled, err := spliceStream(dst, src, send); handled {
			if err == nil {
				closeForwardWrite(dst)
			}
			return err
		}
	}
	holder := buffers.Get().(*[]byte)
	defer buffers.Put(holder)
	buf := *holder
	offset := 0
	write := func(size int) (int, error) {
		written, err := dst.Write(buf[offset : offset+size])
		offset += written
		return written, err
	}
	for {
		if activity == nil {
			_ = src.SetReadDeadline(time.Now().Add(5 * time.Minute))
		}
		n, readErr := src.Read(buf)
		if n > 0 {
			offset = 0
			if err := send(n, write); err != nil {
				return err
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				closeForwardWrite(dst)
				return nil
			}
			return readErr
		}
	}
}

func closeForwardWrite(dst net.Conn) {
	if tcp, ok := dst.(interface{ CloseWrite() error }); ok {
		_ = dst.SetWriteDeadline(time.Now().Add(5 * time.Second))
		_ = tcp.CloseWrite()
	}
}
func (e *Engine) Report() (*pb.AgentMessage, error) { return e.reportUsage(true) }

// reportUsage checkpoints usage and builds the next report. releaseIdle lets idle
// finite accounts hand their unused allowance back; pass it only while the
// panel is answering, because a released allowance can only be issued again by
// the panel.
func (e *Engine) reportUsage(releaseIdle bool) (*pb.AgentMessage, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, a := range e.users {
		a.mu.Lock()
		defer a.mu.Unlock()
	}
	for _, a := range e.retired {
		a.mu.Lock()
		defer a.mu.Unlock()
	}
	r := &pb.AgentMessage{ProtocolVersion: pb.CurrentVersion, AgentVersion: release.Version, UpdateSupported: e.updateDirectory != "", UpdateStatus: e.readUpdateStatus(), AcmeAck: e.acmeAck.Load(), Probe: e.probe.Load(), InstanceId: e.state.Instance, AppliedRevision: e.revision, Error: e.syncError, ActiveConnections: e.connections.Load(), DdnsStatus: e.ddnsStatus.Load(), PublicIp: e.publicIP.Load(), IpRecoveryStatus: e.ipRecoveryStatus.Load()}
	e.fillIdentity(r)
	pending, err := e.state.RestorePending()
	if err != nil {
		return nil, err
	}
	if pending {
		r.RestoreState = true
		r.AppliedRevision = 0
		r.ActiveConnections = 0
		return r, nil
	}
	selection := e.selectReport()
	users := map[int64]DiskUser{}
	for _, a := range e.users {
		u, wanted, err := a.report(releaseIdle)
		if err != nil {
			return nil, err
		}
		if (a.disk.Issued > 0 || u.Spent > 0 || u.Traffic > 0 || u.Released > 0 || u.UnlimitedSpent > 0) && selection.usage(u, wanted) {
			r.Usage = append(r.Usage, u)
		}
		users[a.id] = a.disk
		if wanted {
			r.RequestUsers = append(r.RequestUsers, a.id)
		}
	}
	retired := map[string]DiskUser{}
	for key, a := range e.retired {
		u, _, err := a.report(releaseIdle)
		if err != nil {
			return nil, err
		}
		r.Usage = append(r.Usage, u)
		retired[key] = a.disk
	}
	values := map[int64]int64{}
	for id, v := range e.counters {
		traffic := v.Load()
		values[id] = traffic
		if selection.rule(id, traffic) {
			r.RuleUsage = append(r.RuleUsage, &pb.RuleUsage{RuleId: id, Traffic: traffic})
		}
	}
	if err := e.state.checkpoint(users, values, retired); err != nil {
		for _, a := range e.users {
			a.failLocked(err)
		}
		return nil, err
	}
	return r, nil
}
func (e *Engine) Close() {
	e.mu.Lock()
	e.closed = true
	if e.ipRecoveryCancel != nil {
		e.ipRecoveryCancel()
		e.ipRecoveryCancel = nil
	}
	if e.publicIPCancel != nil {
		e.publicIPCancel()
		e.publicIPCancel = nil
	}
	if e.ddnsCancel != nil {
		e.ddnsCancel()
		e.ddnsCancel = nil
	}
	if e.tunnel != nil {
		e.tunnel.cancel()
		e.tunnel.ln.Close()
		e.tunnel = nil
	}
	if e.h3Listener != nil {
		e.h3Listener.Close()
		e.h3Listener = nil
	}
	if e.randomUDP != nil {
		e.randomUDP.Close()
		e.randomUDP = nil
	}
	if e.nativeUDP != nil {
		e.nativeUDP.cancel()
		e.nativeUDP.conn.Close()
		e.nativeUDP = nil
	}
	for _, l := range e.listeners {
		l.cancel()
		l.ln.Close()
	}
	for _, l := range e.tlsInbounds {
		l.cancel()
		l.ln.Close()
		for _, route := range l.snapshot.Load().routes {
			route.l.cancel()
		}
	}
	for _, l := range e.udpListeners {
		l.cancel()
		l.conn.Close()
	}
	e.mu.Unlock()
	e.egress.close()
	e.h2.Close()
	for _, server := range e.challengeServers {
		server.Close()
	}
	e.wg.Wait()
	e.ticker.stop()
	// Keep idle allowance: the next start may find the panel unreachable.
	if _, err := e.reportUsage(false); err != nil {
		slog.Error("final usage checkpoint", "error", err)
	}
}
