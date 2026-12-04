// Package bridgecmd runs the UDP-over-TCP bridge from the panel or agent
// binary, so the landing server needs no separate program.
package bridgecmd

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/nekopass/nekopass/internal/udpot"
)

// Options are the bridge flags shared by both binaries.
type Options struct {
	Listen      string
	Token       string
	Allow       []string
	MaxSessions int
	IdleSeconds int
	TLSCert     string
	TLSKey      string
}

// Run serves the bridge until ctx ends.
func Run(ctx context.Context, opt Options) error {
	settings, err := settings(opt)
	if err != nil {
		return err
	}
	server, err := udpot.NewServer(settings)
	if err != nil {
		return err
	}
	ln, err := server.Listen(opt.Listen)
	if err != nil {
		return err
	}
	defer ln.Close()
	secure := settings.TLSConfig != nil
	slog.Info("udp over tcp bridge ready", "listen", ln.Addr().String(), "tls", secure, "max_sessions", effectiveMaxSessions(opt.MaxSessions), "allow", opt.Allow)
	err = server.Serve(ctx, ln)
	slog.Info("udp over tcp bridge stopped", "sessions", server.Total())
	return err
}

func settings(opt Options) (udpot.ServerConfig, error) {
	if len(opt.Token) < 16 {
		return udpot.ServerConfig{}, errors.New("udp over tcp bridge token must be at least 16 characters")
	}
	if opt.Listen == "" {
		return udpot.ServerConfig{}, errors.New("udp over tcp bridge listen address is empty")
	}
	allow, err := parseAllow(opt.Allow)
	if err != nil {
		return udpot.ServerConfig{}, err
	}
	settings := udpot.ServerConfig{Token: opt.Token, Allow: allow, MaxSessions: opt.MaxSessions}
	if opt.IdleSeconds > 0 {
		settings.IdleTimeout = time.Duration(opt.IdleSeconds) * time.Second
	}
	if opt.TLSCert != "" || opt.TLSKey != "" {
		if opt.TLSCert == "" || opt.TLSKey == "" {
			return udpot.ServerConfig{}, errors.New("udp over tcp bridge needs both a certificate and its key, or neither")
		}
		pair, err := tls.LoadX509KeyPair(opt.TLSCert, opt.TLSKey)
		if err != nil {
			return udpot.ServerConfig{}, fmt.Errorf("udp over tcp bridge certificate: %w", err)
		}
		settings.TLSConfig = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	}
	return settings, nil
}

// parseAllow turns comma-separated CIDRs into prefixes. A bare IP becomes a
// single-address prefix so an operator can list targets without memorising
// prefix lengths.
func parseAllow(values []string) ([]netip.Prefix, error) {
	var prefixes []netip.Prefix
	for _, value := range values {
		for _, field := range strings.Split(value, ",") {
			field = strings.TrimSpace(field)
			if field == "" {
				continue
			}
			if prefix, err := netip.ParsePrefix(field); err == nil {
				prefixes = append(prefixes, prefix.Masked())
				continue
			}
			address, err := netip.ParseAddr(field)
			if err != nil {
				return nil, fmt.Errorf("udp over tcp bridge allow entry %q is not a CIDR or address", field)
			}
			prefixes = append(prefixes, netip.PrefixFrom(address.Unmap(), address.Unmap().BitLen()))
		}
	}
	return prefixes, nil
}

func effectiveMaxSessions(value int) int {
	if value <= 0 {
		return 4096
	}
	return value
}

// ListenHost returns the host part of the configured listen address, which the
// caller logs when the wildcard address hides the real interface.
func ListenHost(address string) string {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return address
	}
	return host
}
