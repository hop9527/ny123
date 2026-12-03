//go:build linux

package agent

import (
	"log/slog"
	"net"
	"sync"
	"syscall"
)

var udpBufferWarning sync.Once

// udpReceiveBuffer returns the receive buffer the kernel granted c, as Linux
// reports it (twice the size it was given), or 0.
func udpReceiveBuffer(c *net.UDPConn) int {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0
	}
	granted := 0
	_ = raw.Control(func(fd uintptr) {
		granted, _ = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF)
	})
	return granted
}

// reportCappedUDPBuffer logs once when net.core.rmem_max kept a receive
// buffer below the size requested.
func reportCappedUDPBuffer(c *net.UDPConn, requested int) {
	if granted := udpReceiveBuffer(c); granted > 0 && granted < 2*requested {
		udpBufferWarning.Do(func() {
			slog.Warn("UDP socket buffers are limited by the kernel: raise net.core.rmem_max and net.core.wmem_max to at least the requested size to avoid losing UDP bursts",
				"requested_bytes", requested, "granted_bytes", granted/2)
		})
	}
}
