package udpot

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"strconv"
	"time"
)

// Config names the bridge an exit sends UDP through.
type Config struct {
	Host       string
	Port       int
	Token      string
	TLS        bool
	ServerName string
	Insecure   bool
	// HandshakeTimeout bounds connect plus handshake; zero uses
	// DefaultHandshakeTimeout.
	HandshakeTimeout time.Duration
}

// Validate reports whether the configuration can reach a bridge.
func (c Config) Validate() error {
	if c.Host == "" {
		return errors.New("udp over tcp bridge host is empty")
	}
	if c.Port < 1 || c.Port > 65535 {
		return errors.New("udp over tcp bridge port is out of range")
	}
	if len(c.Token) < 16 {
		return errors.New("udp over tcp bridge token must be at least 16 characters")
	}
	return nil
}

// Address is the bridge's TCP address.
func (c Config) Address() string {
	return net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
}

// Dial opens one UDP-over-TCP session for a single target. The returned
// connection carries datagrams, one per Read and Write.
func Dial(ctx context.Context, cfg Config, target string) (*Conn, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	timeout := cfg.HandshakeTimeout
	if timeout <= 0 {
		timeout = DefaultHandshakeTimeout
	}
	handshakeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	dialer := net.Dialer{KeepAlive: 30 * time.Second}
	raw, err := dialer.DialContext(handshakeCtx, "tcp", cfg.Address())
	if err != nil {
		return nil, err
	}
	success := false
	defer func() {
		if !success {
			raw.Close()
		}
	}()
	stop := context.AfterFunc(handshakeCtx, func() { raw.Close() })
	defer stop()
	var stream net.Conn = raw
	if cfg.TLS {
		serverName := cfg.ServerName
		if serverName == "" {
			serverName = cfg.Host
		}
		secured := tls.Client(raw, &tls.Config{ServerName: serverName, MinVersion: tls.VersionTLS12, InsecureSkipVerify: cfg.Insecure})
		if err = secured.HandshakeContext(handshakeCtx); err != nil {
			return nil, err
		}
		stream = secured
	}
	if deadline, ok := handshakeCtx.Deadline(); ok {
		_ = stream.SetDeadline(deadline)
	}
	nonce, err := NewNonce()
	if err != nil {
		return nil, err
	}
	if err = writeRequest(stream, cfg.Token, nonce, target); err != nil {
		return nil, err
	}
	if err = readReply(stream, cfg.Token, nonce); err != nil {
		return nil, err
	}
	_ = stream.SetDeadline(time.Time{})
	success = true
	return NewConn(stream), nil
}
