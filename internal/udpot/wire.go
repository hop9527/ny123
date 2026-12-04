// Package udpot carries UDP datagrams over a TCP connection ("UDP over TCP").
//
// A relay exit uses it to reach a landing server whose path is throttled for
// native UDP: the exit opens one TCP (optionally TLS) connection per UDP
// session, and a small bridge next to the target unwraps the stream back into
// UDP datagrams. The bridge is run with `nekopass --mode udpot-bridge`.
package udpot

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

const (
	// Version is the wire version this package speaks. A bridge refuses any
	// other value instead of guessing.
	Version byte = 1

	// MaxDatagram is the largest UDP payload IPv4 can carry.
	MaxDatagram = 65507

	// StatusOK, StatusAuthFailed and the rest are the handshake answers the
	// bridge sends before any datagram moves.
	StatusOK           byte = 0
	StatusAuthFailed   byte = 1
	StatusDialFailed   byte = 2
	StatusTargetDenied byte = 3
	StatusOverloaded   byte = 4

	// DefaultIdleTimeout closes a session that moved nothing for this long.
	// Hysteria2 and QUIC keep their flows alive well inside it.
	DefaultIdleTimeout = 120 * time.Second

	// DefaultHandshakeTimeout bounds the handshake, so a scanner that opens a
	// connection and says nothing cannot hold a session slot.
	DefaultHandshakeTimeout = 8 * time.Second
)

const (
	magic       = "NPUT"
	nonceSize   = 16
	proofSize   = sha256.Size
	requestHead = len(magic) + 2 + nonceSize + proofSize + 2
	replySize   = 1 + proofSize
	frameHeader = 4
)

const (
	openLabel  = "nekopass/udpot/v1/open|"
	replyLabel = "nekopass/udpot/v1/reply|"
)

var (
	// ErrAuth means the bridge refused the shared token.
	ErrAuth = errors.New("udp over tcp bridge rejected the token")

	// ErrTarget means the bridge could not open the UDP target.
	ErrTarget = errors.New("udp over tcp bridge could not reach the target")

	// ErrDenied means the bridge's own allowlist refused the target.
	ErrDenied = errors.New("udp over tcp bridge denied the target")

	// ErrOverloaded means the bridge has no free session slot.
	ErrOverloaded = errors.New("udp over tcp bridge is full")
)

// StatusError maps a handshake status byte to an error, nil for OK.
func StatusError(status byte) error {
	switch status {
	case StatusOK:
		return nil
	case StatusAuthFailed:
		return ErrAuth
	case StatusDialFailed:
		return ErrTarget
	case StatusTargetDenied:
		return ErrDenied
	case StatusOverloaded:
		return ErrOverloaded
	}
	return fmt.Errorf("udp over tcp bridge answered status %d", status)
}

func openProof(token string, nonce []byte, target string) []byte {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte(openLabel))
	mac.Write(nonce)
	mac.Write([]byte("|"))
	mac.Write([]byte(target))
	return mac.Sum(nil)
}

func replyProof(token string, nonce []byte, status byte) []byte {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte(replyLabel))
	mac.Write(nonce)
	mac.Write([]byte{status})
	return mac.Sum(nil)
}

// writeRequest frames the handshake a client sends: magic, version, a nonce,
// a proof over the requested target and its length-prefixed name.
func writeRequest(w io.Writer, token string, nonce []byte, target string) error {
	if len(target) == 0 || len(target) > 512 {
		return errors.New("udp over tcp target is empty or too long")
	}
	buf := make([]byte, 0, requestHead+len(target))
	buf = append(buf, magic...)
	buf = append(buf, Version, 0)
	buf = append(buf, nonce...)
	buf = append(buf, openProof(token, nonce, target)...)
	buf = binary.BigEndian.AppendUint16(buf, uint16(len(target)))
	buf = append(buf, target...)
	_, err := w.Write(buf)
	return err
}

// readRequest parses a handshake and verifies its proof. It answers with the
// nonce so the caller can prove its own identity in the reply.
func readRequest(r io.Reader, token string) (target string, nonce []byte, err error) {
	head := make([]byte, requestHead)
	if _, err = io.ReadFull(r, head); err != nil {
		return "", nil, err
	}
	if string(head[:len(magic)]) != magic {
		return "", nil, errors.New("not a udp over tcp connection")
	}
	if head[len(magic)] != Version {
		return "", nil, fmt.Errorf("unsupported udp over tcp version %d", head[len(magic)])
	}
	offset := len(magic) + 2
	nonce = append([]byte(nil), head[offset:offset+nonceSize]...)
	proof := head[offset+nonceSize : offset+nonceSize+proofSize]
	size := int(binary.BigEndian.Uint16(head[requestHead-2:]))
	if size == 0 || size > 512 {
		return "", nil, errors.New("udp over tcp target is empty or too long")
	}
	name := make([]byte, size)
	if _, err = io.ReadFull(r, name); err != nil {
		return "", nil, err
	}
	target = string(name)
	if !hmac.Equal(proof, openProof(token, nonce, target)) {
		return "", nonce, ErrAuth
	}
	return target, nonce, nil
}

func writeReply(w io.Writer, token string, nonce []byte, status byte) error {
	buf := make([]byte, 0, replySize)
	buf = append(buf, status)
	buf = append(buf, replyProof(token, nonce, status)...)
	_, err := w.Write(buf)
	return err
}

func readReply(r io.Reader, token string, nonce []byte) error {
	buf := make([]byte, replySize)
	if _, err := io.ReadFull(r, buf); err != nil {
		return err
	}
	status := buf[0]
	if !hmac.Equal(buf[1:], replyProof(token, nonce, status)) {
		// The peer answered without holding the token, or a wrong token made
		// the proofs disagree. Both mean the same to the caller: the pair did
		// not authenticate, and nothing after this point can be trusted.
		return fmt.Errorf("%w: reply proof mismatch", ErrAuth)
	}
	return StatusError(status)
}

// Conn is a datagram-preserving stream. Every Write becomes one UDP datagram
// and every Read returns exactly one.
type Conn struct {
	conn      net.Conn
	readMu    sync.Mutex
	writeMu   sync.Mutex
	readHead  [frameHeader]byte
	writeHead [frameHeader]byte
	// remote overrides RemoteAddr with the datagram target, so a caller that
	// polices the peer address keeps seeing the target instead of the bridge.
	remote net.Addr
}

// SetRemoteAddr reports addr as this connection's remote address.
func (c *Conn) SetRemoteAddr(addr net.Addr) { c.remote = addr }

// NewConn wraps an established, authenticated stream.
func NewConn(conn net.Conn) *Conn { return &Conn{conn: conn} }

// Read returns the next datagram. The buffer must hold the whole datagram:
// a short buffer reports an error instead of silently truncating a packet.
func (c *Conn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	if _, err := io.ReadFull(c.conn, c.readHead[:]); err != nil {
		return 0, err
	}
	size := binary.BigEndian.Uint32(c.readHead[:])
	if size == 0 || size > MaxDatagram {
		return 0, errors.New("udp over tcp frame length out of range")
	}
	if int(size) > len(p) {
		// Drain the frame so the stream stays usable is not possible here
		// without a matching buffer; treat it as fatal like a framing error.
		return 0, errors.New("udp over tcp datagram buffer too small")
	}
	return io.ReadFull(c.conn, p[:size])
}

// Write sends one datagram, prefixed with its length.
func (c *Conn) Write(p []byte) (int, error) {
	if len(p) > MaxDatagram {
		return 0, errors.New("udp over tcp datagram too large")
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	binary.BigEndian.PutUint32(c.writeHead[:], uint32(len(p)))
	if _, err := c.conn.Write(c.writeHead[:]); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	if _, err := c.conn.Write(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *Conn) Close() error        { return c.conn.Close() }
func (c *Conn) LocalAddr() net.Addr { return c.conn.LocalAddr() }
func (c *Conn) RemoteAddr() net.Addr {
	if c.remote != nil {
		return c.remote
	}
	return c.conn.RemoteAddr()
}
func (c *Conn) SetDeadline(t time.Time) error      { return c.conn.SetDeadline(t) }
func (c *Conn) SetReadDeadline(t time.Time) error  { return c.conn.SetReadDeadline(t) }
func (c *Conn) SetWriteDeadline(t time.Time) error { return c.conn.SetWriteDeadline(t) }

// NewNonce returns a fresh handshake nonce.
func NewNonce() ([]byte, error) {
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return nonce, nil
}
