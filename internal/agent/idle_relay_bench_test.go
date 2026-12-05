package agent

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

// An exit carries thousands of mostly idle streams. While every relay woke on
// a fixed interval, the CPU below grew with the number of idle connections and
// did not depend on whether any of them carried a byte. The relay now re-checks
// on real events only, so an idle stream costs no timer and no wakeup.
//
//	go test ./internal/agent -run '^$' -bench BenchmarkIdleRelayCPU -benchtime 1x
func BenchmarkIdleRelayCPU(b *testing.B) {
	if testing.Short() {
		b.Skip("opens thousands of connections")
	}
	count := 5000
	if raw := os.Getenv("NY123_IDLE_RELAYS"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			b.Fatalf("NY123_IDLE_RELAYS=%q", raw)
		}
		count = parsed
	}
	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer target.Close()
	go func() {
		for {
			conn, err := target.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); _, _ = io.Copy(conn, conn) }()
		}
	}()
	addr := idleRelayEntry(b, target.Addr().String(), count)
	b.ResetTimer()
	for b.Loop() {
		clients := make([]net.Conn, 0, count)
		defer func() {
			for _, c := range clients {
				c.Close()
			}
		}()
		warm := []byte{0x37}
		echo := make([]byte, len(warm))
		for i := range count {
			conn, err := net.DialTimeout("tcp", addr, 15*time.Second)
			if err != nil {
				b.Fatalf("dial %d of %d: %v", i+1, count, err)
			}
			clients = append(clients, conn)
			_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
			// The echo proves the whole relay is established and authorized.
			if _, err = conn.Write(warm); err != nil {
				b.Fatalf("warm %d: %v", i+1, err)
			}
			if _, err = io.ReadFull(conn, echo); err != nil || echo[0] != warm[0] {
				b.Fatalf("warm echo %d: %v", i+1, err)
			}
		}
		for _, conn := range clients {
			_ = conn.SetDeadline(time.Time{})
		}
		time.Sleep(300 * time.Millisecond)
		before := cpuSeconds(b)
		started := time.Now()
		time.Sleep(2 * time.Second)
		spent := cpuSeconds(b) - before
		elapsed := time.Since(started).Seconds()
		perConnection := spent / elapsed / float64(count) * 1e6
		fmt.Fprintf(os.Stderr, "idle relays=%d cpu=%.3fs over %.2fs (%.3f us per connection per second, goroutines=%d)\n",
			count, spent, elapsed, perConnection, runtime.NumGoroutine())
		b.ReportMetric(perConnection, "us/relay/s")
		// One wakeup per connection per second already costs more than this.
		if perConnection > 5 {
			b.Fatalf("idle relays cost %.3f us each per second", perConnection)
		}
	}
}

// cpuWorkSink keeps the calibration loop from being optimised away.
var cpuWorkSink int

// The benchmark is only evidence if the clock it reads actually moves.
func TestCPUSecondsMeasuresWork(t *testing.T) {
	before := cpuSeconds(t)
	work := 0
	for deadline := time.Now().Add(300 * time.Millisecond); time.Now().Before(deadline); {
		work++
	}
	cpuWorkSink = work
	if spent := cpuSeconds(t) - before; spent < 0.1 {
		t.Fatalf("300 ms of work measured as %.3fs of CPU", spent)
	}
}

// idleRelayEntry starts an entry node that forwards tcp straight to target
// without an exit node: the measurement is about the relay watcher only.
func idleRelayEntry(t testing.TB, target string, limit int) string {
	t.Helper()
	state, err := OpenState(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { state.Close() })
	engine, err := NewEngine(state, int64(limit))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	rule := &pb.Rule{Id: 11, UserId: 5, Protocol: "tcp", Enabled: true, ListenHost: "127.0.0.1",
		Targets: []string{target}, ConnectionLimit: int32(limit), MeteringConfigured: true, TrafficRate: 15000}
	if err = engine.Apply(&pb.ControlMessage{
		Node:  &pb.NodeConfig{Enabled: true, MaxConnections: int64(limit), DialTimeoutSeconds: 5, SecurityConfigured: true},
		Users: []*pb.UserPolicy{{Id: rule.UserId, Enabled: true, MaxConnections: int64(limit), QuotaEpoch: rule.QuotaEpoch, Issued: 1 << 50, MeteringConfigured: true}},
		Rules: []*pb.Rule{rule},
	}); err != nil {
		t.Fatal(err)
	}
	return engine.listeners[rule.Id].ln.Addr().String()
}
