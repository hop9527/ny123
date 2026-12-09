package agent

import (
	"net"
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

// Switching an exit off HTTP/3 puts a UDP tunnel on the same host and port.
// configureTunnel releases the HTTP/3 listener before that bind, and the
// release has to be synchronous — an async close made this exact switch fail
// with "listen udp <host>:<port>: bind: address already in use".
func TestH3ListenerCloseFreesTheUDPPortForTheUDPTunnel(t *testing.T) {
	addr, err := net.ResolveUDPAddr("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	udp, err := net.ListenUDP("udp", addr)
	if err != nil {
		t.Fatal(err)
	}
	bound := udp.LocalAddr().String()
	listener := &h3Listener{udp: udp}
	listener.Close()

	rebound, err := net.ListenUDP("udp", udp.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatalf("HTTP/3 did not release %s for the UDP tunnel: %v", bound, err)
	}
	rebound.Close()
}

// Close must tolerate a listener that startH3 only half built.
func TestH3ListenerCloseToleratesPartialConstruction(t *testing.T) {
	(&h3Listener{}).Close()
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
