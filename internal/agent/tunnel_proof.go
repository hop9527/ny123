package agent

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/nekopass/nekopass/internal/padding"
	pb "github.com/nekopass/nekopass/internal/protocol"
)

// The legacy hello starts with a fixed magic and repeats the shared secret in
// clear text. The proof handshake removes both: the secret proves itself with
// an HMAC over a timestamp and a nonce, so it never reaches the wire, and the
// only constant the exit still relies on is the ingress id it must read first
// to find that secret. Everything that follows the id is derived from the key,
// so a third party cannot make the port answer without holding it.
const (
	proofTagSize    = 4
	proofMACSize    = 32
	proofNonceSize  = 16
	proofClockSkew  = 2 * time.Minute
	proofNonceLimit = 1 << 17
	proofHeadSize   = 8 + 8 + proofTagSize + 8 + proofNonceSize + proofMACSize + 2
)

var (
	proofTagLabel   = []byte("nekopass/tunnel/v2/tag|")
	proofHelloLabel = []byte("nekopass/tunnel/v2/hello|")
)

func proofTag(key string, padded bool) [proofTagSize]byte {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write(proofTagLabel)
	if padded {
		mac.Write([]byte("padded"))
	} else {
		mac.Write([]byte("plain"))
	}
	var tag [proofTagSize]byte
	copy(tag[:], mac.Sum(nil))
	return tag
}

// proofHelloMAC binds the proof to every value the exit acts on, so a captured
// handshake cannot be replayed against another rule, target or ingress.
func proofHelloMAC(key string, ingress, rule, stamp int64, nonce [proofNonceSize]byte, target string) [proofMACSize]byte {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write(proofHelloLabel)
	var fixed [8 + 8 + 8 + proofNonceSize + 2]byte
	binary.BigEndian.PutUint64(fixed[0:8], uint64(ingress))
	binary.BigEndian.PutUint64(fixed[8:16], uint64(rule))
	binary.BigEndian.PutUint64(fixed[16:24], uint64(stamp))
	copy(fixed[24:24+proofNonceSize], nonce[:])
	binary.BigEndian.PutUint16(fixed[24+proofNonceSize:], uint16(len(target)))
	mac.Write(fixed[:])
	mac.Write([]byte(target))
	var proof [proofMACSize]byte
	copy(proof[:], mac.Sum(nil))
	return proof
}

// writeProofHello presents the credential without sending it.
func writeProofHello(c net.Conn, r *pb.Rule, target string, padded bool, s *padding.Scheme) error {
	if len(r.TunnelToken) != 64 || len(target) < 1 || len(target) > 512 {
		return errors.New("invalid tunnel configuration")
	}
	var nonce [proofNonceSize]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	stamp := time.Now().Unix()
	b := make([]byte, proofHeadSize+len(target))
	binary.BigEndian.PutUint64(b[0:8], uint64(r.IngressNodeId))
	binary.BigEndian.PutUint64(b[8:16], uint64(r.Id))
	tag := proofTag(r.TunnelToken, padded)
	copy(b[16:20], tag[:])
	binary.BigEndian.PutUint64(b[20:28], uint64(stamp))
	copy(b[28:44], nonce[:])
	proof := proofHelloMAC(r.TunnelToken, r.IngressNodeId, r.Id, stamp, nonce, target)
	copy(b[44:76], proof[:])
	binary.BigEndian.PutUint16(b[76:78], uint16(len(target)))
	copy(b[78:], target)
	if !padded {
		n, err := c.Write(b)
		if err == nil && n != len(b) {
			return io.ErrShortWrite
		}
		return err
	}
	size, err := s.AuthSize()
	if err != nil {
		return err
	}
	b = append(b, make([]byte, 2+size)...)
	binary.BigEndian.PutUint16(b[len(b)-2-size:], uint16(size))
	return writeFullPadding(c, b)
}

// proofHello is an authenticated connection request.
type proofHello struct {
	ingress int64
	rule    int64
	key     string
	target  string
	// conn is the padding wrapper when the hello was authenticated, otherwise
	// the connection the hello arrived on.
	conn net.Conn
}

// readProofHello authenticates a connection whose first eight bytes are the
// ingress id rather than a magic. It returns nil when the request is not one
// this exit can authenticate, which is how an ordinary HTTP probe or a wrong
// key ends.
func (e *Engine) readProofHello(conn net.Conn, head [8]byte, policy *tunnelPolicy) *proofHello {
	ingress := int64(binary.BigEndian.Uint64(head[:]))
	key, linked := policy.links[ingress]
	if !linked || len(key) != 64 {
		return nil
	}
	// Padding is a property of the node, not of the request, so the exit knows
	// which tag to expect before it reads one.
	scheme, err := nodePadding(e.node.Load())
	if err != nil {
		return nil
	}
	padded := scheme != nil
	if padded {
		if _, ok := conn.(*tls.Conn); !ok {
			return nil
		}
	}
	var fixed [8 + proofTagSize + 8 + proofNonceSize + proofMACSize + 2]byte
	if _, err = io.ReadFull(conn, fixed[:]); err != nil {
		return nil
	}
	rule := int64(binary.BigEndian.Uint64(fixed[0:8]))
	want := proofTag(key, padded)
	if subtle.ConstantTimeCompare(fixed[8:8+proofTagSize], want[:]) != 1 {
		return nil
	}
	stamp := int64(binary.BigEndian.Uint64(fixed[12:20]))
	if skew := time.Since(time.Unix(stamp, 0)); skew > proofClockSkew || skew < -proofClockSkew {
		return nil
	}
	var nonce [proofNonceSize]byte
	copy(nonce[:], fixed[20:20+proofNonceSize])
	length := int(binary.BigEndian.Uint16(fixed[len(fixed)-2:]))
	if length < 1 || length > 512 {
		return nil
	}
	buf := make([]byte, length)
	if _, err = io.ReadFull(conn, buf); err != nil {
		return nil
	}
	target := string(buf)
	proof := proofHelloMAC(key, ingress, rule, stamp, nonce, target)
	if subtle.ConstantTimeCompare(fixed[20+proofNonceSize:20+proofNonceSize+proofMACSize], proof[:]) != 1 {
		return nil
	}
	// The proof is valid, so this peer holds the key: only now is its nonce
	// worth recording, and a replay of the same bytes is refused.
	if e.tunnelNonces != nil && !e.tunnelNonces.take(nonce) {
		return nil
	}
	if padded {
		if readAuthPadding(conn, scheme) != nil {
			return nil
		}
		conn = padding.NewConn(conn, scheme)
	}
	return &proofHello{ingress: ingress, rule: rule, key: key, target: target, conn: conn}
}

// tunnelNonceGuard remembers the nonces of accepted proof hellos long enough
// that any replay inside the clock skew is refused.
type tunnelNonceGuard struct {
	mu      sync.Mutex
	seen    map[[proofNonceSize]byte]time.Time
	last    time.Time
	nowFunc func() time.Time
}

func newTunnelNonceGuard() *tunnelNonceGuard {
	return &tunnelNonceGuard{seen: make(map[[proofNonceSize]byte]time.Time, 1024), nowFunc: time.Now}
}

func (g *tunnelNonceGuard) now() time.Time {
	if g.nowFunc != nil {
		return g.nowFunc()
	}
	return time.Now()
}

func (g *tunnelNonceGuard) take(nonce [proofNonceSize]byte) bool {
	now := g.now()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.last.IsZero() || now.Sub(g.last) >= time.Minute {
		g.sweepLocked(now)
		g.last = now
	}
	if _, duplicate := g.seen[nonce]; duplicate {
		return false
	}
	if len(g.seen) >= proofNonceLimit {
		g.sweepLocked(now)
		if len(g.seen) >= proofNonceLimit {
			return false
		}
	}
	g.seen[nonce] = now.Add(2 * proofClockSkew)
	return true
}

func (g *tunnelNonceGuard) sweepLocked(now time.Time) {
	for nonce, expires := range g.seen {
		if now.After(expires) {
			delete(g.seen, nonce)
		}
	}
}
