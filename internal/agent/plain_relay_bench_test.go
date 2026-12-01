package agent

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"google.golang.org/protobuf/proto"
)

// One request at a time over the same metered ingress and plain TCP tunnel.
// ns/op measures the round trip; MB/s counts both copies of the payload.
func BenchmarkPlainRelay(b *testing.B) {
	for _, tc := range []struct {
		name, protocol string
		size           int
	}{
		{"TCP32KiB", "tcp", 32 << 10},
		{"UDP1200B", "udp", 1200},
	} {
		b.Run(tc.name, func(b *testing.B) {
			client := plainRelayClient(b, tc.protocol)
			payload := bytes.Repeat([]byte{0x37}, tc.size)
			reply := make([]byte, tc.size)
			roundTrip := func() {
				if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
					b.Fatal(err)
				}
				if n, err := client.Write(payload); err != nil || n != len(payload) {
					b.Fatalf("write: n=%d, err=%v", n, err)
				}
				var n int
				var err error
				if tc.protocol == "tcp" {
					n, err = io.ReadFull(client, reply)
				} else {
					n, err = client.Read(reply)
				}
				if err != nil || n != len(payload) || !bytes.Equal(reply, payload) {
					b.Fatalf("echo: n=%d, err=%v", n, err)
				}
			}
			roundTrip() // Authenticate the tunnel and initialize the forwarding session.
			b.SetBytes(2 * int64(tc.size))
			b.ReportAllocs()
			for b.Loop() {
				roundTrip()
			}
		})
	}
}

func plainRelayClient(b *testing.B, protocol string) net.Conn {
	b.Helper()
	var target string
	if protocol == "udp" {
		target = randomUDPEcho(b)
	} else {
		target = policyEcho(b).Addr().String()
	}
	rule := plainRelayExit(b, protocol, target)
	return dialPlainRelay(b, protocol, plainRelayEntry(b, rule))
}

func dialPlainRelay(b *testing.B, protocol, addr string) net.Conn {
	b.Helper()
	client, err := net.DialTimeout(protocol, addr, 5*time.Second)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { client.Close() })
	return client
}

const benchmarkConnectionLimit = 256

func plainRelayExit(b testing.TB, protocol, target string) *pb.Rule {
	b.Helper()
	exit, _, cfg, rule := h2Fixture(b, target)
	cfg.Node.TunnelProtocol = "plain_tcp"
	cfg.Node.MaxConnections = benchmarkConnectionLimit
	cfg.EgressRules[0].Protocol = protocol
	if err := exit.Apply(cfg); err != nil {
		b.Fatal(err)
	}
	rule.Enabled = true
	rule.Protocol = protocol
	rule.TunnelProtocol = "plain_tcp"
	rule.ListenHost = "127.0.0.1"
	rule.Targets = []string{target}
	rule.MeteringConfigured = true
	rule.TrafficRate = 15000
	rule.ConnectionLimit = benchmarkConnectionLimit
	return rule
}

func plainRelayEntry(b testing.TB, rule *pb.Rule) string {
	b.Helper()
	state, err := OpenState(filepath.Join(b.TempDir(), "entry.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { state.Close() })
	entry, err := NewEngine(state, benchmarkConnectionLimit)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(entry.Close)
	if err := entry.Apply(&pb.ControlMessage{
		Node:  &pb.NodeConfig{Enabled: true, MaxConnections: benchmarkConnectionLimit, DialTimeoutSeconds: 5, SecurityConfigured: true},
		Users: []*pb.UserPolicy{{Id: rule.UserId, Enabled: true, MaxConnections: benchmarkConnectionLimit, QuotaEpoch: rule.QuotaEpoch, Issued: 1 << 50, MeteringConfigured: true}},
		Rules: []*pb.Rule{rule},
	}); err != nil {
		b.Fatal(err)
	}
	if rule.Protocol == "udp" {
		return entry.udpListeners[rule.Id].conn.LocalAddr().String()
	}
	return entry.listeners[rule.Id].ln.Addr().String()
}

// Measure delivered payload over independently running ingress and egress nodes.
// Each stream transfers 4 MiB per iteration. -benchmem covers the driver process.
func BenchmarkPlainRelayBulk(b *testing.B) {
	for _, direction := range []string{"upload", "download"} {
		for _, streams := range []int{1, 4, 32, 128} {
			b.Run(fmt.Sprintf("%s/streams_%d", direction, streams), func(b *testing.B) {
				benchmarkPlainRelayBulk(b, direction, streams)
			})
		}
	}
}

func benchmarkPlainRelayBulk(b *testing.B, direction string, streams int) {
	const batch = 4 << 20
	const chunk = 64 << 10
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { listener.Close() })
	addr := plainRelayProcessAddr(b, listener.Addr().String())
	payload := bytes.Repeat([]byte{0x37}, chunk)
	type endpoints struct{ src, dst net.Conn }
	pairs := make([]endpoints, streams)
	for i := range pairs {
		client := dialPlainRelay(b, "tcp", addr)
		deadline := time.Now().Add(10 * time.Second)
		if err := client.SetDeadline(deadline); err != nil {
			b.Fatal(err)
		}
		if _, err := client.Write(payload[:1]); err != nil {
			b.Fatal(err)
		}
		if err := listener.SetDeadline(deadline); err != nil {
			b.Fatal(err)
		}
		target, err := listener.AcceptTCP()
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() { target.Close() })
		if err := target.SetDeadline(deadline); err != nil {
			b.Fatal(err)
		}
		// Finish the tunnel handshake and verify both directions before timing.
		var warm [1]byte
		if _, err := io.ReadFull(target, warm[:]); err != nil || warm[0] != payload[0] {
			b.Fatalf("warm upload: %x, %v", warm, err)
		}
		if _, err := target.Write(warm[:]); err != nil {
			b.Fatal(err)
		}
		if _, err := io.ReadFull(client, warm[:]); err != nil || warm[0] != payload[0] {
			b.Fatalf("warm download: %x, %v", warm, err)
		}
		pairs[i] = endpoints{client, target}
		if direction == "download" {
			pairs[i] = endpoints{target, client}
		}
	}

	// The driver holds both endpoints. Returning credit here adds no messages to
	// the measured network path. Each slot covers one whole 64 KiB payload from
	// just before its write until the far endpoint has read the complete block.
	run := func(iterations int, timed bool) {
		start := make(chan struct{})
		cancel := make(chan struct{})
		var stop sync.Once
		var transferErr error
		var ready, finished sync.WaitGroup
		ready.Add(streams * 2)
		finished.Add(streams * 2)
		worker := func(transfer func() error) {
			go func() {
				defer finished.Done()
				ready.Done()
				<-start
				for range iterations {
					if err := transfer(); err != nil {
						stop.Do(func() {
							transferErr = err
							close(cancel)
							for _, pair := range pairs {
								pair.src.Close()
								pair.dst.Close()
							}
						})
						return
					}
				}
			}()
		}
		for _, pair := range pairs {
			pending := make(chan struct{}, 4)
			buf := make([]byte, chunk)
			worker(func() error {
				if err := pair.src.SetWriteDeadline(time.Now().Add(30 * time.Second)); err != nil {
					return err
				}
				for range batch / chunk {
					select {
					case pending <- struct{}{}:
					case <-cancel:
						return net.ErrClosed
					}
					n, err := pair.src.Write(payload)
					if err != nil || n != len(payload) {
						return fmt.Errorf("write %d/%d bytes: %v", n, len(payload), err)
					}
				}
				return nil
			})
			worker(func() error {
				if err := pair.dst.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
					return err
				}
				for range batch / chunk {
					if _, err := io.ReadFull(pair.dst, buf); err != nil {
						return fmt.Errorf("read payload: %w", err)
					}
					<-pending
				}
				return nil
			})
		}
		ready.Wait()
		if timed {
			b.ResetTimer()
		}
		close(start)
		finished.Wait()
		if timed {
			b.StopTimer()
		}
		if transferErr != nil {
			b.Fatal(transferErr)
		}
	}
	b.SetBytes(int64(batch * streams))
	run(1, false) // Preheat every open stream with a complete 4 MiB batch.
	run(b.N, true)
}

func plainRelayProcessAddr(b *testing.B, target string) string {
	b.Helper()
	rulePath := startPlainRelayProcess(b, "exit", target)
	addrPath := startPlainRelayProcess(b, "entry", rulePath)
	addr, err := os.ReadFile(addrPath)
	if err != nil {
		b.Fatal(err)
	}
	return string(addr)
}

// Each child publishes a complete startup record by rename, and exits when the
// parent's pipe closes. Temporary paths belong to one benchmark invocation.
func startPlainRelayProcess(b *testing.B, role, input string) string {
	b.Helper()
	output := filepath.Join(b.TempDir(), "ready")
	exe, err := os.Executable()
	if err != nil {
		b.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestPlainRelayBenchmarkChild$")
	cmd.Env = append(os.Environ(), "NY123_BENCH_ROLE="+role, "NY123_BENCH_INPUT="+input,
		"NY123_BENCH_READY="+output, "GOMAXPROCS="+strconv.Itoa(runtime.GOMAXPROCS(0)))
	var childLog bytes.Buffer
	cmd.Stdout = &childLog
	cmd.Stderr = &childLog
	control, err := cmd.StdinPipe()
	if err != nil {
		b.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		control.Close()
		b.Fatalf("start %s: %v", role, err)
	}
	finished := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(finished)
	}()
	b.Cleanup(func() {
		control.Close()
		select {
		case <-finished:
			if waitErr != nil {
				b.Errorf("%s failed: %v\n%s", role, waitErr, childLog.Bytes())
			}
		case <-time.After(10 * time.Second):
			cmd.Process.Kill()
			<-finished
			b.Errorf("%s did not stop", role)
		}
	})
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	timeout := time.After(15 * time.Second)
	for {
		select {
		case <-tick.C:
			if _, err := os.Stat(output); err == nil {
				return output
			} else if !os.IsNotExist(err) {
				b.Fatal(err)
			}
		case <-finished:
			b.Fatalf("%s exited before readiness: %v\n%s", role, waitErr, childLog.Bytes())
		case <-timeout:
			b.Fatalf("%s startup timed out", role)
		}
	}
}

func TestPlainRelayBenchmarkChild(t *testing.T) {
	input := os.Getenv("NY123_BENCH_INPUT")
	output := os.Getenv("NY123_BENCH_READY")
	var data []byte
	switch os.Getenv("NY123_BENCH_ROLE") {
	case "":
		t.Skip("helper for BenchmarkPlainRelayBulk")
	case "exit":
		rule := plainRelayExit(t, "tcp", input)
		var err error
		data, err = proto.Marshal(rule)
		if err != nil {
			t.Fatal(err)
		}
	case "entry":
		raw, err := os.ReadFile(input)
		if err != nil {
			t.Fatal(err)
		}
		var rule pb.Rule
		if err := proto.Unmarshal(raw, &rule); err != nil {
			t.Fatal(err)
		}
		data = []byte(plainRelayEntry(t, &rule))
	default:
		t.Fatal("invalid benchmark node role")
	}
	if err := os.WriteFile(output+".tmp", data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(output+".tmp", output); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		t.Fatal(err)
	}
}
