package agent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/tunnel"
	"google.golang.org/protobuf/proto"
)

func TestGroupWeightedSchedulingStandbyAndRecovery(t *testing.T) {
	h2 := newH2Transport()
	defer h2.Close()
	var queued atomic.Int64
	m := newEgressManager(h2, &queued)
	defer m.close()
	r := &pb.Rule{Id: 11, UserId: 5, IngressNodeId: 2, EgressGroupId: 10, Enabled: true, Protocol: "tcp", HealthIntervalSeconds: 60, HealthFailures: 3, HealthSuccesses: 2, EgressStrategy: "round_robin", EgressPeers: []*pb.EgressPeer{{NodeId: 3, Weight: 2}, {NodeId: 4, Weight: 1}, {NodeId: 5, Weight: 1, Standby: true}}}
	m.update([]*pb.Rule{r})
	counts := map[int64]int{}
	for i := 0; i < 300; i++ {
		v, release, err := m.choose(r, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		counts[v.EgressNodeId]++
		release()
	}
	if counts[3] != 200 || counts[4] != 100 || counts[5] != 0 {
		t.Fatal("weighted round robin or standby incorrect", counts)
	}
	r.EgressStrategy = "least_connections"
	var releases []func()
	counts = map[int64]int{}
	for i := 0; i < 30; i++ {
		v, release, err := m.choose(r, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		counts[v.EgressNodeId]++
		releases = append(releases, release)
	}
	if counts[3] != 20 || counts[4] != 10 {
		t.Fatal("weighted least connections incorrect", counts)
	}
	for _, release := range releases {
		release()
	}
	for _, p := range r.EgressPeers[:2] {
		for i := 0; i < 3; i++ {
			m.outcome(peerKey(peerRule(r, p)), errors.New("unreachable"))
		}
	}
	v, release, err := m.choose(r, "", nil)
	if err != nil || v.EgressNodeId != 5 {
		t.Fatal("standby not activated", err)
	}
	release()
	key := peerKey(peerRule(r, r.EgressPeers[0]))
	m.outcome(key, nil)
	v, release, err = m.choose(r, "", nil)
	if err != nil || v.EgressNodeId != 5 {
		t.Fatal("primary recovered prematurely", err)
	}
	release()
	m.outcome(key, nil)
	v, release, err = m.choose(r, "", nil)
	if err != nil || v.EgressNodeId != 3 {
		t.Fatal("primary did not recover", err)
	}
	release()
	// Target failures must not eject an otherwise healthy tunnel.
	for i := 0; i < 10; i++ {
		m.outcome(key, errTunnelTarget)
	}
	v, release, err = m.choose(r, "", nil)
	if err != nil || v.EgressNodeId != 3 {
		t.Fatal("target failure poisoned exit health", err)
	}
	release()
}

func TestGroupRecoveryThresholdWithoutUserTraffic(t *testing.T) {
	h2 := newH2Transport()
	defer h2.Close()
	var queued atomic.Int64
	m := newEgressManager(h2, &queued)
	defer m.close()
	r := &pb.Rule{Id: 1, Enabled: true, EgressGroupId: 1, Protocol: "tcp", HealthIntervalSeconds: 60, HealthFailures: 3, HealthSuccesses: 2, EgressPeers: []*pb.EgressPeer{{NodeId: 1, Weight: 1}, {NodeId: 2, Weight: 1, Standby: true}}}
	other := proto.Clone(r).(*pb.Rule)
	other.Id = 2
	other.EgressGroupId = 2
	other.HealthSuccesses = 1
	m.update([]*pb.Rule{r, other})
	key := peerKey(peerRule(r, r.EgressPeers[0]))
	for i := 0; i < 3; i++ {
		m.outcome(key, errors.New("offline"))
	}
	m.outcome(key, nil)
	// No choose() took place while the primary was offline.
	v, release, err := m.choose(r, "", nil)
	if err != nil || v.EgressNodeId != 2 {
		t.Fatal("primary recovered after just one success", err)
	}
	release()
	v, release, err = m.choose(other, "", nil)
	if err != nil || v.EgressNodeId != 1 {
		t.Fatal("shared probe ignored independent group thresholds", err)
	}
	release()
	m.outcome(key, nil)
	v, release, err = m.choose(r, "", nil)
	if err != nil || v.EgressNodeId != 1 {
		t.Fatal("primary did not recover after two successes", err)
	}
	release()
}

func TestSharedPeerRemovalResetsOnlyItsFormerGroup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var queued atomic.Int64
		m := newEgressManager(nil, &queued)
		defer m.close()
		first := &pb.Rule{Id: 1, Enabled: true, EgressGroupId: 1, Protocol: "tcp", HealthFailures: 1,
			EgressPeers: []*pb.EgressPeer{{NodeId: 1}, {NodeId: 2, Standby: true}}}
		other := proto.Clone(first).(*pb.Rule)
		other.Id, other.EgressGroupId = 2, 2
		m.update([]*pb.Rule{first, other})
		key := peerKey(peerRule(first, first.EgressPeers[0]))
		withoutPrimary := proto.Clone(first).(*pb.Rule)
		withoutPrimary.EgressPeers = withoutPrimary.EgressPeers[1:]
		m.update([]*pb.Rule{withoutPrimary, other})

		choose := func(rule *pb.Rule, want int64) {
			t.Helper()
			peer, release, err := m.choose(rule, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			if peer.EgressNodeId != want {
				t.Fatalf("group %d selected peer %d, want %d", rule.EgressGroupId, peer.EgressNodeId, want)
			}
		}
		// A dial that retained the previous rule may only select current members.
		choose(first, 2)
		m.outcome(key, errors.New("unreachable"))
		m.update([]*pb.Rule{first, other})
		choose(first, 1)
		choose(other, 2)
	})
}

func BenchmarkEgressOutcome(b *testing.B) {
	for _, groups := range []int{1, 1000} {
		b.Run(strconv.Itoa(groups), func(b *testing.B) {
			m := &egressManager{schedules: map[string]*egressSchedule{}}
			rules := make([]*pb.Rule, groups)
			for i := range rules {
				id := int64(i + 1)
				rules[i] = &pb.Rule{Id: id, Enabled: true, EgressGroupId: id, Protocol: "tcp", EgressPeers: []*pb.EgressPeer{{NodeId: id}}}
			}
			m.update(rules)
			key := peerKey(peerRule(rules[0], rules[0].EgressPeers[0]))
			for b.Loop() {
				m.outcome(key, nil)
			}
		})
	}
}

func TestGroupAuthenticatedHealthAllTransports(t *testing.T) {
	for _, mode := range []string{"random_tcp", "random_h2", "plain_tcp", "tls_tcp", "plain_h2", "tls_h2", "plain_udp", "dtls_udp", "random_udp", "tls_h3"} {
		t.Run(mode, func(t *testing.T) {
			exit, h2, cfg, r := h2Fixture(t, "127.0.0.1:1")
			randomFixture(t, cfg, r, "chacha20-poly1305")
			cfg.Node.TunnelProtocol = mode
			r.TunnelProtocol = mode
			r.Protocol = "tcp"
			if tunnel.UDP(mode) {
				r.Protocol = "udp"
				cfg.EgressRules[0].Protocol = "udp"
			}
			if !tunnel.TLS(mode) {
				r.Tls.Fingerprint = "off"
			}
			if mode == "tls_tcp" {
				cfg.Node.Tls.PaddingEnabled = true
				r.Tls.PaddingEnabled = true
			}
			if err := exit.Apply(cfg); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			var queued atomic.Int64
			conn, err := dialEgress(ctx, ctx, r, tunnelHealthTarget, r.Protocol == "udp", h2, &queued)
			if err != nil {
				t.Fatal("health failed", err)
			}
			if tunnel.UDP(mode) {
				conn.SetDeadline(time.Now().Add(2 * time.Second))
				conn.Write([]byte{0})
				var b [1]byte
				if n, err := conn.Read(b[:]); err != nil || n != 1 || b[0] != 0 {
					t.Fatal("native health response invalid", err)
				}
			}
			conn.Close()
			bad := proto.Clone(r).(*pb.Rule)
			bad.UserId++
			if !tunnel.Raw(mode) {
				if c, err := dialEgress(ctx, ctx, bad, tunnelHealthTarget, bad.Protocol == "udp", h2, &queued); err == nil {
					c.Close()
					t.Fatal("health bypassed user authorization")
				}
			}
			cfg.EgressRules = nil
			if err := exit.Apply(cfg); err != nil {
				t.Fatal(err)
			}
			if c, err := dialEgress(ctx, ctx, r, tunnelHealthTarget, r.Protocol == "udp", h2, &queued); err == nil {
				c.Close()
				t.Fatal("health bypassed revoked rule")
			}
		})
	}
}

func TestGroupTargetRejectionDoesNotLookLikeTunnelFailure(t *testing.T) {
	for _, mode := range []string{"random_tcp", "random_h2", "plain_tcp", "tls_tcp", "plain_h2", "tls_h2", "tls_h3"} {
		for _, network := range []string{"tcp", "udp"} {
			t.Run(mode+"/"+network, func(t *testing.T) {
				exit, h2, cfg, r := h2Fixture(t, "127.0.0.1:1")
				randomFixture(t, cfg, r, "chacha20-poly1305")
				cfg.Node.TunnelProtocol = mode
				r.TunnelProtocol = mode
				r.Protocol = network
				cfg.EgressRules[0].Protocol = network
				cfg.Node.SecurityConfigured = true
				cfg.Node.TargetDenyCidrs = []string{"127.0.0.0/8"}
				if err := exit.Apply(cfg); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				var queued atomic.Int64
				if c, err := dialEgress(ctx, ctx, r, "127.0.0.1:1", network == "udp", h2, &queued); !errors.Is(err, errTunnelTarget) {
					if c != nil {
						c.Close()
					}
					t.Fatal("target rejection classified as tunnel failure", err)
				}
			})
		}
	}
}

func TestGroupTCPFailoverStickySessionsAndQuota(t *testing.T) {
	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	go func() {
		for {
			c, err := target.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	exit, _, cfg, r := h2Fixture(t, target.Addr().String())
	randomFixture(t, cfg, r, "chacha20-poly1305")
	cfg.Node.TunnelProtocol = "plain_tcp"
	if err = exit.Apply(cfg); err != nil {
		t.Fatal(err)
	}
	dead, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadPort := int32(dead.Addr().(*net.TCPAddr).Port)
	dead.Close()
	state, err := OpenState(filepath.Join(t.TempDir(), "entry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	entry, err := NewEngine(state, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer entry.Close()
	r.EgressNodeId = 0
	r.EgressGroupId = 10
	r.Enabled = true
	r.Protocol = "tcp"
	r.ListenHost = "127.0.0.1"
	r.Targets = []string{target.Addr().String()}
	r.Tls = nil
	r.EgressPeers = []*pb.EgressPeer{{NodeId: 4, Host: "127.0.0.1", Port: deadPort, Token: r.TunnelToken, Protocol: "plain_tcp", Weight: 1}, {NodeId: 3, Host: "127.0.0.1", Port: cfg.Node.TunnelListenPort, Token: r.TunnelToken, Protocol: "plain_tcp", Weight: 1, Standby: true}}
	r.HealthFailures = 1
	r.HealthSuccesses = 2
	r.HealthIntervalSeconds = 2
	r.EgressStrategy = "round_robin"
	message := &pb.ControlMessage{Revision: 1, Node: &pb.NodeConfig{Enabled: true, ListenHost: "127.0.0.1", SecurityConfigured: true, DialTimeoutSeconds: 8, IdleTimeoutSeconds: 300, MaxConnections: 100}, Users: []*pb.UserPolicy{{Id: 5, Enabled: true, QuotaEpoch: 3, Issued: 1 << 20}}, Rules: []*pb.Rule{r}}
	if err = entry.Apply(message); err != nil {
		t.Fatal(err)
	}
	l := entry.listeners[r.Id]
	conn, err := net.Dial("tcp", l.ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	echo := func() {
		t.Helper()
		if _, err := conn.Write([]byte("hello")); err != nil {
			t.Fatal(err)
		}
		var b [5]byte
		if _, err := io.ReadFull(conn, b[:]); err != nil || string(b[:]) != "hello" {
			t.Fatal("failover lost payload", err)
		}
	}
	echo()
	// A scheduling-only edit must retain the listener and established connection.
	updated := proto.Clone(message).(*pb.ControlMessage)
	updated.Revision++
	updated.Rules[0].EgressStrategy = "random"
	updated.Rules[0].EgressPeers[0].Weight = 4
	if err = entry.Apply(updated); err != nil {
		t.Fatal(err)
	}
	if entry.listeners[r.Id] != l {
		t.Fatal("group edit restarted listener")
	}
	echo()
	deadline := time.Now().Add(time.Second)
	for entry.counters[r.Id].Load() != 20 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if entry.counters[r.Id].Load() != 20 {
		t.Fatal("health or failover counted as payload", entry.counters[r.Id].Load())
	}
	entry.users[5].mu.Lock()
	traffic := entry.users[5].disk.Traffic
	entry.users[5].mu.Unlock()
	if traffic != 20 {
		t.Fatal("user payload accounting changed", traffic)
	}
}

func TestGroupUDPMixedTransportsStickySessionsAndMetering(t *testing.T) {
	echo, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		b := make([]byte, maxDatagram)
		for {
			n, from, err := echo.ReadFromUDP(b)
			if err != nil {
				return
			}
			echo.WriteToUDP(b[:n], from)
		}
	}()
	var peers []*pb.EgressPeer
	var base *pb.Rule
	for i, mode := range []string{"plain_udp", "tls_h3"} {
		exit, _, cfg, r := h2Fixture(t, echo.LocalAddr().String())
		randomFixture(t, cfg, r, "chacha20-poly1305")
		cfg.Node.TunnelProtocol = mode
		cfg.EgressRules[0].Protocol = "udp"
		r.TunnelProtocol = mode
		r.Protocol = "udp"
		if err = exit.Apply(cfg); err != nil {
			t.Fatal(err)
		}
		peers = append(peers, &pb.EgressPeer{NodeId: int64(30 + i), Host: r.TunnelHost, Port: r.TunnelPort, Token: r.TunnelToken, Protocol: mode, Tls: r.Tls, Weight: 1})
		base = r
	}
	state, err := OpenState(filepath.Join(t.TempDir(), "udp-entry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	entry, err := NewEngine(state, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer entry.Close()
	r := proto.Clone(base).(*pb.Rule)
	r.Enabled = true
	r.EgressNodeId = 0
	r.EgressGroupId = 10
	r.EgressPeers = peers
	r.EgressStrategy = "round_robin"
	r.HealthIntervalSeconds = 2
	r.HealthFailures = 3
	r.HealthSuccesses = 2
	r.ListenHost = "127.0.0.1"
	r.Targets = []string{echo.LocalAddr().String()}
	r.Tls = nil
	message := &pb.ControlMessage{Revision: 1, Node: &pb.NodeConfig{Enabled: true, SecurityConfigured: true, MaxConnections: 100, DialTimeoutSeconds: 8, UdpIdleTimeoutSeconds: 60}, Users: []*pb.UserPolicy{{Id: 5, Enabled: true, QuotaEpoch: 3, Issued: 1 << 20}}, Rules: []*pb.Rule{r}}
	if err = entry.Apply(message); err != nil {
		t.Fatal(err)
	}
	l := entry.udpListeners[r.Id]
	var clients []*net.UDPConn
	for i := 0; i < 2; i++ {
		c, err := net.DialUDP("udp", nil, l.conn.LocalAddr().(*net.UDPAddr))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		clients = append(clients, c)
	}
	var used int64
	check := func(c *net.UDPConn, p []byte) {
		t.Helper()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := c.Write(p); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, maxDatagram)
		n, err := c.Read(b)
		if err != nil || string(b[:n]) != string(p) {
			t.Fatal("group UDP boundary/payload changed", err)
		}
		used += int64(len(p) * 2)
	}
	for _, c := range clients {
		check(c, []byte("hello"))
		check(c, nil)
	}
	entry.egress.mu.Lock()
	for _, h := range entry.egress.peers {
		if h.active != 1 {
			t.Error("UDP session not balanced/sticky", h.active)
		}
	}
	entry.egress.mu.Unlock()
	updated := proto.Clone(message).(*pb.ControlMessage)
	updated.Revision++
	updated.Rules[0].EgressStrategy = "ip_hash"
	if err = entry.Apply(updated); err != nil {
		t.Fatal(err)
	}
	if entry.udpListeners[r.Id] != l {
		t.Fatal("scheduling edit discarded UDP associations")
	}
	for _, c := range clients {
		check(c, []byte("still same association"))
	}
	// Two more source ports create new associations from the same source IP.
	for range 2 {
		c, err := net.DialUDP("udp", nil, l.conn.LocalAddr().(*net.UDPAddr))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		check(c, []byte("new association"))
	}
	chosenID := int64(30)
	if ipHashScore("127.0.0.1", "31", 1) < ipHashScore("127.0.0.1", "30", 1) {
		chosenID = 31
	}
	entry.egress.mu.Lock()
	for _, h := range entry.egress.peers {
		want := int64(1)
		if h.rule.EgressNodeId == chosenID {
			want += 2
		}
		if h.active != want {
			t.Errorf("server %d has %d UDP associations, want %d", h.rule.EgressNodeId, h.active, want)
		}
	}
	entry.egress.mu.Unlock()
	deadline := time.Now().Add(time.Second)
	for entry.counters[r.Id].Load() != used && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if entry.counters[r.Id].Load() != used {
		t.Fatal("UDP group accounting included framing/probes", entry.counters[r.Id].Load(), used)
	}
}

// exitGroup returns r as a group rule whose one peer is r's exit and which
// blocks that peer after a single failure.
func exitGroup(r *pb.Rule) *pb.Rule {
	g := proto.Clone(r).(*pb.Rule)
	g.Enabled, g.EgressGroupId, g.Protocol = true, 9, "tcp"
	g.HealthIntervalSeconds, g.HealthFailures, g.HealthSuccesses = 60, 1, 1
	g.EgressPeers = []*pb.EgressPeer{{NodeId: r.EgressNodeId, Host: r.TunnelHost, Port: r.TunnelPort, Token: r.TunnelToken, Protocol: r.TunnelProtocol, Tls: r.Tls, Weight: 1}}
	return g
}

// waitProbed waits until the probe loop has handled key after its probe time
// was cleared, including any probe it started.
func waitProbed(t *testing.T, m *egressManager, key string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		m.mu.Lock()
		h := m.peers[key]
		done := h != nil && !h.next.IsZero() && !h.probing
		m.mu.Unlock()
		if done {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("probe loop did not visit the peer")
		}
	}
}

func peerHealth(m *egressManager, group *pb.Rule, key string) (blocked bool, failures, successes int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h := m.peers[key]
	return m.schedules[scheduleKey(group)].health[key].blocked, h.failures, h.successes
}

// A busy HTTP/2 exit answers probes with a signed 503. Like Mux capacity, that
// may not block a working exit. A full local pool still counts against the
// exit: it may hold a dead connection whose streams never finish.
func TestH2StreamCapacityDoesNotPoisonExitHealth(t *testing.T) {
	target, _ := inboundEcho(t, false)
	exit, h2, cfg, r := h2Fixture(t, target)
	cfg.Node.Tls.MaxStreams = 1
	r.Tls.PoolSize = 1
	if err := exit.Apply(cfg); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	busy, err := h2.Dial(ctx, ctx, r, target)
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	var queued atomic.Int64
	m := newEgressManager(h2, &queued)
	defer m.close()
	group := exitGroup(r)
	m.update([]*pb.Rule{group})
	key := peerKey(peerRule(group, group.EgressPeers[0]))
	probe := func(reason string) {
		t.Helper()
		c, err := dialEgress(ctx, ctx, peerRule(group, group.EgressPeers[0]), tunnelHealthTarget, false, h2, &queued)
		if c != nil {
			c.Close()
		}
		if !errors.Is(err, errStreamCapacity) {
			t.Fatalf("%s: probe error %v is not stream capacity", reason, err)
		}
		m.mu.Lock()
		m.peers[key].next = time.Time{}
		m.mu.Unlock()
		waitProbed(t, m, key)
		if blocked, failures, _ := peerHealth(m, group, key); blocked || failures != 0 {
			t.Fatalf("%s blocked a busy exit: blocked=%t failures=%d", reason, blocked, failures)
		}
	}
	// Probes share the busy connection and meet the exit's per-session limit.
	probe("exit stream limit")
	// A legacy peer's nonce budget is spent while a stream is still open.
	h2.mu.Lock()
	pool := h2.pools[h2PoolKey(r)]
	h2.mu.Unlock()
	pool.mu.Lock()
	pool.peers[0].opened, pool.peers[0].exhaustedAt = 4096, time.Now()
	pool.mu.Unlock()
	if _, err := dialEgress(ctx, ctx, peerRule(group, group.EgressPeers[0]), tunnelHealthTarget, false, h2, &queued); err == nil || errors.Is(err, errStreamCapacity) {
		t.Fatalf("full local pool reported as a busy exit: %v", err)
	}
}

func TestH3StreamCapacityDoesNotPoisonExitHealth(t *testing.T) {
	target, _ := inboundEcho(t, false)
	exit, h, cfg, r := h3Fixture(t, target)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var queued atomic.Int64
	probe := func(r *pb.Rule) error {
		c, err := dialEgress(ctx, ctx, r, tunnelHealthTarget, false, h, &queued)
		if c != nil {
			c.Close()
		}
		return err
	}
	full := proto.Clone(r).(*pb.Rule)
	full.Tls.MaxStreams, full.Tls.PoolSize = 1, 1
	busy, err := h.h3.Dial(ctx, ctx, full, target, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	if err := probe(full); err == nil || errors.Is(err, errStreamCapacity) {
		t.Fatalf("full local pool reported as a busy exit: %v", err)
	}
	// The busy stream now holds the exit's whole node connection limit.
	cfg.Node.MaxConnections = 1
	if err = exit.Apply(cfg); err != nil {
		t.Fatal(err)
	}
	exitErr := probe(r)
	m := newEgressManager(nil, &queued)
	m.close() // Only the outcomes below change health.
	group := exitGroup(r)
	m.update([]*pb.Rule{group})
	key := peerKey(peerRule(group, group.EgressPeers[0]))
	for reason, err := range map[string]error{"exit connection limit": exitErr} {
		if !errors.Is(err, errStreamCapacity) {
			t.Fatalf("%s: probe error %v is not stream capacity", reason, err)
		}
		m.outcome(key, err)
		if blocked, failures, _ := peerHealth(m, group, key); blocked || failures != 0 {
			t.Fatalf("%s blocked a busy exit: blocked=%t failures=%d", reason, blocked, failures)
		}
	}
}

func TestGroupAllBlockedFallsBackToBlockedPeers(t *testing.T) {
	var queued atomic.Int64
	m := newEgressManager(nil, &queued)
	m.close() // Only the outcomes below change health.
	r := &pb.Rule{Id: 1, Enabled: true, EgressGroupId: 3, Protocol: "tcp", EgressStrategy: "round_robin", HealthFailures: 1, HealthSuccesses: 2,
		EgressPeers: []*pb.EgressPeer{{NodeId: 1, Weight: 3}, {NodeId: 2, Weight: 1}, {NodeId: 3, Weight: 5, Standby: true}}}
	m.update([]*pb.Rule{r})
	keys := map[int64]string{}
	for _, p := range r.EgressPeers {
		keys[p.NodeId] = peerKey(peerRule(r, p))
		m.outcome(keys[p.NodeId], errors.New("unreachable"))
	}
	counts := func(excluded map[string]bool) map[int64]int {
		t.Helper()
		counts := map[int64]int{}
		for range 400 {
			v, release, err := m.choose(r, "", excluded)
			if err != nil {
				t.Fatal("every node blocked refused the connection", err)
			}
			counts[v.EgressNodeId]++
			release()
		}
		return counts
	}
	if got := counts(nil); got[1] != 300 || got[2] != 100 || got[3] != 0 {
		t.Fatal("blocked fallback ignored weights or standby", got)
	}
	if got := counts(map[string]bool{keys[1]: true, keys[2]: true}); got[3] != 400 {
		t.Fatal("blocked standby not tried after blocked primaries", got)
	}
	if _, _, err := m.choose(r, "", map[string]bool{keys[1]: true, keys[2]: true, keys[3]: true}); err == nil {
		t.Fatal("chose an excluded node")
	}
	// Real dial outcomes still recover a node used through the fallback.
	m.outcome(keys[2], nil)
	m.outcome(keys[2], nil)
	if got := counts(nil); got[2] != 400 {
		t.Fatal("recovered node not preferred over blocked ones", got)
	}
	// A failed attempt on a healthy node does not send the rest of that dial
	// to blocked nodes.
	if _, _, err := m.choose(r, "", map[string]bool{keys[2]: true}); err == nil {
		t.Fatal("excluded healthy node diverted the dial to blocked nodes")
	}
}

func TestGroupProbeTimeoutFollowsNodeDialTimeout(t *testing.T) {
	for seconds, want := range map[int32]time.Duration{-1: 4 * time.Second, 0: 4 * time.Second, 1: 2 * time.Second, 3: 3 * time.Second, 8: 4 * time.Second, 120: 4 * time.Second} {
		if got := egressProbeTimeout(seconds); got != want {
			t.Errorf("dial timeout %d s: probe timeout %v, want %v", seconds, got, want)
		}
	}
	state, err := OpenState(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	e, err := NewEngine(state, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	expires := time.Now().Add(time.Hour).Unix()
	if err = e.Apply(&pb.ControlMessage{Revision: 1, Node: &pb.NodeConfig{Enabled: true, DialTimeoutSeconds: 3, MaxConnections: 100}, Users: []*pb.UserPolicy{{Id: 5, Enabled: true, ExpiresUnix: expires}, {Id: 6, Enabled: true}}}); err != nil {
		t.Fatal(err)
	}
	e.egress.mu.Lock()
	timeout, user5, user6 := e.egress.probeTimeout, e.egress.expires[5], e.egress.expires[6]
	e.egress.mu.Unlock()
	if timeout != 3*time.Second || user5 != expires || user6 != 0 {
		t.Fatal("Apply did not configure group probes", timeout, user5, user6)
	}
}

// lockedBuffer collects log output written from any goroutine.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) lines(substring string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, line := range strings.Split(l.b.String(), "\n") {
		if strings.Contains(line, substring) {
			out = append(out, line)
		}
	}
	return out
}

// captureSlog sends the default logger to a buffer, without times, for the
// rest of the test.
func captureSlog(t *testing.T) *lockedBuffer {
	out := &lockedBuffer{}
	previous, writer, flags := slog.Default(), log.Writer(), log.Flags()
	slog.SetDefault(slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) == 0 && a.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return a
	}})))
	t.Cleanup(func() {
		// SetDefault also redirected the log package; restoring slog does not.
		slog.SetDefault(previous)
		log.SetOutput(writer)
		log.SetFlags(flags)
	})
	return out
}

func TestGroupHealthTransitionsAreLogged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logs := captureSlog(t)
		var queued atomic.Int64
		m := newEgressManager(nil, &queued)
		m.close() // Only the outcomes below change health.
		r := &pb.Rule{Id: 1, Enabled: true, EgressGroupId: 4, Protocol: "tcp", HealthFailures: 2, HealthSuccesses: 2, EgressPeers: []*pb.EgressPeer{{NodeId: 7, Weight: 1}, {NodeId: 8, Weight: 1}}}
		m.update([]*pb.Rule{r})
		first, second := peerKey(peerRule(r, r.EgressPeers[0])), peerKey(peerRule(r, r.EgressPeers[1]))
		for range 5 {
			m.outcome(first, errors.New("connection refused"))
		}
		for range 3 {
			m.outcome(first, nil)
		}
		for range 3 {
			m.outcome(first, errors.New("connection refused"))
			m.outcome(second, errors.New("timeout"))
		}
		choose := func() {
			t.Helper()
			_, release, err := m.choose(r, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			release()
		}
		for range 10 {
			choose()
		}
		time.Sleep(59 * time.Second)
		choose()
		time.Sleep(time.Second)
		choose()
		want := []string{
			`level=WARN msg="egress node blocked" schedule=4/tcp egress_node_id=7 error="connection refused"`,
			`level=INFO msg="egress node recovered" schedule=4/tcp egress_node_id=7`,
			`level=WARN msg="egress node blocked" schedule=4/tcp egress_node_id=7 error="connection refused"`,
			`level=WARN msg="egress node blocked" schedule=4/tcp egress_node_id=8 error=timeout`,
			`level=WARN msg="no healthy egress nodes; trying blocked ones" schedule=4/tcp`,
			`level=WARN msg="no healthy egress nodes; trying blocked ones" schedule=4/tcp`,
		}
		if got := logs.lines("egress"); !slices.Equal(got, want) {
			t.Fatalf("health logs:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	})
}
