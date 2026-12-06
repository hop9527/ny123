//go:build linux

package iprecovery

import (
	"context"
	"errors"
	"net"
	"net/netip"

	"github.com/nekopass/nekopass/internal/icmpcheck"
)

// Ping sends one ICMP echo request to an IPv4 literal and reports whether a
// reply came back. The 32-byte payload is the diagnostic size.
func Ping(ctx context.Context, target string) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	address := net.ParseIP(target)
	if address == nil || address.To4() == nil {
		return false, errors.New("检测 IPv4 地址无效")
	}
	ip, _ := netip.ParseAddr(target)
	reply, err := icmpcheck.Echo(ctx, ip.Unmap(), 32, nil)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, errors.New("ICMP 检测失败，请检查节点 ping 权限或网络")
	}
	return reply.Received, nil
}
