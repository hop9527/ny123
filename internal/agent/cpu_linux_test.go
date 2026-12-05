//go:build linux

package agent

import (
	"testing"

	"golang.org/x/sys/unix"
)

// cpuSeconds reports the CPU time this process has consumed, from the kernel's
// own accounting.
func cpuSeconds(t testing.TB) float64 {
	t.Helper()
	var usage unix.Rusage
	if err := unix.Getrusage(unix.RUSAGE_SELF, &usage); err != nil {
		t.Fatalf("getrusage: %v", err)
	}
	return float64(usage.Utime.Nano()+usage.Stime.Nano()) / 1e9
}
