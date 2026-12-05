//go:build windows

package agent

import (
	"testing"

	"golang.org/x/sys/windows"
)

// cpuSeconds reports the CPU time this process has consumed, from the kernel's
// own accounting. The runtime's /cpu/classes metrics are zero on Windows.
func cpuSeconds(t testing.TB) float64 {
	t.Helper()
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(windows.CurrentProcess(), &creation, &exit, &kernel, &user); err != nil {
		t.Fatalf("GetProcessTimes: %v", err)
	}
	return float64(kernel.Nanoseconds()+user.Nanoseconds()) / 1e9
}
