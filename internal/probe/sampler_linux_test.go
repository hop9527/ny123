//go:build linux

package probe

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	pb "github.com/nekopass/nekopass/internal/protocol"
	"io"
	"math"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestProbeParsers(t *testing.T) {
	total, idle, ok := cpuTicks("cpu 10 20 30 40 5 6 7 8 100 100\ncpu0 0 0\n")
	if !ok || total != 126 || idle != 45 {
		t.Fatal(total, idle, ok)
	}
	memory, used, ok := parseMeminfo("MemTotal: 100 kB\nMemAvailable: 60 kB\n").memory()
	if !ok || memory != 102400 || used != 40960 {
		t.Fatal(memory, used, ok)
	}
	if _, _, ok = parseMeminfo("MemTotal: 100 kB\n").memory(); ok {
		t.Fatal("missing memory data treated as zero")
	}
	c := networkCounters(" eth0: 1000 0 0 0 0 0 0 0 2000 0 0 0 0 0 0 0\n")
	if c["eth0"].rx != 1000 || c["eth0"].tx != 2000 {
		t.Fatal(c)
	}
}
func TestLiveProbe(t *testing.T) {
	s := NewSampler()
	c := &pb.NodeConfig{DiskPath: "/"}
	s.Sample(c)
	time.Sleep(30 * time.Millisecond)
	p := s.Sample(c)
	if !p.CpuReady || !p.MemoryReady || !p.DiskReady || !p.NetworkReady || !p.LoadReady || !p.ConnectionsReady || p.MemoryTotal <= 0 || p.DiskTotal <= 0 {
		t.Fatalf("incomplete native Linux probe: %v", p)
	}
	if p.CpuPercent < 0 || p.CpuPercent > 100 {
		t.Fatal("CPU range")
	}
	if !p.UptimeReady || p.UptimeSeconds < 0 || p.BootId == "" || !p.NetworkCountersReady || len(p.NetworkCounters) == 0 {
		t.Fatal("uptime or cumulative counters missing", p)
	}
	if _, err := diskStatPath("/"); err == nil && (!p.DiskIoReady || p.DiskDevice == "") {
		t.Fatal("main disk I/O missing", p)
	}
	if p.DiskUsed < 0 || p.DiskUsed > p.DiskTotal {
		t.Fatal("disk usage outside its total", p.DiskUsed, p.DiskTotal)
	}
	// The machine description: static values once, processes every sample.
	if !p.SystemReady || p.ProcessCount < 1 || p.Arch != runtime.GOARCH || int(p.CpuCores) != runtime.NumCPU() || p.Kernel == "" ||
		p.SwapTotal < 0 || p.SwapUsed < 0 || p.SwapUsed > p.SwapTotal {
		t.Fatalf("incomplete system description: %v", p)
	}
	if _, err := os.Stat("/etc/os-release"); err == nil && p.Platform == "" {
		t.Fatal("os-release present but no platform reported")
	}
	info := s.system
	s.Sample(c)
	if info == nil || s.system != info {
		t.Fatal("static system description read again")
	}
	// A configured interface that no longer exists must not freeze traffic.
	s = NewSampler()
	c.NetworkInterfaces = []string{"nekopass-gone0"}
	s.Sample(c)
	time.Sleep(30 * time.Millisecond)
	if p = s.Sample(c); !p.NetworkReady || !p.NetworkCountersReady || len(p.NetworkCounters) == 0 {
		t.Fatal("missing configured interface disabled network sampling", p)
	}
}

func TestDiskAndUptimeParsers(t *testing.T) {
	r, w, ok := diskCounters("1 0 8 1 2 0 16 1 0 0 0")
	if !ok || r != 4096 || w != 8192 {
		t.Fatal(r, w, ok)
	}
	for _, v := range []string{"", "1 2", "1 0 bad 1 2 0 1", "1 0 18446744073709551615 1 2 0 1"} {
		if _, _, ok := diskCounters(v); ok {
			t.Fatal("invalid disk statistics accepted")
		}
	}
	if n, ok := uptimeSeconds("123.99 100.00"); !ok || n != 123 {
		t.Fatal(n, ok)
	}
	for _, v := range []string{"", "-1", "NaN", "Inf", "1e99"} {
		if _, ok := uptimeSeconds(v); ok {
			t.Fatal("invalid uptime accepted", v)
		}
	}
}

func TestSampledInterfacesIgnoreMissingNames(t *testing.T) {
	all := map[string]netBytes{"test0": {}, "test1": {}, "lo": {}, "veth9": {}, "br-x": {}}
	if got := sampledInterfaces([]string{"test1", "gone0", "test0"}, all); !slices.Equal(got, []string{"test0", "test1"}) {
		t.Fatal("missing name not ignored", got)
	}
	// The host's default route never uses these test names, so the fallback
	// is the usual selection of non-virtual interfaces.
	for _, configured := range [][]string{{"gone0"}, nil} {
		if got := sampledInterfaces(configured, all); !slices.Equal(got, []string{"test0", "test1"}) {
			t.Fatal("no default selection without configured interfaces", configured, got)
		}
	}
}

func TestDirectionInterfaces(t *testing.T) {
	all := map[string]netBytes{"test0": {}, "test1": {}, "lo": {}, "veth9": {}, "br-x": {}}
	if got := directionInterfaces([]string{"test1"}, []string{"test0"}, all); !slices.Equal(got, []string{"test1"}) {
		t.Fatal("direction list not used", got)
	}
	// Empty, missing or renamed names fall back to the shared list.
	for _, configured := range [][]string{nil, {"gone0"}} {
		if got := directionInterfaces(configured, []string{"test0"}, all); !slices.Equal(got, []string{"test0"}) {
			t.Fatal("shared list not used", configured, got)
		}
	}
	// With neither list usable, the default selection applies; the host's
	// default route never uses these test names.
	want := defaultInterfaces(all)
	slices.Sort(want)
	if got := directionInterfaces(nil, nil, all); !slices.Equal(got, want) {
		t.Fatal("default selection not used", got, want)
	}
}

func TestInterfaceRatesPerDirection(t *testing.T) {
	all := map[string]netBytes{
		"public0": {rx: 1000, tx: 10},
		"inner0":  {rx: 20, tx: 500},
	}
	previous := map[string]netBytes{
		"public0": {rx: 500, tx: 10},
		"inner0":  {rx: 20, tx: 100},
	}
	// Download is what arrived on the public card, upload what left the
	// internal one; the other direction of each card is ignored.
	rx, tx, ready := interfaceRates(all, previous, []string{"public0"}, []string{"inner0"}, 2)
	if !ready || rx != 0.002 || tx != 0.0016 {
		t.Fatalf("directional rates %v %v %v", rx, tx, ready)
	}
	// A counter reset or a missing card makes the sample unusable.
	reset := map[string]netBytes{"public0": all["public0"], "inner0": {rx: 20, tx: 50}}
	if _, _, ready = interfaceRates(reset, previous, []string{"public0"}, []string{"inner0"}, 2); ready {
		t.Fatal("counter reset reported a rate")
	}
	if _, _, ready = interfaceRates(all, previous, []string{"public0"}, []string{"gone0"}, 2); ready {
		t.Fatal("missing card reported a rate")
	}
	// Without both directions there is nothing to report.
	if _, _, ready = interfaceRates(all, previous, nil, []string{"inner0"}, 2); ready {
		t.Fatal("empty direction reported a rate")
	}
}

func TestDiskSpaceMatchesDF(t *testing.T) {
	for _, c := range []struct {
		blocks, free, avail, frsize, bsize uint64
		total, used                        int64
		ok                                 bool
	}{
		// Only root's 5% reserve is free: full for unprivileged services.
		{1000, 50, 0, 4096, 4096, 950 * 4096, 950 * 4096, true},
		{1000, 500, 450, 4096, 4096, 950 * 4096, 500 * 4096, true},
		// Block counts are in f_frsize units; f_bsize is a transfer hint.
		{1000, 500, 500, 1024, 4096, 1000 * 1024, 500 * 1024, true},
		{1000, 500, 500, 0, 4096, 1000 * 4096, 500 * 4096, true},
		{1000, 2000, 2000, 4096, 4096, 2000 * 4096, 0, true},
		{0, 0, 0, 4096, 4096, 0, 0, false},
		{1000, 500, 500, 0, 0, 0, 0, false},
		{math.MaxUint64, 0, 1, 1, 1, 0, 0, false},
		{1 << 62, 0, 0, 4, 4, 0, 0, false},
	} {
		total, used, ok := diskSpace(c.blocks, c.free, c.avail, c.frsize, c.bsize)
		if total != c.total || used != c.used || ok != c.ok || used > total {
			t.Fatalf("%+v: got total=%d used=%d ok=%t", c, total, used, ok)
		}
	}
}

// socketFixture is a /proc/net/tcp listing with the kernel's spacing.
const socketFixture = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:0CEA 00000000:0000 0A 00000000:00000000 00:00000000 00000000   999        0 23456 1 0000000000000000 100 0 0 10 0
   1: 0F02000A:0016 0202000A:D8B2 01 00000000:00000000 02:000A7B2E 00000000     0        0 31337 2 0000000000000000 20 4 30 10 -1
   2: 0F02000A:01BB 0302000A:C350 01 00000024:00000000 01:00000014 00000000    33        0 41234 1 0000000000000000 21 4 1 10 -1
   3: 0F02000A:01BB 0402000A:C351 06 00000000:00000000 03:00000F57 00000000     0        0 0 3 0000000000000000
  10: 0F02000A:01BB 0502000A:C352 01 00000000:00000000 00:00000000 00000000    33        0 41235 1 0000000000000000 21 4 1 10 -1
`

// fieldsCount is the previous strings.Fields parser, the reference result.
func fieldsCount(r io.Reader, tcp bool) (int64, bool) {
	scanner := bufio.NewScanner(r)
	var n int64
	for scanner.Scan() {
		v := strings.Fields(scanner.Text())
		if len(v) > 3 && v[0] != "sl" && (!tcp || v[3] == "01") {
			n++
		}
	}
	return n, scanner.Err() == nil
}

func TestCountSocketLinesMatchesFields(t *testing.T) {
	buf := make([]byte, 64<<10)
	if n, ok := countSocketLines(strings.NewReader(socketFixture), buf, true); !ok || n != 3 {
		t.Fatal("established TCP count", n, ok)
	}
	if n, ok := countSocketLines(strings.NewReader(socketFixture), buf, false); !ok || n != 5 {
		t.Fatal("socket count", n, ok)
	}
	inputs := []string{
		socketFixture,
		strings.TrimSuffix(socketFixture, "\n"),
		strings.ReplaceAll(socketFixture, "\n", "\r\n"),
		strings.ReplaceAll(socketFixture, " ", "\t"),
		"", "\n\n", "sl a b c", " 0: a b 01", " 0: a b", "0: a b 01\n1: a b 011\n2: a b 1\n3:\ta\tb\t01 x\n", "sl\n0: a b 01",
		"0: a b 01 " + strings.Repeat("x", 300) + "\n1: a b 01\n",
	}
	for _, input := range inputs {
		for _, tcp := range []bool{true, false} {
			want, wantOK := fieldsCount(strings.NewReader(input), tcp)
			readers := map[string]io.Reader{
				"whole": strings.NewReader(input),
				"byte":  iotest.OneByteReader(strings.NewReader(input)),
				"half":  iotest.HalfReader(strings.NewReader(input)),
				"eof":   iotest.DataErrReader(strings.NewReader(input)),
			}
			for name, r := range readers {
				// A buffer smaller than the listing makes lines span reads.
				if n, ok := countSocketLines(r, make([]byte, 512), tcp); n != want || ok != wantOK {
					t.Fatalf("%s tcp=%t %q: got %d %t, want %d %t", name, tcp, input, n, ok, want, wantOK)
				}
			}
		}
	}
	failure := errors.New("read failed")
	if _, ok := countSocketLines(iotest.ErrReader(failure), buf, true); ok {
		t.Fatal("read error reported as a complete count")
	}
	if _, ok := countSocketLines(strings.NewReader(strings.Repeat("x", 600)+"\n"), make([]byte, 512), false); ok {
		t.Fatal("line longer than the buffer was counted")
	}
}

// socketListing builds a TCP listing of n sockets, a third of them established.
func socketListing(n int) []byte {
	var b bytes.Buffer
	b.WriteString(strings.SplitN(socketFixture, "\n", 2)[0] + "\n")
	for i := range n {
		state := []string{"01", "0A", "06"}[i%3]
		fmt.Fprintf(&b, "%4d: 0F02000A:01BB %08X:%04X %s 00000000:00000000 00:00000000 00000000    33        0 %d 1 0000000000000000 21 4 1 10 -1\n", i, i, i%65536, state, 40000+i)
	}
	return b.Bytes()
}

// One production node lists about 18,000 sockets on each probe. The fields
// case is the previous parser, kept for comparison.
func BenchmarkCountSockets(b *testing.B) {
	listing := socketListing(18000)
	r := bytes.NewReader(listing)
	b.Run("bytes", func(b *testing.B) {
		buf := make([]byte, 64<<10)
		b.ReportAllocs()
		b.SetBytes(int64(len(listing)))
		for b.Loop() {
			r.Reset(listing)
			if n, ok := countSocketLines(r, buf, true); !ok || n != 6000 {
				b.Fatal(n, ok)
			}
		}
	})
	b.Run("fields", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(listing)))
		for b.Loop() {
			r.Reset(listing)
			if n, ok := fieldsCount(r, true); !ok || n != 6000 {
				b.Fatal(n, ok)
			}
		}
	})
}
