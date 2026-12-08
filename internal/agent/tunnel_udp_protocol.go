package agent

import (
	"errors"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/tunnel"
	"google.golang.org/protobuf/proto"
)

// udpTunnelProtocol reports the transport an exit serves over UDP. An exit may
// publish a second tunnel next to its TCP one (NodeConfig.tunnel_udp_protocol),
// and UDP rules then reach it on the same host and port with a UDP protocol.
// Without that field the older layout stands: a UDP tunnel_protocol alone is
// the UDP tunnel. Empty means no UDP tunnel.
func udpTunnelProtocol(n *pb.NodeConfig) string {
	if n == nil || !n.GetEnabled() || !n.GetTunnelExitEnabled() {
		return ""
	}
	// HTTP/3 already holds the UDP socket on this host and port. A second UDP
	// listener cannot bind, and that failure takes the whole sync down, so the
	// HTTP/3 transport wins and the extra listener is skipped.
	if tunnel.H3(n.GetTunnelProtocol()) {
		return ""
	}
	if configured := n.GetTunnelUdpProtocol(); configured != "" {
		return configured
	}
	if tunnel.UDP(n.GetTunnelProtocol()) {
		return n.GetTunnelProtocol()
	}
	return ""
}

// tcpTunnelProtocol reports the transport an exit serves its TCP tunnel on.
// Empty means this node has no TCP tunnel (a UDP-only layout).
func tcpTunnelProtocol(n *pb.NodeConfig) string {
	if n == nil || !n.GetEnabled() || !n.GetTunnelExitEnabled() {
		return ""
	}
	if tunnel.UDP(n.GetTunnelProtocol()) {
		return ""
	}
	return n.GetTunnelProtocol()
}

// configureUDPTunnel starts, keeps or stops this exit's UDP tunnel. It runs
// before the TCP path in configureTunnel, so an exit can serve both on the same
// port: TCP and UDP listen sockets never collide.
func (e *Engine) configureUDPTunnel(c *pb.ControlMessage) error {
	node := c.GetNode()
	protoName := udpTunnelProtocol(node)
	if protoName == "" {
		e.stopUDPTunnel()
		return nil
	}
	if !tunnel.UDP(protoName) {
		return errors.New("unsupported UDP tunnel protocol")
	}
	if node.GetTunnelListenPort() < 1 || node.GetTunnelListenPort() > 65535 {
		return errors.New("invalid tunnel listen port")
	}
	// A UDP tunnel announced next to a TCP one needs its own protocol stamped
	// into the config the listener keeps, so runtime checks compare like values.
	cfg := node
	if node.GetTunnelUdpProtocol() != "" {
		cfg = proto.Clone(node).(*pb.NodeConfig)
		cfg.TunnelProtocol = protoName
	}
	wantRandom := tunnel.Random(protoName)
	if wantRandom && cfg.GetRandom() == nil {
		return errors.New("UDP tunnel random configuration not synchronized")
	}
	shape := udpTunnelShape(cfg)
	// Tunnel links and egress rules feed the UDP listener's authorization, and
	// a UDP-only exit never reaches the store call further down configureTunnel.
	e.tunnelPolicy.Store(policyOf(c))
	if wantRandom {
		if e.nativeUDP != nil {
			e.nativeUDP.cancel()
			e.nativeUDP.conn.Close()
			e.nativeUDP = nil
		}
		if e.randomUDP != nil {
			if proto.Equal(udpTunnelShape(e.randomUDP.node), shape) {
				return nil
			}
			e.randomUDP.Close()
			e.randomUDP = nil
		}
		return e.startRandomUDP(cfg)
	}
	if e.randomUDP != nil {
		e.randomUDP.Close()
		e.randomUDP = nil
	}
	if e.nativeUDP != nil {
		if proto.Equal(udpTunnelShape(e.nativeUDP.node), shape) {
			return nil
		}
		e.nativeUDP.cancel()
		e.nativeUDP.conn.Close()
		e.nativeUDP = nil
	}
	return e.startNativeUDP(cfg)
}

// stopUDPTunnel closes whichever UDP listener is running.
func (e *Engine) stopUDPTunnel() {
	if e.randomUDP != nil {
		e.randomUDP.Close()
		e.randomUDP = nil
	}
	if e.nativeUDP != nil {
		e.nativeUDP.cancel()
		e.nativeUDP.conn.Close()
		e.nativeUDP = nil
	}
}

// udpTunnelShape copies only the fields a UDP listener depends on, so a change
// to an unrelated node setting (DDNS progress, IP recovery generation) does not
// tear down live UDP associations.
func udpTunnelShape(n *pb.NodeConfig) *pb.NodeConfig {
	if n == nil {
		return nil
	}
	return &pb.NodeConfig{
		NodeId:                n.GetNodeId(),
		TunnelProtocol:        n.GetTunnelProtocol(),
		TunnelListenHost:      n.GetTunnelListenHost(),
		TunnelListenPort:      n.GetTunnelListenPort(),
		UdpIdleTimeoutSeconds: n.GetUdpIdleTimeoutSeconds(),
		Mux:                   n.GetMux(),
		Random:                n.GetRandom(),
		Tls:                   n.GetTls(),
		BrutalEnabled:         n.GetBrutalEnabled(),
		BandwidthUpBps:        n.GetBandwidthUpBps(),
		BandwidthDownBps:      n.GetBandwidthDownBps(),
	}
}
