package agent

import (
	"path/filepath"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

// waitForwarded waits until e has counted exactly upload and download bytes
// of forwarded payload. Relays count a write after it completes, so a peer can
// see the data a moment before it is counted.
func waitForwarded(t *testing.T, e *Engine, upload, download int64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		up, down := e.forwarded.upload.Load(), e.forwarded.download.Load()
		if up == upload && down == download {
			break
		}
		if up > upload || down > download || time.Now().After(deadline) {
			t.Fatalf("forwarded upload %d, download %d; want %d and %d", up, down, upload, download)
		}
		time.Sleep(time.Millisecond)
	}
	// Nothing is counted twice afterwards.
	time.Sleep(50 * time.Millisecond)
	if up, down := e.forwarded.upload.Load(), e.forwarded.download.Load(); up != upload || down != download {
		t.Fatalf("forwarded upload %d, download %d after settling; want %d and %d", up, down, upload, download)
	}
}

func TestForwardedTrafficRatesAndSessions(t *testing.T) {
	start := time.Unix(1_700_000_000, 0)
	var f, other forwardedTraffic
	f.start(start)
	other.start(start)
	if f.epoch <= 0 || other.epoch <= 0 || f.epoch == other.epoch {
		t.Fatalf("counting sessions need distinct positive epochs: %d and %d", f.epoch, other.epoch)
	}
	var previous forwardedSample
	sample := func(at time.Duration) *pb.Probe {
		p := &pb.Probe{}
		f.record(p, &previous, start.Add(at))
		return p
	}
	// 10 Mbit up and 20 Mbit down in the first two seconds.
	f.upload.Add(1_250_000)
	f.download.Add(2_500_000)
	p := sample(2 * time.Second)
	if !p.ForwardedReady || p.ForwardedEpoch != f.epoch || p.ForwardedUploadBytes != 1_250_000 || p.ForwardedDownloadBytes != 2_500_000 ||
		p.ForwardedSeconds != 2 || p.ForwardedUploadMbps != 5 || p.ForwardedDownloadMbps != 10 {
		t.Fatalf("first sample: %v", p)
	}
	p = sample(7 * time.Second)
	if !p.ForwardedReady || p.ForwardedUploadMbps != 0 || p.ForwardedDownloadMbps != 0 || p.ForwardedUploadBytes != 1_250_000 || p.ForwardedSeconds != 7 {
		t.Fatalf("idle sample: %v", p)
	}
	f.download.Add(625_000)
	p = sample(12 * time.Second)
	if p.ForwardedUploadMbps != 0 || p.ForwardedDownloadMbps != 1 || p.ForwardedDownloadBytes != 3_125_000 {
		t.Fatalf("rate over the interval since the previous sample: %v", p)
	}
	// A clock stepping back gives no rate rather than a negative one.
	f.download.Add(625_000)
	p = sample(11 * time.Second)
	if !p.ForwardedReady || p.ForwardedDownloadMbps != 0 || p.ForwardedDownloadBytes != 3_750_000 || p.ForwardedSeconds != 11 {
		t.Fatalf("sample after the clock stepped back: %v", p)
	}
}

func TestPublishedProbeCarriesForwardedTrafficOnly(t *testing.T) {
	state, err := OpenState(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	e, err := NewEngine(state, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.forwarded.upload.Add(100)
	e.forwarded.download.Add(300)
	var previous forwardedSample
	e.publishProbe(&pb.Probe{SampledAt: 1, BootId: "boot", NetworkCountersReady: true, NetworkReady: true, RxMbps: 900, TxMbps: 800,
		NetworkCounters: []*pb.InterfaceTraffic{{Name: "eth0", RxBytes: 1 << 40, TxBytes: 1 << 40}}}, &previous, time.Now())
	report, err := e.Report()
	if err != nil {
		t.Fatal(err)
	}
	p := report.Probe
	if p == nil || p.BootId != "" || len(p.NetworkCounters) != 0 || p.NetworkCountersReady {
		t.Fatalf("report still carries interface counters: %v", p)
	}
	if !p.ForwardedReady || p.ForwardedEpoch != e.forwarded.epoch || p.ForwardedUploadBytes != 100 || p.ForwardedDownloadBytes != 300 {
		t.Fatalf("report lacks forwarded traffic: %v", p)
	}
	if !p.NetworkReady || p.RxMbps != 900 || p.TxMbps != 800 {
		t.Fatalf("interface rates are still shown for reference: %v", p)
	}
}
