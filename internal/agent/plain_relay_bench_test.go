package agent

import (
	"bytes"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

// One request at a time over the same metered ingress and plain TCP tunnel.
// ns/op measures the round trip; MB/s counts both copies of the payload.
func BenchmarkPlainRelay(b *testing.B) {
	for _, tc := range []struct {
		name, protocol string
		size           int
	}{
		{"TCP32KiB", "tcp", 32 << 10},
		{"UDP1200B", "udp", 1200},
	} {
		b.Run(tc.name, func(b *testing.B) {
			client := plainRelayClient(b, tc.protocol)
			payload := bytes.Repeat([]byte{0x37}, tc.size)
			reply := make([]byte, tc.size)
			roundTrip := func() {
				if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
					b.Fatal(err)
				}
				if n, err := client.Write(payload); err != nil || n != len(payload) {
					b.Fatalf("write: n=%d, err=%v", n, err)
				}
				var n int
				var err error
				if tc.protocol == "tcp" {
					n, err = io.ReadFull(client, reply)
				} else {
					n, err = client.Read(reply)
				}
				if err != nil || n != len(payload) || !bytes.Equal(reply, payload) {
					b.Fatalf("echo: n=%d, err=%v", n, err)
				}
			}
			roundTrip() // Authenticate the tunnel and initialize the forwarding session.
			b.SetBytes(2 * int64(tc.size))
			b.ReportAllocs()
			for b.Loop() {
				roundTrip()
			}
		})
	}
}

func plainRelayClient(b *testing.B, protocol string) net.Conn {
	b.Helper()
	var target string
	if protocol == "udp" {
		target = randomUDPEcho(b)
	} else {
		target = policyEcho(b).Addr().String()
	}
	exit, _, cfg, rule := h2Fixture(b, target)
	cfg.Node.TunnelProtocol = "plain_tcp"
	cfg.EgressRules[0].Protocol = protocol
	if err := exit.Apply(cfg); err != nil {
		b.Fatal(err)
	}
	rule.Enabled = true
	rule.Protocol = protocol
	rule.TunnelProtocol = "plain_tcp"
	rule.ListenHost = "127.0.0.1"
	rule.Targets = []string{target}
	rule.MeteringConfigured = true
	rule.TrafficRate = 15000

	state, err := OpenState(filepath.Join(b.TempDir(), "entry.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { state.Close() })
	entry, err := NewEngine(state, 100)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(entry.Close)
	if err := entry.Apply(&pb.ControlMessage{
		Node:  &pb.NodeConfig{Enabled: true, MaxConnections: 100, DialTimeoutSeconds: 5, SecurityConfigured: true},
		Users: []*pb.UserPolicy{{Id: rule.UserId, Enabled: true, QuotaEpoch: rule.QuotaEpoch, Issued: 1 << 50, MeteringConfigured: true}},
		Rules: []*pb.Rule{rule},
	}); err != nil {
		b.Fatal(err)
	}
	var addr net.Addr
	if protocol == "udp" {
		addr = entry.udpListeners[rule.Id].conn.LocalAddr()
	} else {
		addr = entry.listeners[rule.Id].ln.Addr()
	}
	client, err := net.DialTimeout(protocol, addr.String(), 5*time.Second)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { client.Close() })
	return client
}
