package agent

import (
	"context"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"google.golang.org/protobuf/proto"
)

func udpEchoServer(t *testing.T) *net.UDPConn {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = conn.WriteToUDP(buf[:n], from)
		}
	}()
	return conn
}

func tcpEchoServer(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, e := ln.Accept()
			if e != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	return ln
}

// dualTunnelEngine reserves one port and starts an exit that serves plain_tcp
// and plain_udp side by side on it.
func dualTunnelEngine(t *testing.T, name string) (*Engine, *pb.ControlMessage, int) {
	t.Helper()
	reservation, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := reservation.Addr().(*net.TCPAddr).Port
	reservation.Close()
	state, err := OpenState(filepath.Join(t.TempDir(), name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { state.Close() })
	engine, err := NewEngine(state, 100)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { engine.Close() })
	secret := strings.Repeat("b", 64)
	config := &pb.ControlMessage{
		Revision: 1,
		Node: &pb.NodeConfig{
			NodeId: 3, Enabled: true, TunnelExitEnabled: true,
			TunnelProtocol: "plain_tcp", TunnelUdpProtocol: "plain_udp",
			TunnelListenHost: "127.0.0.1", TunnelListenPort: int32(port), MaxConnections: 100,
		},
		TunnelLinks: []*pb.TunnelLink{{IngressNodeId: 2, Token: secret}},
	}
	return engine, config, port
}

// An exit publishes a UDP tunnel next to its TCP one on the same port, and both
// transports serve their own rules without interfering.
func TestTunnelServesTCPAndUDPOnSamePort(t *testing.T) {
	tcpTarget := tcpEchoServer(t)
	udpTarget := udpEchoServer(t)
	engine, config, port := dualTunnelEngine(t, "dual.db")
	secret := config.TunnelLinks[0].Token
	tcpRule := &pb.Rule{Id: 21, IngressNodeId: 2, EgressNodeId: 3, TunnelHost: "127.0.0.1", TunnelPort: int32(port), TunnelToken: secret, TunnelProtocol: "plain_tcp", Targets: []string{tcpTarget.Addr().String()}, Balance: "random"}
	udpRule := &pb.Rule{Id: 22, IngressNodeId: 2, EgressNodeId: 3, TunnelHost: "127.0.0.1", TunnelPort: int32(port), TunnelToken: secret, TunnelProtocol: "plain_udp", Targets: []string{udpTarget.LocalAddr().String()}, Balance: "random"}
	config.EgressRules = []*pb.EgressRule{
		{RuleId: 21, IngressNodeId: 2, Protocol: "tcp", Targets: []string{tcpTarget.Addr().String()}},
		{RuleId: 22, IngressNodeId: 2, Protocol: "udp", Targets: []string{udpTarget.LocalAddr().String()}},
	}
	if err := engine.Apply(config); err != nil {
		t.Fatal(err)
	}
	if engine.tunnel == nil {
		t.Fatal("TCP tunnel missing")
	}
	if engine.nativeUDP == nil {
		t.Fatal("UDP tunnel missing next to the TCP one")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tcpRuntime := newRuleRuntime(tcpRule)
	tcpRuntime.configureNode(config.Node)
	conn, release, err := tcpRuntime.dial(ctx)
	if err != nil {
		t.Fatal("TCP tunnel dial failed:", err)
	}
	if _, err = conn.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err = io.ReadFull(conn, buf); err != nil || string(buf) != "hello" {
		t.Fatal("TCP tunnel did not relay bytes", string(buf), err)
	}
	conn.Close()
	release()

	datagram, err := dialNativeDatagram(ctx, ctx, udpRule, udpRule.Targets[0], &engine.udpQueued)
	if err != nil {
		t.Fatal("UDP tunnel dial failed:", err)
	}
	defer datagram.Close()
	if _, err = datagram.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	_ = datagram.SetReadDeadline(time.Now().Add(5 * time.Second))
	reply := make([]byte, 4)
	if _, err = io.ReadFull(datagram, reply); err != nil || string(reply) != "ping" {
		t.Fatal("UDP tunnel did not relay bytes", string(reply), err)
	}

	// A UDP-only setting change rebuilds that listener and leaves the TCP one
	// untouched: the two transports are configured independently.
	tcpListener := engine.tunnel
	changed := proto.Clone(config).(*pb.ControlMessage)
	changed.Revision = 2
	changed.Node.UdpIdleTimeoutSeconds = 90
	if err = engine.Apply(changed); err != nil {
		t.Fatal(err)
	}
	if engine.tunnel != tcpListener {
		t.Fatal("TCP tunnel was rebuilt by a UDP-only change")
	}
	if engine.nativeUDP == nil {
		t.Fatal("UDP tunnel missing after reload")
	}
	if engine.nativeUDP.node.GetUdpIdleTimeoutSeconds() != 90 {
		t.Fatal("UDP tunnel did not pick up the new idle timeout")
	}
}

// Dropping tunnel_udp_protocol stops the UDP listener and keeps the TCP tunnel.
func TestTunnelStopsUDPWhenProtocolCleared(t *testing.T) {
	tcpTarget := tcpEchoServer(t)
	engine, config, _ := dualTunnelEngine(t, "dual-clear.db")
	config.EgressRules = []*pb.EgressRule{{RuleId: 31, IngressNodeId: 2, Targets: []string{tcpTarget.Addr().String()}}}
	if err := engine.Apply(config); err != nil {
		t.Fatal(err)
	}
	if engine.nativeUDP == nil || engine.tunnel == nil {
		t.Fatal("both tunnels should run")
	}
	tcpListener := engine.tunnel
	cleared := proto.Clone(config).(*pb.ControlMessage)
	cleared.Revision = 2
	cleared.Node.TunnelUdpProtocol = ""
	if err := engine.Apply(cleared); err != nil {
		t.Fatal(err)
	}
	if engine.nativeUDP != nil {
		t.Fatal("UDP tunnel still running after tunnel_udp_protocol was cleared")
	}
	if engine.tunnel != tcpListener {
		t.Fatal("TCP tunnel was rebuilt when only the UDP tunnel stopped")
	}
}
