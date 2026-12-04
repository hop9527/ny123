package agent

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"syscall"
	"time"

	"github.com/nekopass/nekopass/internal/networkpolicy"
)

// dialTarget opens one business connection to a rule's target. A UDP target on
// an exit the panel configured with a bridge is carried over TCP instead, so a
// throttled international UDP path is avoided; the bridge still only reaches
// the targets the administrator allows.
func (e *Engine) dialTarget(ctx context.Context, network, address string) (net.Conn, error) {
	if network == "udp" {
		if bridge := e.udpOverTCPBridge(); bridge != nil {
			conn, err := e.dialUDPOverTCP(ctx, bridge, address)
			if err == nil {
				return conn, nil
			}
			if errors.Is(err, errTargetDenied) || !bridge.GetFallbackDirect() {
				return nil, err
			}
			slog.Warn("udp over tcp bridge failed; using native UDP", "target", address, "error", err)
		}
	}
	d := net.Dialer{KeepAlive: 30 * time.Second, ControlContext: func(_ context.Context, _, resolved string, _ syscall.RawConn) error {
		return e.targetPolicy.Load().CheckResolved(resolved)
	}}
	c, err := d.DialContext(ctx, network, address)
	if err == nil && !e.targetAllowed(c) {
		c.Close()
		return nil, errors.New("target rejected by administrator network policy")
	}
	if err == nil {
		setTargetUDPBuffers(c)
	}
	return c, err
}

func (e *Engine) targetAllowed(c net.Conn) bool {
	return targetAllowedBy(e.targetPolicy.Load(), c)
}

func targetAllowedBy(p *networkpolicy.Policy, c net.Conn) bool {
	if p == nil {
		return true
	}
	remote := c.RemoteAddr()
	// Established sockets already carry a resolved IP. Keep the textual check
	// for scoped and nonstandard addresses so their parsing rules stay intact.
	switch addr := remote.(type) {
	case *net.UDPAddr:
		if addr != nil && addr.Zone == "" {
			return !p.Denied(addr.AddrPort().Addr())
		}
	case *net.TCPAddr:
		if addr != nil && addr.Zone == "" {
			return !p.Denied(addr.AddrPort().Addr())
		}
	}
	return remote != nil && p.CheckResolved(remote.String()) == nil
}

// targetPolicyCache remembers the verdict for one established target. The
// remote address of an established socket never changes, so the verdict only
// needs recomputing when the administrator policy is replaced.
type targetPolicyCache struct {
	policy  *networkpolicy.Policy
	allowed bool
	valid   bool
}

func (c *targetPolicyCache) check(e *Engine, target net.Conn) bool {
	if p := e.targetPolicy.Load(); !c.valid || p != c.policy {
		c.policy, c.allowed, c.valid = p, targetAllowedBy(p, target), true
	}
	return c.allowed
}

// Compile before accepting configuration so malformed policies fail closed.
func targetPolicy(configured bool, values []string) (*networkpolicy.Policy, error) {
	if !configured {
		return nil, nil
	}
	return networkpolicy.Compile(values)
}
