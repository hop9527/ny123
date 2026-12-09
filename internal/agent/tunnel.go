package agent

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nekopass/nekopass/internal/padding"
	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/tunnel"
	"google.golang.org/protobuf/proto"
)

var tunnelMagic = [4]byte{'N', 'P', 'T', 1}

type tunnelListener struct {
	ln     net.Listener
	cancel context.CancelFunc
	config *pb.ControlMessage
}
type tunnelPolicy struct {
	congestion   map[int64]*pb.TunnelCongestion
	nativeRoutes map[[16]byte]nativeLink
	links        map[int64]string
	rules        map[ingressRule]*pb.EgressRule
	dialTimeout  time.Duration
}

type ingressRule struct{ ingress, rule int64 }

func tunnelRuleAllowed(policy *tunnelPolicy, ruleID, ingress, userID, epoch int64, target string) bool {
	if policy == nil {
		return false
	}
	allowed := policy.rules[ingressRule{ingress, ruleID}]
	if allowed == nil || allowed.IngressNodeId != ingress || allowed.UserId != userID || allowed.QuotaEpoch != epoch || allowed.ExpiresUnix != 0 && wallSeconds() >= allowed.ExpiresUnix {
		return false
	}
	if target == tunnelHealthTarget {
		return true
	}
	for _, address := range allowed.Targets {
		if address == target {
			return true
		}
	}
	return false
}

func (e *Engine) plainTunnelAllowed(ruleID, ingress, userID, epoch int64, target, key string) bool {
	node := e.node.Load()
	policy := e.tunnelPolicy.Load()
	return node != nil && node.Enabled && node.TunnelExitEnabled && tunnel.Raw(node.TunnelProtocol) && policy != nil && policy.links[ingress] == key && tunnelRuleAllowed(policy, ruleID, ingress, userID, epoch, target)
}

// Each connection carries one framed request and one response before raw TCP
// bytes are relayed. The separate policy structs leave room for later protocols.
func writeTunnelHello(conn net.Conn, rule *pb.Rule, target string) error {
	if len(rule.TunnelToken) != 64 || len(target) == 0 || len(target) > 512 {
		return errors.New("invalid tunnel configuration")
	}
	var header [4 + 8 + 8 + 64 + 2]byte
	copy(header[:4], tunnelMagic[:])
	binary.BigEndian.PutUint64(header[4:12], uint64(rule.IngressNodeId))
	binary.BigEndian.PutUint64(header[12:20], uint64(rule.Id))
	copy(header[20:84], rule.TunnelToken)
	binary.BigEndian.PutUint16(header[84:86], uint16(len(target)))
	if _, e := conn.Write(header[:]); e != nil {
		return e
	}
	_, e := io.WriteString(conn, target)
	return e
}

func dialTunnel(ctx context.Context, rule *pb.Rule, target string) (net.Conn, error) {
	if !tunnel.Raw(rule.TunnelProtocol) {
		return nil, errors.New("unsupported tunnel protocol")
	}
	if rule.TunnelHost == "" || rule.TunnelPort < 1 {
		return nil, errors.New("tunnel destination unavailable")
	}
	d := net.Dialer{Timeout: 2 * time.Second, KeepAlive: 30 * time.Second}
	conn, e := d.DialContext(ctx, "tcp", net.JoinHostPort(rule.TunnelHost, strconv.Itoa(int(rule.TunnelPort))))
	if e != nil {
		return nil, e
	}
	if tunnel.TLS(rule.TunnelProtocol) {
		if rule.Tls == nil || rule.Tls.ServerName == "" {
			conn.Close()
			return nil, errors.New("TLS configuration unavailable")
		}
		roots, err := x509.SystemCertPool()
		if err != nil {
			roots = x509.NewCertPool()
		}
		if rule.Tls.RootCa != "" && !roots.AppendCertsFromPEM([]byte(rule.Tls.RootCa)) {
			conn.Close()
			return nil, errors.New("invalid TLS trust certificate")
		}
		conn, _, e = dialTunnelTLSProtocol(ctx, conn, rule.Tls, roots, false)
		if e != nil {
			return nil, e
		}
	}
	if tunnel.Random(rule.TunnelProtocol) {
		conn, e = dialRandom(ctx, conn, rule)
		if e != nil {
			return nil, e
		}
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	scheme, err := rulePadding(rule)
	if err != nil {
		conn.Close()
		return nil, err
	}
	switch {
	case rule.TunnelProofV2 && scheme != nil:
		e = writeProofHello(conn, rule, target, true, scheme)
	case rule.TunnelProofV2:
		e = writeProofHello(conn, rule, target, false, nil)
	case scheme != nil:
		e = writePaddedHello(conn, rule, target, scheme)
	default:
		e = writeTunnelHello(conn, rule, target)
	}
	if e != nil {
		conn.Close()
		return nil, e
	}
	if scheme != nil {
		conn = padding.NewConn(conn, scheme)
	}
	var reply [1]byte
	if _, e = io.ReadFull(conn, reply[:]); e != nil {
		conn.Close()
		return nil, e
	}
	if reply[0] != 0 {
		conn.Close()
		if reply[0] == 2 {
			return nil, errTunnelTarget
		}
		return nil, fmt.Errorf("tunnel exit rejected target or connection: %d", reply[0])
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

func policyOf(c *pb.ControlMessage) *tunnelPolicy {
	p := &tunnelPolicy{links: map[int64]string{}, rules: map[ingressRule]*pb.EgressRule{}, dialTimeout: 8 * time.Second}
	p.nativeRoutes = map[[16]byte]nativeLink{}
	p.congestion = map[int64]*pb.TunnelCongestion{}
	if c.Node != nil && c.Node.DialTimeoutSeconds > 0 {
		p.dialTimeout = time.Duration(c.Node.DialTimeoutSeconds) * time.Second
	}
	for _, link := range c.TunnelLinks {
		p.links[link.IngressNodeId] = link.Token
		p.congestion[link.IngressNodeId] = link.Congestion
		p.nativeRoutes[nativeRouteTag(link.Token)] = nativeLink{ingress: link.IngressNodeId, key: link.Token, congestion: link.Congestion}
	}
	for _, rule := range c.EgressRules {
		p.rules[ingressRule{rule.IngressNodeId, rule.RuleId}] = proto.Clone(rule).(*pb.EgressRule)
	}
	return p
}

func (e *Engine) configureTunnel(c *pb.ControlMessage) error {
	// Apply runs this right after egress.update. Group probes need the node
	// dial timeout and user expiry, which the rules given to update omit.
	e.egress.configure(c)
	// HTTP/3 binds the UDP socket of the tunnel port, and so does a UDP tunnel.
	// Releasing a live HTTP/3 listener must happen before the UDP tunnel binds,
	// or switching away from HTTP/3 fails with "bind: address already in use".
	h3Kept := e.h3Listener != nil && e.h3Reusable(c)
	if e.h3Listener != nil && !h3Kept {
		e.h3Listener.Close()
		e.h3Listener = nil
	}
	// The UDP tunnel is configured on its own: an exit may now serve TCP and UDP
	// on the same port, so it no longer competes with the TCP tunnel below.
	if err := e.configureUDPTunnel(c); err != nil {
		return err
	}
	if h3Kept {
		pair, err := tls.X509KeyPair([]byte(c.Node.Tls.Certificate), []byte(c.Node.Tls.PrivateKey))
		if err != nil {
			return err
		}
		e.h2Certificate.Store(&pair)
		e.tunnelPolicy.Store(policyOf(c))
		return nil
	}

	if e.tunnel != nil {
		old := e.tunnel.config
		if c.Node != nil && c.Node.Enabled && c.Node.TunnelExitEnabled && old.Node != nil && old.Node.TunnelExitEnabled && old.Node.TunnelProtocol == c.Node.TunnelProtocol && old.Node.TunnelListenHost == c.Node.TunnelListenHost && old.Node.TunnelListenPort == c.Node.TunnelListenPort && sameH2Listener(old.Node.Tls, c.Node.Tls) && proto.Equal(old.Node.Mux, c.Node.Mux) && proto.Equal(old.Node.Random, c.Node.Random) {
			if tunnel.TLS(c.Node.TunnelProtocol) {
				pair, err := tls.X509KeyPair([]byte(c.Node.Tls.Certificate), []byte(c.Node.Tls.PrivateKey))
				if err != nil {
					return errors.New("TLS certificate update invalid")
				}
				e.h2Certificate.Store(&pair)
			}
			e.tunnelPolicy.Store(policyOf(c))
			e.tunnel.config = proto.Clone(c).(*pb.ControlMessage)
			return nil
		}
		e.tunnel.cancel()
		e.tunnel.ln.Close()
		e.tunnel = nil
	}
	if tcpTunnelProtocol(c.Node) == "" {
		// UDP-only exit, or no exit at all: configureUDPTunnel already owns the
		// tunnel in that case, so nothing is left to listen for here.
		return nil
	}
	if !tunnel.Valid(c.Node.TunnelProtocol) {
		return errors.New("unsupported tunnel protocol")
	}
	if c.Node.TunnelListenPort < 1 || c.Node.TunnelListenPort > 65535 {
		return errors.New("invalid tunnel listen port")
	}
	if (tunnel.H2(c.Node.TunnelProtocol) || tunnel.TLS(c.Node.TunnelProtocol)) && c.Node.Tls == nil {
		return errors.New("tunnel transport configuration not synchronized")
	}
	address := net.JoinHostPort(c.Node.TunnelListenHost, strconv.Itoa(int(c.Node.TunnelListenPort)))
	if tunnel.TLS(c.Node.TunnelProtocol) {
		if c.Node.Tls == nil {
			return errors.New("TLS configuration not synchronized")
		}
		if _, err := tls.X509KeyPair([]byte(c.Node.Tls.Certificate), []byte(c.Node.Tls.PrivateKey)); err != nil {
			return errors.New("TLS certificate not ready")
		}
	}
	if tunnel.H3(c.Node.TunnelProtocol) {
		e.tunnelPolicy.Store(policyOf(c))
		return e.startH3(c.Node)
	}
	ln, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	if tunnel.Random(c.Node.TunnelProtocol) {
		raw := ln
		ln, err = e.newRandomListener(ctx, ln, c.Node)
		if err != nil {
			cancel()
			raw.Close()
			return err
		}
	}
	e.tunnel = &tunnelListener{ln: ln, cancel: cancel, config: proto.Clone(c).(*pb.ControlMessage)}
	e.tunnelPolicy.Store(policyOf(c))
	if tunnel.H2(c.Node.TunnelProtocol) {
		if err := e.startH2Server(ctx, ln, c.Node.Tls); err != nil {
			cancel()
			ln.Close()
			e.tunnel = nil
			return err
		}
		return nil
	}
	if tunnel.TLS(c.Node.TunnelProtocol) {
		settings := &tls.Config{MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, NextProtos: []string{"http/1.1"}, GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return e.h2Certificate.Load(), nil }}
		pair, _ := tls.X509KeyPair([]byte(c.Node.Tls.Certificate), []byte(c.Node.Tls.PrivateKey))
		e.h2Certificate.Store(&pair)
		ln = newCamouflageTLSListener(ctx, ln, settings, e)
	}
	e.wg.Add(1)
	go e.acceptTunnel(ctx, ln)
	return nil
}

// h3Reusable reports whether the running HTTP/3 listener already matches the
// incoming node config, so a no-op sync keeps its QUIC connections alive.
func (e *Engine) h3Reusable(c *pb.ControlMessage) bool {
	if e.h3Listener == nil {
		return false
	}
	old := e.h3Listener.config
	return c.Node != nil && c.Node.Enabled && c.Node.TunnelExitEnabled && c.Node.TunnelProtocol == old.TunnelProtocol && e.sameBrutal(old, c) && c.Node.TunnelListenHost == old.TunnelListenHost && c.Node.TunnelListenPort == old.TunnelListenPort && sameH2Listener(old.Tls, c.Node.Tls) && proto.Equal(old.Tls.GetQuicPadding(), c.Node.Tls.GetQuicPadding())
}

func sameH2Listener(a, b *pb.TLSServerConfig) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.StreamWindowMib == b.StreamWindowMib && a.ConnectionWindowMib == b.ConnectionWindowMib && a.MaxStreams == b.MaxStreams
}

func (e *Engine) acceptTunnel(ctx context.Context, ln net.Listener) {
	defer e.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		active := e.connections.Add(1)
		if cap := e.maxConnections.Load(); cap > 0 && active > cap {
			e.connections.Add(-1)
			conn.Close()
			continue
		}
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			var once sync.Once
			release := func() { once.Do(func() { e.connections.Add(-1) }) }
			defer release()
			e.handleTunnel(context.WithValue(ctx, tunnelConnectionLeaseKey{}, release), conn)
		}()
	}
}
func (e *Engine) handleTunnel(ctx context.Context, upstream net.Conn) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Keep the cancellation callback on the immutable underlying connection;
	// upstream is subsequently replaced with a buffered wrapper.
	rawUpstream := upstream
	stopUpstream := context.AfterFunc(ctx, func() { rawUpstream.Close() })
	defer stopUpstream()
	defer upstream.Close()
	_ = upstream.SetReadDeadline(time.Now().Add(5 * time.Second))
	// A scanner that keeps sending bytes this port cannot parse is dropped on
	// sight once it passes the strike limit, before any read or policy lookup.
	clientIP := remoteIP(upstream)
	if e.probes != nil && e.probes.blocked(clientIP) {
		return
	}
	// Only the four byte magic is inspected before the request is parsed, so a
	// tunnel connection needs no buffered reader: an 8 KiB buffer per
	// connection was pure allocation on an exit carrying fifteen thousand of
	// them. The UDP and camouflage paths still buffer, and see the magic bytes
	// replayed through bufferedConn's prefix.
	var probe [4]byte
	if _, err := io.ReadFull(upstream, probe[:]); err != nil {
		return
	}
	legacy := probe == tunnelMagic || probe == paddedTunnelMagic
	paddedHello := probe == paddedTunnelMagic
	var (
		proof   *proofHello
		policy  *tunnelPolicy
		ingress int64
		ruleID  int64
		target  string
		key     string
		allowed *pb.EgressRule
	)
	if !legacy {
		if probe[0] == 'N' && probe[1] == 'P' && probe[2] == 'T' {
			// Reject incompatible padding versions before reading credentials or
			// treating the binary request as an HTTP camouflage request.
			return
		}
		// Without the magic the connection begins with the ingress id the exit
		// needs to find its key, which is what the proof handshake sends. Any
		// other text is an HTTP probe: the UDP-over-TCP path or a decoy visitor,
		// which must reach the camouflage handler.
		var head [8]byte
		copy(head[:4], probe[:])
		if _, err := io.ReadFull(upstream, head[4:]); err != nil {
			return
		}
		if policy = e.tunnelPolicy.Load(); policy != nil {
			proof = e.readProofHello(upstream, head, policy)
		}
		if proof == nil {
			// Anything that is neither a tunnel nor HTTP is a scan: count it, and
			// stop reading once ip is over the strike limit.
			if !looksLikeHTTP(probe) && e.probes != nil && e.probes.strike(clientIP) {
				return
			}
			e.handleUDPStream(ctx, upstream, bufio.NewReader(&bufferedConn{Conn: upstream, prefix: head[:]}))
			return
		}
		upstream = proof.conn
		ingress, ruleID, target, key = proof.ingress, proof.rule, proof.target, proof.key
		if identity := authenticatedIngress(rawUpstream); identity != 0 && identity != ingress {
			return
		}
		policy = e.tunnelPolicy.Load()
		allowed = policy.rules[ingressRule{ingress, ruleID}]
		if allowed == nil || len(policy.links[ingress]) != 64 || policy.links[ingress] != key {
			return
		}
	} else {
		scheme, err := nodePadding(e.node.Load())
		if err != nil || paddedHello != (scheme != nil) {
			return
		}
		if paddedHello {
			if _, ok := upstream.(*tls.Conn); !ok {
				return
			}
		}
		// The magic was already read as probe; the rest of the hello follows it.
		var header [4 + 8 + 8 + 64 + 2]byte
		copy(header[:4], probe[:])
		if _, err := io.ReadFull(upstream, header[4:]); err != nil {
			return
		}
		ingress = int64(binary.BigEndian.Uint64(header[4:12]))
		if identity := authenticatedIngress(rawUpstream); identity != 0 && identity != ingress {
			return
		}
		ruleID = int64(binary.BigEndian.Uint64(header[12:20]))
		length := int(binary.BigEndian.Uint16(header[84:86]))
		if length < 1 || length > 512 {
			return
		}
		buf := make([]byte, length)
		if _, err := io.ReadFull(upstream, buf); err != nil {
			return
		}
		target = string(buf)
		policy = e.tunnelPolicy.Load()
		if policy == nil {
			return
		}
		allowed = policy.rules[ingressRule{ingress, ruleID}]
		key = string(header[20:84])
		if allowed == nil || len(policy.links[ingress]) != 64 || policy.links[ingress] != key {
			return
		}
		if scheme != nil {
			if readAuthPadding(upstream, scheme) != nil {
				return
			}
			upstream = padding.NewConn(upstream, scheme)
		}
	}
	userID, epoch := allowed.UserId, allowed.QuotaEpoch
	if !e.plainTunnelAllowed(ruleID, ingress, userID, epoch, target, key) {
		_, _ = upstream.Write([]byte{1})
		return
	}
	if target == tunnelHealthTarget {
		_, _ = upstream.Write([]byte{0})
		return
	}
	dialCtx, cancelDial := context.WithTimeout(ctx, policy.dialTimeout)
	targetConn, err := e.dialTarget(dialCtx, "tcp", target)
	cancelDial()
	if err != nil {
		_, _ = upstream.Write([]byte{2})
		return
	}
	defer targetConn.Close()
	// One shared tick drives every relay's periodic authorization check, so an
	// exit carrying many streams does not pay a timer per stream. A stream that
	// moved nothing during an interval is only re-checked on the slow lane:
	// almost every connection on a busy exit is idle at any moment.
	activity := &atomic.Int64{}
	activity.Store(wallMillis())
	wake, unsubscribe := e.ticker.subscribe()
	defer unsubscribe()
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		// Re-check on real events only: a revision broadcast or the rule's
		// expiry. A stream that carries nothing costs nothing.
		check := func() bool {
			if e.targetAllowed(targetConn) && e.plainTunnelAllowed(ruleID, ingress, userID, epoch, target, key) {
				return true
			}
			cancel()
			return false
		}
		for {
			var timer *time.Timer
			var fire <-chan time.Time
			if wait, ok := relayWait(relayCheckAt(allowed.ExpiresUnix, activity.Load(), 0)); ok {
				timer = time.NewTimer(wait)
				fire = timer.C
			}
			select {
			case <-ctx.Done():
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
	defer func() { cancel(); <-watchDone }()

	stopTarget := context.AfterFunc(ctx, func() { targetConn.Close() })
	defer stopTarget()
	// Authorization may have changed while the target connection was opening.
	if ctx.Err() != nil || !e.plainTunnelAllowed(ruleID, ingress, userID, epoch, target, key) {
		_, _ = upstream.Write([]byte{1})
		return
	}
	_ = upstream.SetDeadline(time.Time{})
	if _, err = upstream.Write([]byte{0}); err != nil {
		return
	}
	finished := make(chan error, 2)
	go func() {
		err := copyTunnelStream(targetConn, upstream, &e.forwarded.upload, activity)
		if tcp, ok := targetConn.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
		finished <- err
	}()
	go func() {
		err := copyTunnelStream(upstream, targetConn, &e.forwarded.download, activity)
		if tcp, ok := upstream.(interface{ CloseWrite() error }); ok {
			_ = tcp.CloseWrite()
		}
		finished <- err
	}()
	select {
	case <-ctx.Done():
		upstream.Close()
		targetConn.Close()
	case err = <-finished:
		if err != nil {
			upstream.Close()
			targetConn.Close()
		} else {
			_ = upstream.SetDeadline(time.Now().Add(30 * time.Second))
			_ = targetConn.SetDeadline(time.Now().Add(30 * time.Second))
		}
	}
	<-finished
}
