package agent

import (
	"testing"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

// An exit configured for HTTP/3 already owns the UDP socket on its listen port.
// A second UDP listener next to it cannot bind, and the bind error would fail
// the whole configuration sync, so HTTP/3 must suppress it.
func TestUDPTunnelProtocolYieldsToHTTP3(t *testing.T) {
	node := &pb.NodeConfig{
		Enabled:           true,
		TunnelExitEnabled: true,
		TunnelProtocol:    "tls_h3",
		TunnelUdpProtocol: "plain_udp",
	}
	if got := udpTunnelProtocol(node); got != "" {
		t.Fatalf("HTTP/3 must hold the only UDP socket, got %q", got)
	}
	if got := tcpTunnelProtocol(node); got != "tls_h3" {
		t.Fatalf("HTTP/3 is still the node's tunnel, got %q", got)
	}
}

// Without HTTP/3 the second UDP transport is what carries UDP rules.
func TestUDPTunnelProtocolStillHonoursAConfiguredUDP(t *testing.T) {
	node := &pb.NodeConfig{
		Enabled:           true,
		TunnelExitEnabled: true,
		TunnelProtocol:    "plain_tcp",
		TunnelUdpProtocol: "plain_udp",
	}
	if got := udpTunnelProtocol(node); got != "plain_udp" {
		t.Fatalf("a TCP tunnel still serves its UDP transport, got %q", got)
	}
}
