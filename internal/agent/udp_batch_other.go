//go:build !linux

package agent

import (
	"net"
	"net/netip"
)

// Other platforms batch only frame parsing; sockets move one datagram per call.
func datagramBatchReaderFor(src net.Conn) datagramBatchReader {
	if frame, ok := src.(*framedDatagram); ok {
		return newFrameBatchReader(frame.Conn)
	}
	return nil
}

func datagramBatchWriterFor(net.Conn) datagramBatchWriter { return nil }

func udpReplyBatchWriter(*net.UDPConn, netip.AddrPort) datagramBatchWriter { return nil }
