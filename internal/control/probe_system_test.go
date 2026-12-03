package control

import (
	"strings"
	"testing"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

func TestCleanProbeSystem(t *testing.T) {
	p := &pb.Probe{Arch: "amd64", Platform: "Debian\x1b[2J GNU/Linux 12", Kernel: strings.Repeat("6", 300), CpuCores: 8,
		CpuModel: "CPU\x00model", ProcessCount: 120, SwapTotal: 100, SwapUsed: 40, SystemReady: true}
	cleanProbeSystem(p)
	if p.Arch != "amd64" || p.Platform != "Debian [2J GNU/Linux 12" || len(p.Kernel) != 128 || p.CpuCores != 8 ||
		p.CpuModel != "CPU model" || p.ProcessCount != 120 || p.SwapTotal != 100 || p.SwapUsed != 40 || !p.SystemReady {
		t.Fatalf("cleaned %v", p)
	}
	for _, bad := range []*pb.Probe{{ProcessCount: -1, SystemReady: true}, {SwapTotal: 10, SwapUsed: 11, SystemReady: true}, {SwapTotal: -5, SystemReady: true}} {
		cleanProbeSystem(bad)
		if bad.ProcessCount != 0 || bad.SwapTotal != 0 || bad.SwapUsed != 0 || bad.SystemReady {
			t.Errorf("invalid counts kept: %v", bad)
		}
	}
	p = &pb.Probe{CpuCores: -2}
	if cleanProbeSystem(p); p.CpuCores != 0 {
		t.Fatal("negative core count kept")
	}
}
