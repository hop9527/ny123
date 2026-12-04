package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/udpot"
)

// errTargetDenied mirrors the dialer's policy refusal for a target the exit may
// not reach, including when the bridge would dial it instead.
var errTargetDenied = errors.New("target rejected by administrator network policy")

// udpOverTCPBridge returns the bridge configuration this exit should send UDP
// targets through, or nil when the panel did not enable one.
func (e *Engine) udpOverTCPBridge() *pb.UDPOverTCPConfig {
	node := e.node.Load()
	if node == nil {
		return nil
	}
	cfg := node.GetUdpOverTcp()
	if cfg == nil || !cfg.GetEnabled() || cfg.GetHost() == "" || cfg.GetPort() < 1 || len(cfg.GetToken()) < 16 {
		return nil
	}
	return cfg
}

// dialUDPOverTCP opens one UDP-over-TCP session to the bridge for target. The
// returned connection carries datagrams, and reports the real target as its
// remote address so the periodic target policy check keeps watching it.
func (e *Engine) dialUDPOverTCP(ctx context.Context, cfg *pb.UDPOverTCPConfig, target string) (net.Conn, error) {
	if err := e.targetAddressAllowed(ctx, target); err != nil {
		return nil, err
	}
	conn, err := udpot.Dial(ctx, udpot.Config{
		Host:       cfg.GetHost(),
		Port:       int(cfg.GetPort()),
		Token:      cfg.GetToken(),
		TLS:        cfg.GetTls(),
		ServerName: cfg.GetServerName(),
		Insecure:   cfg.GetInsecure(),
	}, target)
	if err != nil {
		return nil, err
	}
	if address, err := netip.ParseAddrPort(target); err == nil {
		conn.SetRemoteAddr(net.UDPAddrFromAddrPort(address))
	}
	return conn, nil
}

// targetAddressAllowed applies the administrator target policy to an address
// the dialer will not resolve, because the bridge connects instead. A hostname
// is resolved here so every address it names is checked, as the dialer checks
// the address it selected.
func (e *Engine) targetAddressAllowed(ctx context.Context, address string) error {
	policy := e.targetPolicy.Load()
	if policy == nil {
		return nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return errTargetDenied
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if policy.Denied(ip) {
			return errTargetDenied
		}
		return nil
	}
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", host, err)
	}
	if len(addresses) == 0 {
		return errTargetDenied
	}
	for _, ip := range addresses {
		if policy.Denied(ip) {
			return errTargetDenied
		}
	}
	return nil
}
