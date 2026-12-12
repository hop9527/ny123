package control

import (
	"encoding/json"
	"math"
	"strings"
	"time"

	"github.com/nekopass/nekopass/internal/probe"
	pb "github.com/nekopass/nekopass/internal/protocol"
	"google.golang.org/protobuf/proto"
)

// userProbeHidden removes the machine description from probes shown to
// users (jsonb minus text[]): it is for administrators, and users keep the
// fields they had before Agents reported it. The forwarding session and its
// age are only for the panel.
const userProbeHidden = `-'{arch,platform,kernel,cpu_model,cpu_cores,process_count,swap_total,swap_used,system_ready,forwarded_epoch,forwarded_seconds}'::text[]`

// cleanProbeSystem bounds the machine description an Agent reports before it
// is stored and shown: an Agent is not trusted to send display-safe text, and
// a bad description must not discard the measurements around it.
func cleanProbeSystem(p *pb.Probe) {
	p.Arch = probe.SystemText(p.Arch, 32)
	p.Platform = probe.SystemText(p.Platform, probe.MaxSystemText)
	p.Kernel = probe.SystemText(p.Kernel, probe.MaxSystemText)
	p.CpuModel = probe.SystemText(p.CpuModel, probe.MaxSystemText)
	if p.CpuCores < 0 || p.CpuCores > 1<<16 {
		p.CpuCores = 0
	}
	if p.ProcessCount < 0 || p.SwapTotal < 0 || p.SwapUsed < 0 || p.SwapUsed > p.SwapTotal {
		p.ProcessCount, p.SwapTotal, p.SwapUsed, p.SystemReady = 0, 0, 0, false
	}
}

func validProbeForwarding(p *pb.Probe) bool {
	return p.ForwardedReady && p.ForwardedEpoch > 0 && p.ForwardedUploadBytes >= 0 && p.ForwardedDownloadBytes >= 0 &&
		p.ForwardedSeconds >= 0 && usableRate(p.ForwardedUploadMbps) && usableRate(p.ForwardedDownloadMbps)
}

// cleanProbeForwarding drops forwarding counters and rates that no Agent
// could have reported, keeping the rest of the sample.
func cleanProbeForwarding(p *pb.Probe) {
	if validProbeForwarding(p) {
		return
	}
	p.ForwardedReady, p.ForwardedEpoch, p.ForwardedSeconds = false, 0, 0
	p.ForwardedUploadBytes, p.ForwardedDownloadBytes = 0, 0
	p.ForwardedUploadMbps, p.ForwardedDownloadMbps = 0, 0
}

// Only the ordering fields are needed from the stored probe. Byte counters
// stay out of its JSON and are checked against the per-session ledger.
type probeStamp struct {
	SampledAt        int64 `json:"sampled_at"`
	Epoch            int64 `json:"forwarded_epoch"`
	Seconds          int64 `json:"forwarded_seconds"`
	upload, download int64
}

func stampForProbe(p *pb.Probe) probeStamp {
	s := probeStamp{SampledAt: p.SampledAt}
	if validProbeForwarding(p) {
		s.Epoch, s.Seconds = p.ForwardedEpoch, p.ForwardedSeconds
		s.upload, s.download = p.ForwardedUploadBytes, p.ForwardedDownloadBytes
	}
	return s
}

func (s probeStamp) newerThan(old probeStamp) bool {
	if s.Epoch == 0 {
		return s.SampledAt > old.SampledAt
	}
	// A restarted Agent can be behind on wall time. Within a session
	// age and cumulative counters are monotonic, even across clock steps.
	if s.Epoch != old.Epoch {
		return true
	}
	if s.Seconds < old.Seconds || s.upload < old.upload || s.download < old.download {
		return false
	}
	return s.Seconds > old.Seconds || s.SampledAt > old.SampledAt
}

func usableRate(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 }

// publicProbeJSON is the stored and displayed form of a sample: the machine
// description is bounded, the boot identity, the interface counters and the
// forwarding session stay on the Agent's side. The status page also keeps the
// result in memory, so it must never hold what the database may not.
func publicProbeJSON(p *pb.Probe) (json.RawMessage, error) {
	public := proto.Clone(p).(*pb.Probe)
	cleanProbeForwarding(public)
	public.BootId = ""
	public.NetworkCounters = nil
	public.NetworkCountersReady = false
	public.ForwardedUploadBytes, public.ForwardedDownloadBytes = 0, 0
	cleanProbeSystem(public)
	return json.Marshal(public)
}

func validProbe(p *pb.Probe) bool {
	for _, v := range []float64{p.CpuPercent, p.RxMbps, p.TxMbps, p.Load1, p.Load5, p.Load15, p.DiskReadBytesPerSecond, p.DiskWriteBytesPerSecond} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return false
		}
	}
	// A sample from the far future would stay "newest" and freeze the probe.
	if p.SampledAt > time.Now().Add(24*time.Hour).Unix() {
		return false
	}
	if p.UptimeSeconds < 0 || len(p.BootId) > 128 || len(p.DiskDevice) > 128 || strings.ContainsAny(p.BootId+p.DiskDevice, "\r\n\x00") || len(p.NetworkCounters) > 128 {
		return false
	}
	seen := map[string]bool{}
	var rx, tx int64
	for _, v := range p.NetworkCounters {
		if v == nil || v.Name == "" || len(v.Name) > 128 || strings.ContainsAny(v.Name, "\r\n\x00") || seen[v.Name] || v.RxBytes < 0 || v.TxBytes < 0 || v.RxBytes > math.MaxInt64-rx || v.TxBytes > math.MaxInt64-tx {
			return false
		}
		seen[v.Name] = true
		rx += v.RxBytes
		tx += v.TxBytes
	}
	if p.NetworkCountersReady && (p.BootId == "" || len(p.NetworkCounters) == 0) {
		return false
	}
	return p.SampledAt > 0 && p.CpuPercent <= 100 && p.MemoryTotal >= 0 && p.MemoryUsed >= 0 && p.MemoryUsed <= p.MemoryTotal && p.DiskTotal >= 0 && p.DiskUsed >= 0 && p.DiskUsed <= p.DiskTotal && p.TcpConnections >= 0 && p.UdpSockets >= 0
}
