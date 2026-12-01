//go:build !linux

package agent

import "net"

func socketDatagramWriter(net.Conn) func([]byte) (int, error) { return nil }
