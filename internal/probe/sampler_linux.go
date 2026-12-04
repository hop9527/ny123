//go:build linux

package probe

import (
	"bytes"
	"io"
	"math"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"golang.org/x/sys/unix"
)

type netBytes struct{ rx, tx uint64 }
type Sampler struct {
	total, idle         uint64
	last                time.Time
	network             map[string]netBytes
	cpuSeen             bool
	bootID              string
	diskDevice          string
	diskRead, diskWrite uint64
	diskTime            time.Time
	sockets             []byte
	system              *systemInfo
	// Socket counts from the last scan and when it ran; see socketScanInterval.
	connsAt            time.Time
	connsTCP, connsUDP int64
	connsReady         bool
}

// socketScanInterval bounds how often the socket tables are counted. Counting
// established TCP sockets means reading /proc/net/tcp{,6} and /proc/net/udp{,6},
// and the kernel formats every socket on the machine as text for each of those
// reads: on an exit carrying tens of thousands of connections one pass costs
// hundreds of milliseconds, far more than the probe interval justifies. The
// other values are still sampled at the configured rate; only these counts are
// allowed to trail.
const socketScanInterval = 30 * time.Second

// systemInfo describes the machine. It does not change while the process
// runs, so it is read once.
type systemInfo struct {
	arch, platform, kernel, cpuModel string
	cores                            int32
}

func readSystemInfo() *systemInfo {
	info := &systemInfo{arch: runtime.GOARCH, cores: int32(min(runtime.NumCPU(), math.MaxInt32))}
	if f, err := os.Open("/proc/cpuinfo"); err == nil {
		info.cpuModel = cpuModel(f)
		f.Close()
	}
	for _, path := range []string{"/etc/os-release", "/usr/lib/os-release"} {
		if data, err := os.ReadFile(path); err == nil {
			info.platform = osReleaseName(string(data))
			break
		}
	}
	var uts unix.Utsname
	if unix.Uname(&uts) == nil {
		info.kernel = SystemText(unix.ByteSliceToString(uts.Release[:]), MaxSystemText)
	}
	return info
}

func NewSampler() *Sampler { return &Sampler{} }
func cpuTicks(data string) (uint64, uint64, bool) {
	line := strings.SplitN(data, "\n", 2)[0]
	f := strings.Fields(line)
	if len(f) < 5 || f[0] != "cpu" {
		return 0, 0, false
	}
	var total, idle uint64
	for i := 1; i < min(len(f), 9); i++ {
		v, e := strconv.ParseUint(f[i], 10, 64)
		if e != nil {
			return 0, 0, false
		}
		total += v
		if i == 4 || i == 5 {
			idle += v
		}
	}
	return total, idle, true
}
func networkCounters(data string) map[string]netBytes {
	out := map[string]netBytes{}
	for _, line := range strings.Split(data, "\n") {
		pos := strings.LastIndex(line, ":")
		if pos < 0 {
			continue
		}
		name := strings.TrimSpace(line[:pos])
		f := strings.Fields(line[pos+1:])
		if len(f) < 16 {
			continue
		}
		rx, e1 := strconv.ParseUint(f[0], 10, 64)
		tx, e2 := strconv.ParseUint(f[8], 10, 64)
		if e1 == nil && e2 == nil {
			out[name] = netBytes{rx, tx}
		}
	}
	return out
}
func defaultInterfaces(all map[string]netBytes) []string {
	if data, e := os.ReadFile("/proc/net/route"); e == nil {
		for _, line := range strings.Split(string(data), "\n") {
			f := strings.Fields(line)
			if len(f) > 3 && f[1] == "00000000" {
				if _, ok := all[f[0]]; ok {
					return []string{f[0]}
				}
			}
		}
	}
	out := []string{}
	for name := range all {
		if name != "lo" && !strings.HasPrefix(name, "veth") && !strings.HasPrefix(name, "br-") {
			out = append(out, name)
		}
	}
	return out
}

// existingInterfaces returns the configured interfaces that exist, sorted.
func existingInterfaces(configured []string, all map[string]netBytes) []string {
	var names []string
	for _, name := range configured {
		if _, ok := all[name]; ok {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// sampledInterfaces returns the configured interfaces that exist, sorted. A
// missing name, such as a renamed NIC, must not freeze traffic accounting for
// the others; if none exists, the default selection applies.
func sampledInterfaces(configured []string, all map[string]netBytes) []string {
	if names := existingInterfaces(configured, all); len(names) > 0 {
		return names
	}
	names := defaultInterfaces(all)
	sort.Strings(names)
	return names
}

// directionInterfaces selects the interfaces for one rate direction: the
// direction's own list when any of its names exist, else the shared list, else
// the default selection. A server whose ingress and egress use different
// network cards lists the cards for each direction separately.
func directionInterfaces(configured, shared []string, all map[string]netBytes) []string {
	for _, list := range [][]string{configured, shared} {
		if names := existingInterfaces(list, all); len(names) > 0 {
			return names
		}
	}
	return sampledInterfaces(nil, all)
}

// interfaceRates sums receive deltas over rxNames and transmit deltas over
// txNames, so download and upload can come from different cards. Every named
// interface needs a previous sample with non-decreasing counters; otherwise no
// rate is reported for that sample.
func interfaceRates(all, previous map[string]netBytes, rxNames, txNames []string, elapsed float64) (rxMbps, txMbps float64, ready bool) {
	if elapsed <= 0 || len(rxNames) == 0 || len(txNames) == 0 {
		return 0, 0, false
	}
	ready = true
	sum := func(names []string, value func(netBytes) uint64) uint64 {
		var total uint64
		seen := map[string]bool{}
		for _, name := range names {
			if seen[name] {
				continue
			}
			seen[name] = true
			v, ok := all[name]
			old, had := previous[name]
			if !ok || !had || v.rx < old.rx || v.tx < old.tx {
				ready = false
				continue
			}
			total += value(v) - value(old)
		}
		return total
	}
	rx := sum(rxNames, func(v netBytes) uint64 { return v.rx })
	tx := sum(txNames, func(v netBytes) uint64 { return v.tx })
	return float64(rx) * 8 / elapsed / 1e6, float64(tx) * 8 / elapsed / 1e6, ready
}

// diskSpace reports usage as df does. Blocks reserved for root count as
// neither used nor available, so a disk that is full for the unprivileged
// panel, database and agent reads 100% rather than about 95%.
func diskSpace(blocks, free, avail, frsize, bsize uint64) (total, used int64, ok bool) {
	unit := frsize
	if unit == 0 {
		unit = bsize // Linux before 2.6 did not report f_frsize.
	}
	usedBlocks := blocks - min(free, blocks)
	totalBlocks := usedBlocks + avail
	if unit == 0 || totalBlocks < usedBlocks || totalBlocks > math.MaxInt64/unit {
		return 0, 0, false
	}
	return int64(totalBlocks * unit), int64(usedBlocks * unit), totalBlocks > 0
}

// countSockets counts the entries of /proc/net/tcp, tcp6, udp or udp6, for TCP
// only ESTABLISHED ones. Busy nodes list tens of thousands of sockets every
// probe interval, so this reuses one buffer and allocates nothing per line.
func (s *Sampler) countSockets(path string, tcp bool) (int64, bool) {
	f, e := os.Open(path)
	if e != nil {
		return 0, false
	}
	defer f.Close()
	if s.sockets == nil {
		s.sockets = make([]byte, 64<<10)
	}
	return countSocketLines(f, s.sockets, tcp)
}

// countSocketLines counts what splitting each line with strings.Fields would:
// lines of at least four fields whose first is not the "sl" header and, for
// TCP, whose fourth (the state) is 01. A line longer than buf, which kernel
// listings never produce, fails the count as bufio.Scanner's limit did.
func countSocketLines(r io.Reader, buf []byte, tcp bool) (int64, bool) {
	var n int64
	pending := 0
	for {
		read, err := r.Read(buf[pending:])
		data := buf[:pending+read]
		for {
			end := bytes.IndexByte(data, '\n')
			if end < 0 {
				break
			}
			if socketEntry(data[:end], tcp) {
				n++
			}
			data = data[end+1:]
		}
		if err == io.EOF {
			if len(data) > 0 && socketEntry(data, tcp) {
				n++
			}
			return n, true
		}
		if err != nil {
			return n, false
		}
		pending = copy(buf, data)
		if pending == len(buf) {
			return n, false
		}
	}
}

func socketEntry(line []byte, tcp bool) bool {
	var field [4][]byte
	n := 0
	for i := 0; i < len(line) && n < len(field); {
		if asciiSpace(line[i]) {
			i++
			continue
		}
		start := i
		for i < len(line) && !asciiSpace(line[i]) {
			i++
		}
		field[n] = line[start:i]
		n++
	}
	return n == len(field) && string(field[0]) != "sl" && (!tcp || string(field[3]) == "01")
}

// asciiSpace matches strings.Fields on the ASCII text of /proc listings.
func asciiSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\v' || b == '\f' || b == '\r'
}
func (s *Sampler) Sample(c *pb.NodeConfig) *pb.Probe {
	now := time.Now()
	p := &pb.Probe{SampledAt: now.Unix()}
	if s.bootID == "" {
		if data, err := os.ReadFile("/proc/sys/kernel/random/boot_id"); err == nil {
			s.bootID = strings.TrimSpace(string(data))
		}
	}
	p.BootId = s.bootID
	if data, err := os.ReadFile("/proc/uptime"); err == nil {
		p.UptimeSeconds, p.UptimeReady = uptimeSeconds(string(data))
	}
	if data, e := os.ReadFile("/proc/stat"); e == nil {
		total, idle, ok := cpuTicks(string(data))
		if ok {
			if s.cpuSeen && total > s.total && idle >= s.idle {
				p.CpuPercent = max(0, min(100, 100*(1-float64(idle-s.idle)/float64(total-s.total))))
				p.CpuReady = true
			}
			s.total = total
			s.idle = idle
			s.cpuSeen = true
		}
	}
	swapOK := false
	if data, e := os.ReadFile("/proc/meminfo"); e == nil {
		values := parseMeminfo(string(data))
		p.MemoryTotal, p.MemoryUsed, p.MemoryReady = values.memory()
		p.SwapTotal, p.SwapUsed, swapOK = values.swap()
	}
	var disk syscall.Statfs_t
	if e := syscall.Statfs(c.DiskPath, &disk); e == nil {
		// Field types vary by architecture; 32-bit ones use int32 sizes.
		p.DiskTotal, p.DiskUsed, p.DiskReady = diskSpace(uint64(disk.Blocks), uint64(disk.Bfree), uint64(disk.Bavail), uint64(disk.Frsize), uint64(disk.Bsize))
	}
	s.sampleDiskIO(c.DiskPath, now, p)
	if data, e := os.ReadFile("/proc/net/dev"); e == nil {
		all := networkCounters(string(data))
		rxNames := directionInterfaces(c.ProbeRxInterfaces, c.NetworkInterfaces, all)
		txNames := directionInterfaces(c.ProbeTxInterfaces, c.NetworkInterfaces, all)
		p.NetworkCountersReady = s.bootID != "" && len(rxNames) > 0 && len(txNames) > 0
		elapsed := now.Sub(s.last).Seconds()
		rxMbps, txMbps, ready := interfaceRates(all, s.network, rxNames, txNames, elapsed)
		seen := map[string]bool{}
		for _, names := range [][]string{rxNames, txNames} {
			for _, name := range names {
				if seen[name] {
					continue
				}
				seen[name] = true
				v, ok := all[name]
				if ok && v.rx <= math.MaxInt64 && v.tx <= math.MaxInt64 {
					p.NetworkCounters = append(p.NetworkCounters, &pb.InterfaceTraffic{Name: name, RxBytes: int64(v.rx), TxBytes: int64(v.tx)})
				} else {
					p.NetworkCountersReady = false
				}
			}
		}
		if ready {
			p.RxMbps, p.TxMbps, p.NetworkReady = rxMbps, txMbps, true
		}
		s.network = all
		s.last = now
	}
	if s.connsAt.IsZero() || now.Sub(s.connsAt) >= socketScanInterval {
		tcp, tcpOK := s.countSockets("/proc/net/tcp", true)
		tcp6, _ := s.countSockets("/proc/net/tcp6", true)
		udp, udpOK := s.countSockets("/proc/net/udp", false)
		udp6, _ := s.countSockets("/proc/net/udp6", false)
		s.connsTCP, s.connsUDP, s.connsReady, s.connsAt = tcp+tcp6, udp+udp6, tcpOK && udpOK, now
	}
	p.TcpConnections = s.connsTCP
	p.UdpSockets = s.connsUDP
	p.ConnectionsReady = s.connsReady
	if data, e := os.ReadFile("/proc/loadavg"); e == nil {
		f := strings.Fields(string(data))
		if len(f) >= 3 {
			a, e1 := strconv.ParseFloat(f[0], 64)
			b, e2 := strconv.ParseFloat(f[1], 64)
			d, e3 := strconv.ParseFloat(f[2], 64)
			if e1 == nil && e2 == nil && e3 == nil {
				p.Load1 = a
				p.Load5 = b
				p.Load15 = d
				p.LoadReady = true
			}
		}
	}
	s.sampleSystem(p, swapOK)
	return p
}

// sampleSystem adds the machine description, read once, and the process
// count, read on every sample. SystemReady reports that this sample read the
// process count and swap usage.
func (s *Sampler) sampleSystem(p *pb.Probe, swapOK bool) {
	if s.system == nil {
		s.system = readSystemInfo()
	}
	p.Arch, p.Platform, p.Kernel, p.CpuCores = s.system.arch, s.system.platform, s.system.kernel, s.system.cores
	p.CpuModel = s.system.cpuModel
	processes, ok := countProcesses("/proc")
	if ok {
		p.ProcessCount = processes
	}
	p.SystemReady = ok && swapOK
}
