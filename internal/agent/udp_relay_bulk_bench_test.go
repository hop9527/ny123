package agent

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"google.golang.org/protobuf/proto"
)

// BenchmarkPlainRelayUDPProcess forwards one-way UDP traffic for several
// associations through separate entry and exit processes connected by a plain
// TCP tunnel. Each association keeps a window of datagrams in flight; the driver
// verifies every datagram and returns its credit without adding relay traffic.
// On Linux it reports the CPU time both relay processes spend per datagram.
func BenchmarkPlainRelayUDPProcess(b *testing.B) {
	for _, direction := range []string{"upload", "download"} {
		for _, associations := range []int{1, 8} {
			b.Run(fmt.Sprintf("%s/associations_%d", direction, associations), func(b *testing.B) {
				benchmarkPlainRelayUDPProcess(b, direction, associations)
			})
		}
	}
}

func benchmarkPlainRelayUDPProcess(b *testing.B, direction string, associations int) {
	// Every upload shares the entry's listener socket. Bound the datagrams in
	// flight so the default socket receive buffer cannot overflow.
	const size, batch = 1200, 512
	window := int64(min(24, 64/associations))
	target, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { target.Close() })
	_ = target.SetReadBuffer(4 << 20)
	_ = target.SetWriteBuffer(4 << 20)
	exitPID, rulePath := startUDPRelayProcess(b, "exit", target.LocalAddr().String())
	entryPID, addrPath := startUDPRelayProcess(b, "entry", rulePath)
	addr, err := os.ReadFile(addrPath)
	if err != nil {
		b.Fatal(err)
	}

	// Open each association and learn the exit's source address for it.
	type association struct {
		client *net.UDPConn
		peer   netip.AddrPort
		in     chan []byte // datagrams the target received from this peer
	}
	assocs := make([]*association, associations)
	byPeer := map[netip.AddrPort]*association{}
	for i := range assocs {
		raddr, err := net.ResolveUDPAddr("udp4", string(addr))
		if err != nil {
			b.Fatal(err)
		}
		client, err := net.DialUDP("udp4", nil, raddr)
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() { client.Close() })
		_ = client.SetReadBuffer(4 << 20)
		_ = client.SetWriteBuffer(4 << 20)
		hello := []byte("open-" + strconv.Itoa(i))
		var buf [64]byte
		var peer netip.AddrPort
		for attempt := 0; ; attempt++ {
			if _, err := client.Write(hello); err != nil {
				b.Fatal(err)
			}
			_ = target.SetReadDeadline(time.Now().Add(2 * time.Second))
			n, from, err := target.ReadFromUDPAddrPort(buf[:])
			if err == nil && bytes.Equal(buf[:n], hello) {
				peer = from
				break
			}
			if attempt == 4 {
				b.Fatalf("open association %d: %d bytes, %v", i, n, err)
			}
		}
		a := &association{client: client, peer: peer, in: make(chan []byte, 4*int(window))}
		assocs[i] = a
		byPeer[peer] = a
	}
	_ = target.SetReadDeadline(time.Time{})

	// One reader demultiplexes uploads at the target by exit source address.
	stopTarget := make(chan struct{})
	var targetDone sync.WaitGroup
	if direction == "upload" {
		targetDone.Add(1)
		go func() {
			defer targetDone.Done()
			for {
				buf := make([]byte, size+1)
				n, from, err := target.ReadFromUDPAddrPort(buf)
				if err != nil {
					select {
					case <-stopTarget:
						return
					default:
					}
					if errors.Is(err, net.ErrClosed) {
						return
					}
					continue
				}
				if a := byPeer[from]; a != nil {
					a.in <- buf[:n]
				}
			}
		}()
		b.Cleanup(func() { close(stopTarget); target.Close(); targetDone.Wait() })
	}

	packet := func(assoc int, seq int64) []byte {
		p := make([]byte, size)
		for j := range p {
			p[j] = byte(int64(j)*7 + seq + int64(assoc))
		}
		binary.BigEndian.PutUint64(p, uint64(seq))
		binary.BigEndian.PutUint32(p[8:], uint32(assoc))
		return p
	}
	run := func(count int64) error {
		var wg sync.WaitGroup
		errs := make(chan error, len(assocs))
		for i, a := range assocs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				local := make([][]byte, window)
				for j := range local {
					local[j] = packet(i, int64(j))
				}
				send := func(seq int64) error {
					p := local[seq%window]
					binary.BigEndian.PutUint64(p, uint64(seq))
					var err error
					if direction == "upload" {
						_, err = a.client.Write(p)
					} else {
						_, err = target.WriteToUDPAddrPort(p, a.peer)
					}
					return err
				}
				receive := func(buf []byte) ([]byte, error) {
					if direction == "upload" {
						select {
						case p := <-a.in:
							return p, nil
						case <-time.After(5 * time.Second):
							return nil, errors.New("upload datagram lost")
						}
					}
					_ = a.client.SetReadDeadline(time.Now().Add(5 * time.Second))
					n, err := a.client.Read(buf)
					return buf[:n], err
				}
				buf := make([]byte, size+1)
				for seq := int64(0); seq < min(window, count); seq++ {
					if err := send(seq); err != nil {
						errs <- err
						return
					}
				}
				for seq := int64(0); seq < count; seq++ {
					got, err := receive(buf)
					if err != nil {
						errs <- fmt.Errorf("association %d datagram %d: %w", i, seq, err)
						return
					}
					want := local[seq%window]
					binary.BigEndian.PutUint64(want, uint64(seq))
					if !bytes.Equal(got, want) {
						errs <- fmt.Errorf("association %d datagram %d failed verification (got seq %d)", i, seq, binary.BigEndian.Uint64(got))
						return
					}
					if next := seq + window; next < count {
						if err := send(next); err != nil {
							errs <- err
							return
						}
					}
				}
			}()
		}
		wg.Wait()
		close(errs)
		return <-errs
	}
	if err := run(batch); err != nil { // warm every association
		b.Fatal(err)
	}
	count := int64(b.N) * batch
	cpuBefore := processCPU(entryPID) + processCPU(exitPID)
	b.SetBytes(int64(batch*size) * int64(associations))
	b.ResetTimer()
	if err := run(count); err != nil {
		b.Fatal(err)
	}
	b.StopTimer()
	total := float64(count) * float64(associations)
	b.ReportMetric(total/b.Elapsed().Seconds(), "datagrams/s")
	if cpu := processCPU(entryPID) + processCPU(exitPID) - cpuBefore; cpu > 0 {
		b.ReportMetric(float64(cpu.Nanoseconds())/total, "relay-cpu-ns/datagram")
	}
}

// processCPU returns the user and system CPU time of a process, or zero when
// the platform does not expose it.
func processCPU(pid int) time.Duration {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0
	}
	// Fields after the parenthesized command name; utime and stime are 14 and 15.
	text := string(data)
	end := strings.LastIndexByte(text, ')')
	if end < 0 {
		return 0
	}
	fields := strings.Fields(text[end+1:])
	if len(fields) < 13 {
		return 0
	}
	utime, err1 := strconv.ParseInt(fields[11], 10, 64)
	stime, err2 := strconv.ParseInt(fields[12], 10, 64)
	if err1 != nil || err2 != nil {
		return 0
	}
	// Linux reports clock ticks; USER_HZ is 100 on all supported architectures.
	return time.Duration(utime+stime) * (time.Second / 100)
}

func startUDPRelayProcess(b *testing.B, role, input string) (int, string) {
	b.Helper()
	output := filepath.Join(b.TempDir(), "ready")
	exe, err := os.Executable()
	if err != nil {
		b.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestUDPRelayBenchmarkChild$")
	cmd.Env = append(os.Environ(), "NY123_UDP_BENCH_ROLE="+role, "NY123_UDP_BENCH_INPUT="+input,
		"NY123_UDP_BENCH_READY="+output, "GOMAXPROCS="+strconv.Itoa(runtime.GOMAXPROCS(0)))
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
				return cmd.Process.Pid, output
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

func TestUDPRelayBenchmarkChild(t *testing.T) {
	input := os.Getenv("NY123_UDP_BENCH_INPUT")
	output := os.Getenv("NY123_UDP_BENCH_READY")
	var data []byte
	switch os.Getenv("NY123_UDP_BENCH_ROLE") {
	case "":
		t.Skip("helper for BenchmarkPlainRelayUDPProcess")
	case "exit":
		rule := plainRelayExit(t, "udp", input)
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
