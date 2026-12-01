//go:build linux && amd64

package agent

import (
	"syscall"
	"time"
)

// Tunnel authorization only needs the current Unix second. Gettimeofday uses
// the Linux amd64 vDSO when available and reads just the realtime clock.
func wallSeconds() int64 {
	var tv syscall.Timeval
	if err := syscall.Gettimeofday(&tv); err == nil {
		return tv.Sec
	}
	return time.Now().Unix()
}
