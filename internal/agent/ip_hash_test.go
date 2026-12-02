package agent

import (
	"fmt"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

func TestIPHashTCPUsesTrustedSourceAcrossPorts(t *testing.T) {
	var targets []string
	for index := range 2 {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		targets = append(targets, listener.Addr().String())
		go func() {
			for {
				c, err := listener.Accept()
				if err != nil {
					return
				}
				_, _ = c.Write([]byte{byte(index)})
				c.Close()
			}
		}()
	}
	state, err := OpenState(filepath.Join(t.TempDir(), "entry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	entry, err := NewEngine(state, 32)
	if err != nil {
		t.Fatal(err)
	}
	defer entry.Close()
	rule := &pb.Rule{Id: 1, UserId: 1, Enabled: true, ListenHost: "127.0.0.1", Targets: targets, Balance: "ip_hash", ProxyAccept: "v1"}
	message := &pb.ControlMessage{Revision: 1, Node: &pb.NodeConfig{Enabled: true, SecurityConfigured: true, MaxConnections: 32, ProxyTrustedCidrs: []string{"127.0.0.1/32"}}, Users: []*pb.UserPolicy{{Id: 1, Enabled: true, Issued: 1 << 20}}, Rules: []*pb.Rule{rule}}
	if err := entry.Apply(message); err != nil {
		t.Fatal(err)
	}
	seen := map[byte]bool{}
	ip := netip.MustParseAddr("192.0.2.1")
	for attempt := 0; attempt < 64 && len(seen) < 2; attempt++ {
		want := byte(0)
		if ipHashScore(ip.String(), targets[1], 1) < ipHashScore(ip.String(), targets[0], 1) {
			want = 1
		}
		for _, port := range []int{2001, 2043} {
			c, err := net.Dial("tcp", entry.listeners[1].ln.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			c.SetDeadline(time.Now().Add(3 * time.Second))
			_, err = fmt.Fprintf(c, "PROXY TCP4 %s 198.51.100.1 %d 443\r\n", ip, port)
			var b [1]byte
			if err == nil {
				_, err = io.ReadFull(c, b[:])
			}
			c.Close()
			if err != nil || b[0] != want {
				t.Fatalf("client %s:%d reached %d, want %d: %v", ip, port, b[0], want, err)
			}
			seen[b[0]] = true
		}
		ip = ip.Next()
	}
	if len(seen) != 2 {
		t.Fatal("forwarded clients did not reach both targets")
	}
}

func TestIPHashTargetAffinityAndFallback(t *testing.T) {
	r := newRuleRuntime(&pb.Rule{Balance: "ip_hash", Targets: []string{"one:80", "two:80", "three:80"}})
	seen := map[int]bool{}
	ip := netip.MustParseAddr("2001:db8::1")
	for range 128 {
		client := ip.String()
		i := r.selectTarget(client, nil)
		seen[i] = true
		if next := r.selectTarget(client, nil); next != i {
			t.Fatalf("client %s moved from %d to %d", ip, i, next)
		}
		fallback := r.selectTarget(client, map[int]bool{i: true})
		if fallback == i || fallback < 0 {
			t.Fatalf("no fallback for client %s", ip)
		}
		r.releaseTarget(fallback)
		r.releaseTarget(i)
		r.releaseTarget(i)
		ip = ip.Next()
	}
	if len(seen) != 3 {
		t.Fatalf("clients reached %d targets", len(seen))
	}
}

func TestIPHashEgressWeightAndMembership(t *testing.T) {
	var queued atomic.Int64
	m := newEgressManager(nil, &queued)
	defer m.close()
	r := &pb.Rule{Enabled: true, EgressGroupId: 1, EgressStrategy: "ip_hash",
		HealthIntervalSeconds: 60, EgressPeers: []*pb.EgressPeer{
			{NodeId: 3, Weight: 3}, {NodeId: 4, Weight: 1}, {NodeId: 5, Weight: 1, Standby: true},
		}}
	m.update([]*pb.Rule{r})
	choose := func(client string, excluded map[string]bool) int64 {
		t.Helper()
		peer, release, err := m.choose(r, client, excluded)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		return peer.EgressNodeId
	}
	counts := map[int64]int{}
	clients := map[string]int64{}
	ip := netip.MustParseAddr("192.0.2.1")
	for range 1024 {
		client := ip.String()
		first := choose(client, nil)
		clients[client] = first
		counts[first]++
		ip = ip.Next()
	}
	if counts[3] < 680 || counts[3] > 850 || counts[3]+counts[4] != 1024 {
		t.Fatalf("weighted active-server distribution %v", counts)
	}
	slices.Reverse(r.EgressPeers)
	m.update([]*pb.Rule{r})
	for client, first := range clients {
		if choose(client, nil) != first {
			t.Fatalf("reorder changed server for %s", client)
		}
	}
	excluded := map[string]bool{peerKey(peerRule(r, r.EgressPeers[1])): true}
	if choose("192.0.2.1", excluded) != 3 {
		t.Fatal("did not fail over to remaining active server")
	}
	excluded[peerKey(peerRule(r, r.EgressPeers[2]))] = true
	if choose("192.0.2.1", excluded) != 5 {
		t.Fatal("did not fail over to standby server")
	}
}

func TestIPHashTCPAcrossTwoExitServers(t *testing.T) {
	target, _ := inboundEcho(t, false)
	entryState, err := OpenState(filepath.Join(t.TempDir(), "entry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer entryState.Close()
	entry, err := NewEngine(entryState, 32)
	if err != nil {
		t.Fatal(err)
	}
	defer entry.Close()
	var peers []*pb.EgressPeer
	var rule *pb.Rule
	for _, id := range []int64{30, 31} {
		exit, _, cfg, r := h2Fixture(t, target)
		cfg.Node.NodeId = id
		cfg.Node.TunnelProtocol = "plain_tcp"
		if err := exit.Apply(cfg); err != nil {
			t.Fatal(err)
		}
		peers = append(peers, &pb.EgressPeer{NodeId: id, Host: r.TunnelHost, Port: r.TunnelPort, Token: r.TunnelToken, Protocol: "plain_tcp", Weight: 1})
		rule = r
	}
	rule.EgressNodeId, rule.EgressGroupId = 0, 9
	rule.EgressStrategy, rule.EgressPeers = "ip_hash", peers
	rule.Enabled, rule.ListenHost, rule.Protocol, rule.ProxyAccept = true, "127.0.0.1", "tcp", "v1"
	rule.Targets = []string{target}
	config := &pb.ControlMessage{Node: &pb.NodeConfig{Enabled: true, MaxConnections: 32, DialTimeoutSeconds: 3, SecurityConfigured: true, ProxyTrustedCidrs: []string{"127.0.0.1/32"}}, Users: []*pb.UserPolicy{{Id: 5, Enabled: true, QuotaEpoch: 3, Issued: 1 << 20}}, Rules: []*pb.Rule{rule}}
	if err = entry.Apply(config); err != nil {
		t.Fatal(err)
	}
	// These two addresses map to different servers. Check each connection
	// independently while the preceding connections remain open.
	want := map[int64]int64{30: 0, 31: 0}
	for _, ip := range []string{"192.0.2.1", "192.0.2.2", "192.0.2.2", "192.0.2.1"} {
		conn, err := net.Dial("tcp", entry.listeners[rule.Id].ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(3 * time.Second))
		if _, err := fmt.Fprintf(conn, "PROXY TCP4 %s 198.51.100.1 %d 443\r\nx", ip, conn.LocalAddr().(*net.TCPAddr).Port); err != nil {
			t.Fatal(err)
		}
		var echo [1]byte
		if _, err := io.ReadFull(conn, echo[:]); err != nil || echo[0] != 'x' {
			t.Fatalf("exit forwarding failed: %v, %q", err, echo)
		}
		if ipHashScore(ip, "30", 1) < ipHashScore(ip, "31", 1) {
			want[30]++
		} else {
			want[31]++
		}
		entry.egress.mu.Lock()
		for _, h := range entry.egress.peers {
			if h.active != want[h.rule.EgressNodeId] {
				t.Errorf("client %s: exit %d has %d sessions, want %d", ip, h.rule.EgressNodeId, h.active, want[h.rule.EgressNodeId])
			}
		}
		entry.egress.mu.Unlock()
	}
	if want[30] != 2 || want[31] != 2 {
		t.Fatal("fixture did not exercise both physical exits")
	}
}
