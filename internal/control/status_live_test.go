package control

import (
	"encoding/json"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

// The sample kept for the status page is the same one the database holds:
// no boot identity, interface counters or forwarding session.
func TestLiveSampleMatchesStoredProbe(t *testing.T) {
	p := &pb.Probe{SampledAt: 1764680000, CpuReady: true, CpuPercent: 12.5, RxMbps: 3.5, TxMbps: 7.25, NetworkReady: true,
		BootId: "boot-fixture", NetworkCountersReady: true, NetworkCounters: []*pb.InterfaceTraffic{{Name: "eth0", RxBytes: 10, TxBytes: 20}},
		Arch: "amd64", Platform: "Debian 12", CpuCores: 4,
		ForwardedReady: true, ForwardedEpoch: 9, ForwardedSeconds: 60, ForwardedUploadBytes: 100, ForwardedDownloadBytes: 200,
		ForwardedUploadMbps: 1.5, ForwardedDownloadMbps: 2.5}
	data, err := publicProbeJSON(p)
	if err != nil {
		t.Fatal(err)
	}
	var stored map[string]any
	if err = json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	if stored["tx_mbps"] != 7.25 || stored["rx_mbps"] != 3.5 || stored["cpu_percent"] != 12.5 || stored["platform"] != "Debian 12" {
		t.Fatalf("measurements missing: %v", stored)
	}
	for _, hidden := range []string{"boot_id", "network_counters", "network_counters_ready", "forwarded_upload_bytes", "forwarded_download_bytes"} {
		if _, ok := stored[hidden]; ok {
			t.Fatalf("%s kept in the public sample", hidden)
		}
	}
	// The session and its age stay: they recognise the next sample.
	if stored["forwarded_epoch"] != float64(9) || stored["forwarded_seconds"] != float64(60) {
		t.Fatalf("forwarding session missing: %v", stored)
	}
	// The reported sample is cloned, not cleaned in place: forwarding traffic
	// is counted from it after the public copy is made.
	if p.BootId != "boot-fixture" || len(p.NetworkCounters) != 1 || p.ForwardedUploadBytes != 100 || p.ForwardedReady != true {
		t.Fatalf("the reported probe was modified: %+v", p)
	}
}

func TestLiveSampleWindow(t *testing.T) {
	live := newLiveSamples()
	now := time.Now()
	sample := liveSample{Data: json.RawMessage(`{"tx_mbps":1}`), At: now, SampledAt: 100}
	live.store(7, sample)
	if kept, ok := live.fresh(7, now); !ok || string(kept.Data) != `{"tx_mbps":1}` {
		t.Fatalf("fresh sample missing: %v %v", kept, ok)
	}
	if _, ok := live.fresh(7, now.Add(liveSampleWindow)); ok {
		t.Fatal("an expired sample stayed visible")
	}
	if _, ok := live.fresh(8, now); ok {
		t.Fatal("a server without a sample has one")
	}
	// An older sample never replaces a newer one, so a late report cannot
	// show an older rate.
	live.store(7, liveSample{Data: json.RawMessage(`{"tx_mbps":2}`), At: now, SampledAt: 99})
	if kept, _ := live.fresh(7, now); string(kept.Data) != `{"tx_mbps":1}` {
		t.Fatalf("older sample replaced a newer one: %s", kept.Data)
	}
	// A sample from the panel's future is ignored rather than frozen.
	live.store(7, liveSample{Data: json.RawMessage(`{"tx_mbps":3}`), At: now.Add(time.Minute), SampledAt: 101})
	if _, ok := live.fresh(7, now); ok {
		t.Fatal("a sample from the future was shown")
	}
}

func TestLiveSampleWakesViewers(t *testing.T) {
	live := newLiveSamples()
	wake, stop := live.watch()
	defer stop()
	live.store(1, liveSample{Data: json.RawMessage(`{}`), At: time.Now(), SampledAt: 1})
	select {
	case <-wake:
	case <-time.After(time.Second):
		t.Fatal("watch did not fire")
	}
	// The channel is buffered and coalesces a burst: three samples leave one
	// wake pending, and stopping the watch then closes it without blocking.
	live.store(2, liveSample{Data: json.RawMessage(`{}`), At: time.Now(), SampledAt: 2})
	live.store(3, liveSample{Data: json.RawMessage(`{}`), At: time.Now(), SampledAt: 3})
	if len(wake) != 1 {
		t.Fatalf("%d wakes pending, want 1", len(wake))
	}
	stop()
	live.store(4, liveSample{Data: json.RawMessage(`{}`), At: time.Now(), SampledAt: 4})
}

// A new sample reaches a viewer that has not asked for anything.
func TestStatusSocketAnswersOnSample(t *testing.T) {
	var calls int
	wake := make(chan struct{}, 1)
	srv := statusSocketServerWake(t, func() (string, bool) {
		calls++
		return "[]", true
	}, wake)
	ws := dialStatus(t, srv)
	wake <- struct{}{}
	answer, err := receiveStatus(ws, 3*time.Second)
	if err != nil || answer != "[]" || calls != 1 {
		t.Fatalf("answer %q after %d reads: %v", answer, calls, err)
	}
	// Answers keep their pace: two wakes in one interval yield one answer.
	wake <- struct{}{}
	wake <- struct{}{}
	if answer, err = receiveStatus(ws, 3*time.Second); err != nil || answer != "[]" {
		t.Fatalf("second answer %q: %v", answer, err)
	}
	if answer, err = receiveStatus(ws, 200*time.Millisecond); err == nil {
		t.Fatalf("unpaced answer %q", answer)
	}
	if calls != 2 {
		t.Fatalf("%d inventory reads", calls)
	}
}

// The inventory shows the interface rates of the sample held in memory, not
// the row the previous sample wrote.
func TestLiveStatusMetricsReplacesStoredSample(t *testing.T) {
	now := time.Now()
	live := newLiveSamples()
	live.store(5, liveSample{Data: json.RawMessage(`{"tx_mbps":9.5,"rx_mbps":4.25,"network_ready":true}`), At: now, SampledAt: 500})
	server := &Server{statusLive: live}

	member := statusServer{ID: 5, Enabled: true, Online: true,
		Metrics: json.RawMessage(`{"tx_mbps":1,"rx_mbps":2,"network_ready":true}`)}
	server.liveStatusMetrics(&member, now)
	if string(member.Metrics) != `{"tx_mbps":9.5,"rx_mbps":4.25,"network_ready":true}` {
		t.Fatalf("stored sample kept: %s", member.Metrics)
	}
	if member.ProbeReceived == nil || !member.ProbeReceived.Equal(now) {
		t.Fatalf("probe time %v, want %v", member.ProbeReceived, now)
	}

	// A disabled or offline server never shows the in-memory rate.
	for _, change := range []func(*statusServer){
		func(s *statusServer) { s.Enabled = false },
		func(s *statusServer) { s.Online = false },
		func(s *statusServer) { s.ID = 6 },
	} {
		member := statusServer{ID: 5, Enabled: true, Online: true, Metrics: json.RawMessage(`{"tx_mbps":1}`)}
		change(&member)
		server.liveStatusMetrics(&member, now)
		if string(member.Metrics) != `{"tx_mbps":1}` || member.ProbeReceived != nil {
			t.Fatalf("stale or foreign sample shown: %s %v", member.Metrics, member.ProbeReceived)
		}
	}

	// The window applies here too: an old sample is not a live rate.
	old := statusServer{ID: 5, Enabled: true, Online: true, Metrics: json.RawMessage(`{"tx_mbps":1}`)}
	server.liveStatusMetrics(&old, now.Add(liveSampleWindow))
	if string(old.Metrics) != `{"tx_mbps":1}` {
		t.Fatalf("expired sample shown: %s", old.Metrics)
	}
}
