package agent

import "net"

// Kernel buffers of the relay's UDP sockets. The usual default, 208 KiB, holds
// about 90 full-size datagrams: a burst from a sender that sends at a fixed
// rate, such as a Hysteria or QUIC server, overflows it in a few milliseconds
// whenever the relay is busy, and every overflow is a datagram lost in the
// relay. The kernel allocates these buffers only while datagrams wait. Linux
// doubles the requested size for its bookkeeping and caps it at
// net.core.rmem_max and net.core.wmem_max.
const (
	// udpSessionBuffer is for a socket that carries one session, such as the
	// socket to a rule's target.
	udpSessionBuffer = 4 << 20
	// udpSharedBuffer is for a socket that many sessions share: a UDP rule's
	// listener and the sockets of UDP tunnels.
	udpSharedBuffer = 8 << 20
)

// setUDPBuffers enlarges the receive and send buffers of c to size. It is
// best effort: when the kernel caps them, that is logged once.
func setUDPBuffers(c *net.UDPConn, size int) {
	_ = c.SetReadBuffer(size)
	_ = c.SetWriteBuffer(size)
	reportCappedUDPBuffer(c, size)
}

// setTargetUDPBuffers enlarges the buffers of c when it is a UDP socket to a
// rule's target.
func setTargetUDPBuffers(c net.Conn) {
	if udp, ok := c.(*net.UDPConn); ok {
		setUDPBuffers(udp, udpSessionBuffer)
	}
}
