package control

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	pb "github.com/nekopass/nekopass/internal/protocol"
)

// UDPOverTCPConfig is an exit's UDP-over-TCP bridge: where the bridge listens,
// the secret that authenticates the exit to it, and whether a failure falls
// back to native datagrams. It is stored per node in nodes.udp_over_tcp.
type UDPOverTCPConfig struct {
	Enabled        bool   `json:"enabled"`
	Host           string `json:"host"`
	Port           int    `json:"port"`
	Token          string `json:"token"`
	TLS            bool   `json:"tls"`
	ServerName     string `json:"server_name"`
	Insecure       bool   `json:"insecure"`
	FallbackDirect bool   `json:"fallback_direct"`
}

// DefaultUDPOverTCP is the state of a node that never configured a bridge.
func DefaultUDPOverTCP() UDPOverTCPConfig {
	return UDPOverTCPConfig{Port: 8443}
}

// Proto is the configuration an Agent receives. A disabled bridge is still
// described, so switching it off reaches a node that already has one.
func (c UDPOverTCPConfig) Proto() *pb.UDPOverTCPConfig {
	return &pb.UDPOverTCPConfig{Enabled: c.Enabled, Host: c.Host, Port: int32(c.Port), Token: c.Token, Tls: c.TLS, ServerName: c.ServerName, Insecure: c.Insecure, FallbackDirect: c.FallbackDirect}
}

// normalize trims and validates the settings, minting a token when the
// administrator enabled a bridge without one.
func (c *UDPOverTCPConfig) normalize() error {
	c.Host = strings.TrimSpace(c.Host)
	c.Token = strings.TrimSpace(c.Token)
	c.ServerName = strings.TrimSpace(c.ServerName)
	if !c.Enabled {
		return nil
	}
	if c.Host == "" || len(c.Host) > 255 || !validBridgeHost(c.Host) {
		return errors.New("UDP over TCP 落地桥地址须为域名或 IP")
	}
	if c.Port < 1 || c.Port > 65535 {
		return errors.New("UDP over TCP 落地桥端口须为 1–65535")
	}
	if c.Token == "" {
		c.Token = Secret()
	}
	if len(c.Token) < 16 || len(c.Token) > 128 || strings.ContainsAny(c.Token, " \t\r\n") {
		return errors.New("UDP over TCP 落地桥密钥须为 16–128 位且不含空白")
	}
	if len(c.ServerName) > 255 {
		return errors.New("UDP over TCP 落地桥 SNI 不能超过 255 个字符")
	}
	return nil
}

// validBridgeHost accepts a hostname or an IP literal, never a URL or a value
// carrying a port: the port is a separate field.
func validBridgeHost(host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	if net.ParseIP(host) != nil {
		return true
	}
	if strings.ContainsAny(host, " :/\t\r\n") || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		for _, r := range label {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
				continue
			}
			return false
		}
	}
	return true
}

// BridgeAddress is where the exit connects, for display in the panel.
func (c UDPOverTCPConfig) BridgeAddress() string {
	if !c.Enabled || c.Host == "" {
		return ""
	}
	return net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
}

// loadUDPOverTCP reads a node's stored bridge configuration.
func loadUDPOverTCP(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id int64, dst *UDPOverTCPConfig) error {
	var raw []byte
	if err := db.QueryRow(ctx, "SELECT udp_over_tcp FROM nodes WHERE id=$1", id).Scan(&raw); err != nil {
		return err
	}
	*dst = DefaultUDPOverTCP()
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

// appendUDPOverTCPControl sends the node its bridge configuration. Agents
// older than the capability never receive it; the panel reports them as
// needing an upgrade instead.
func appendUDPOverTCPControl(ctx context.Context, tx pgx.Tx, nodeID int64, out *pb.ControlMessage) error {
	if out.Node == nil {
		return nil
	}
	var cfg UDPOverTCPConfig
	if err := loadUDPOverTCP(ctx, tx, nodeID, &cfg); err != nil {
		return err
	}
	out.Node.UdpOverTcp = cfg.Proto()
	return nil
}
