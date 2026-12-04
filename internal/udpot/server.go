package udpot

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ServerConfig configures the bridge that turns UDP-over-TCP streams back into
// datagrams next to the target.
type ServerConfig struct {
	// Token is the shared secret the exit proves during the handshake.
	Token string
	// Allow restricts the targets the bridge may reach. Empty allows any
	// target; a bridge on the landing server usually limits this to the
	// services it fronts.
	Allow []netip.Prefix
	// MaxSessions bounds concurrent sessions; zero uses 4096.
	MaxSessions int
	// IdleTimeout closes a session that moved nothing for this long; zero uses
	// DefaultIdleTimeout.
	IdleTimeout time.Duration
	// HandshakeTimeout bounds the handshake; zero uses
	// DefaultHandshakeTimeout.
	HandshakeTimeout time.Duration
	// TLSConfig terminates TLS in front of the handshake. Nil serves plain
	// TCP.
	TLSConfig *tls.Config
}

// Server is a running or runnable UDP-over-TCP bridge.
type Server struct {
	cfg      ServerConfig
	allow    []netip.Prefix
	active   atomic.Int64
	total    atomic.Int64
	mu       sync.Mutex
	sessions map[net.Conn]struct{}
	closed   bool
	wg       sync.WaitGroup
}

// NewServer validates a configuration and returns a bridge.
func NewServer(cfg ServerConfig) (*Server, error) {
	if len(cfg.Token) < 16 {
		return nil, errors.New("udp over tcp bridge token must be at least 16 characters")
	}
	if cfg.MaxSessions < 0 {
		return nil, errors.New("udp over tcp bridge session limit is negative")
	}
	if cfg.MaxSessions == 0 {
		cfg.MaxSessions = 4096
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = DefaultIdleTimeout
	}
	if cfg.HandshakeTimeout <= 0 {
		cfg.HandshakeTimeout = DefaultHandshakeTimeout
	}
	return &Server{cfg: cfg, allow: cfg.Allow, sessions: map[net.Conn]struct{}{}}, nil
}

// Active is the number of sessions currently relayed.
func (s *Server) Active() int64 { return s.active.Load() }

// Total is the number of sessions accepted since start.
func (s *Server) Total() int64 { return s.total.Load() }

// Listen binds the bridge address with TCP keepalive enabled, so a vanished
// exit is noticed without waiting for a datagram.
func (s *Server) Listen(address string) (net.Listener, error) {
	return net.Listen("tcp", address)
}

// Serve accepts sessions until ctx ends or the listener closes.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	stop := context.AfterFunc(ctx, func() { _ = ln.Close() })
	defer stop()
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				s.Close()
				return nil
			default:
			}
			s.Close()
			return err
		}
		if !s.track(conn) {
			_ = conn.Close()
			continue
		}
		if tcp, ok := conn.(*net.TCPConn); ok {
			_ = tcp.SetKeepAlive(true)
			_ = tcp.SetKeepAlivePeriod(30 * time.Second)
		}
		if s.active.Load() >= int64(s.cfg.MaxSessions) {
			s.rejectOverloaded(conn)
			s.untrack(conn)
			_ = conn.Close()
			continue
		}
		s.total.Add(1)
		s.active.Add(1)
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer s.active.Add(-1)
			defer s.untrack(conn)
			defer conn.Close()
			stopSession := context.AfterFunc(ctx, func() { _ = conn.Close() })
			defer stopSession()
			s.handle(conn)
		}()
	}
}

// Close stops accepting and closes every session.
func (s *Server) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	open := make([]net.Conn, 0, len(s.sessions))
	for conn := range s.sessions {
		open = append(open, conn)
	}
	s.mu.Unlock()
	for _, conn := range open {
		_ = conn.Close()
	}
	s.wg.Wait()
}

func (s *Server) track(conn net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.sessions[conn] = struct{}{}
	return true
}

func (s *Server) untrack(conn net.Conn) {
	s.mu.Lock()
	delete(s.sessions, conn)
	s.mu.Unlock()
}

// rejectOverloaded proves the token before saying the bridge is full, so an
// unauthenticated scanner learns nothing from the status byte.
func (s *Server) rejectOverloaded(conn net.Conn) {
	_ = conn.SetDeadline(time.Now().Add(s.cfg.HandshakeTimeout))
	stream, err := s.secure(conn)
	if err != nil {
		return
	}
	_, nonce, err := readRequest(stream, s.cfg.Token)
	if err != nil {
		return
	}
	_ = writeReply(stream, s.cfg.Token, nonce, StatusOverloaded)
}

// handle authenticates one session and relays it. Cancelling ctx, or the
// caller closing conn, ends the session.
func (s *Server) handle(conn net.Conn) {
	_ = conn.SetDeadline(time.Now().Add(s.cfg.HandshakeTimeout))
	stream, err := s.secure(conn)
	if err != nil {
		return
	}
	target, nonce, err := readRequest(stream, s.cfg.Token)
	if err != nil {
		if errors.Is(err, ErrAuth) {
			_ = writeReply(stream, s.cfg.Token, nonce, StatusAuthFailed)
		}
		return
	}
	address, err := resolveTarget(target)
	if err != nil {
		_ = writeReply(stream, s.cfg.Token, nonce, StatusTargetDenied)
		return
	}
	if !s.allowed(address) {
		_ = writeReply(stream, s.cfg.Token, nonce, StatusTargetDenied)
		return
	}
	socket, err := net.DialUDP("udp", nil, address)
	if err != nil {
		_ = writeReply(stream, s.cfg.Token, nonce, StatusDialFailed)
		return
	}
	if err = writeReply(stream, s.cfg.Token, nonce, StatusOK); err != nil {
		socket.Close()
		return
	}
	_ = conn.SetDeadline(time.Time{})
	slog.Debug("udp over tcp session open", "remote", conn.RemoteAddr().String(), "target", target)
	newSession(stream, socket, s.cfg.IdleTimeout).run()
	slog.Debug("udp over tcp session closed", "remote", conn.RemoteAddr().String(), "target", target)
}

// secure terminates TLS when the bridge is configured with a certificate.
func (s *Server) secure(conn net.Conn) (net.Conn, error) {
	if s.cfg.TLSConfig == nil {
		return conn, nil
	}
	secured := tls.Server(conn, s.cfg.TLSConfig)
	timeout := s.cfg.HandshakeTimeout
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := secured.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	return secured, nil
}

// resolveTarget parses "host:port" and resolves it once, so the allowlist
// checks the address the socket will actually use.
func resolveTarget(target string) (*net.UDPAddr, error) {
	if strings.TrimSpace(target) != target || len(target) == 0 || len(target) > 512 {
		return nil, errors.New("invalid udp over tcp target")
	}
	host, port, err := net.SplitHostPort(target)
	if err != nil || host == "" {
		return nil, errors.New("invalid udp over tcp target")
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return nil, errors.New("invalid udp over tcp target port")
	}
	return net.ResolveUDPAddr("udp", target)
}

func (s *Server) allowed(address *net.UDPAddr) bool {
	if len(s.allow) == 0 {
		return true
	}
	ip, ok := netip.AddrFromSlice(address.IP)
	if !ok {
		return false
	}
	ip = ip.Unmap()
	for _, prefix := range s.allow {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}
