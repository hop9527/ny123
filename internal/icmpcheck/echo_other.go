//go:build !linux

package icmpcheck

import (
	"context"
	"errors"
	"net/netip"
)

// ErrUnsupported reports a platform without an ICMP echo implementation here.
var ErrUnsupported = errors.New("ICMP echo is only implemented on Linux")

// Echo reports ErrUnsupported outside Linux.
func Echo(ctx context.Context, target netip.Addr, payloadBytes int, authorize func() error) (Reply, error) {
	return Reply{}, ErrUnsupported
}
