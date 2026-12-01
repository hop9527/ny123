package agent

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

// udpEcho returns every datagram to its sender and reports what it received.
func udpEcho(t *testing.T) (*net.UDPConn, chan string) {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	received := make(chan string, 64)
	go func() {
		buf := make([]byte, maxDatagram)
		for {
			n, from, err := conn.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			select {
			case received <- string(buf[:n]):
			default:
			}
			conn.WriteToUDPAddrPort(buf[:n], from)
		}
	}()
	return conn, received
}

func echoDatagram(t *testing.T, stream net.Conn, received chan string, payload string) {
	t.Helper()
	if _, err := stream.Write([]byte(payload)); err != nil {
		t.Fatalf("send %q: %v", payload, err)
	}
	stream.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 64)
	n, err := stream.Read(buf)
	if err != nil || string(buf[:n]) != payload {
		t.Fatalf("echo %q: %q, %v", payload, buf[:n], err)
	}
	select {
	case <-received:
	default:
	}
}

// UDP over the production plain TCP tunnel: a live association ends after its
// authorization is revoked, and a datagram sent after the revocation never
// reaches the target. An unrelated revision keeps the association.
func TestPlainTunnelUDPRevokesAssociations(t *testing.T) {
	for _, mode := range []string{"rule_removed", "target_removed", "key_rotated", "link_removed", "user_changed", "epoch_changed", "expired", "offline_expiry", "node_disabled", "exit_disabled"} {
		t.Run(mode, func(t *testing.T) {
			target, received := udpEcho(t)
			engine, cfg, rule := plainPermissionFixture(t, target.LocalAddr().String())
			cfg.EgressRules[0].Protocol = "udp"
			if mode == "offline_expiry" {
				cfg.EgressRules[0].ExpiresUnix = time.Now().Add(2 * time.Second).Unix()
			}
			if err := engine.Apply(cfg); err != nil {
				t.Fatal(err)
			}
			rule.Protocol, rule.QuotaEpoch = "udp", 3
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			stream, err := dialRawDatagramTunnel(ctx, rule, target.LocalAddr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			echoDatagram(t, stream, received, "before")
			cfg.Revision++
			if err = engine.Apply(cfg); err != nil {
				t.Fatal(err)
			}
			echoDatagram(t, stream, received, "unrelated revision")
			switch mode {
			case "rule_removed":
				cfg.EgressRules = nil
			case "target_removed":
				cfg.EgressRules[0].Targets = []string{"127.0.0.1:1"}
			case "key_rotated":
				cfg.TunnelLinks[0].Token = strings.Repeat("b", 64)
			case "link_removed":
				cfg.TunnelLinks = nil
			case "user_changed":
				cfg.EgressRules[0].UserId++
			case "epoch_changed":
				cfg.EgressRules[0].QuotaEpoch++
			case "expired":
				cfg.EgressRules[0].ExpiresUnix = time.Now().Add(-time.Second).Unix()
			case "node_disabled":
				cfg.Node.Enabled = false
			case "exit_disabled":
				cfg.Node.TunnelExitEnabled = false
			}
			if mode != "offline_expiry" {
				cfg.Revision++
				if err = engine.Apply(cfg); err != nil {
					t.Fatal(err)
				}
				// The wall clock in tunnel authorization may trail by one refresh.
				if mode == "expired" {
					time.Sleep(2 * wallClockRefresh)
				}
				if _, err := stream.Write([]byte("after")); err == nil {
					select {
					case got := <-received:
						t.Fatalf("datagram %q reached the target after revocation", got)
					case <-time.After(300 * time.Millisecond):
					}
				}
			}
			stream.SetReadDeadline(time.Now().Add(4 * time.Second))
			buf := make([]byte, 64)
			for {
				n, err := stream.Read(buf)
				if err == nil {
					if mode == "offline_expiry" {
						continue
					}
					t.Fatalf("revoked association delivered %q", buf[:n])
				}
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					t.Fatal("revoked association stayed open")
				}
				break
			}
		})
	}
}
