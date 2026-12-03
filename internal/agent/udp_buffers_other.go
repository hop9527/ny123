//go:build !linux

package agent

import "net"

func udpReceiveBuffer(*net.UDPConn) int { return 0 }

func reportCappedUDPBuffer(*net.UDPConn, int) {}
