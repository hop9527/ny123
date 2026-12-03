package agent

import (
	"io"
	"math"
	"math/rand/v2"
	"sync/atomic"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

// forwardedTraffic counts the payload this Agent relays: for its rules and,
// on an exit server, for the ingress servers tunnelling through it. Upload is
// what clients send toward their targets, download what comes back to them.
// Bytes are counted as they are written on, without any tunnel framing, so
// traffic relayed through an ingress and an exit counts once on each.
// Health checks, control traffic and other programs on the server are not
// counted. The counters start at zero with each Engine; epoch names that
// counting session so the panel can tell a restart from a stale report.
type forwardedTraffic struct {
	upload   atomic.Int64
	download atomic.Int64
	epoch    int64
	started  time.Time
}

// start begins a counting session. NewEngine calls it before anything is
// relayed.
func (f *forwardedTraffic) start(now time.Time) {
	f.epoch = rand.Int64N(math.MaxInt64) + 1
	f.started = now
}

// forwardedSample is the previous sample, from which the next one's rates are
// measured.
type forwardedSample struct {
	at               time.Time
	upload, download int64
}

// record adds the counters to p, with the rates since the previous sample or,
// for the first sample, since counting began.
func (f *forwardedTraffic) record(p *pb.Probe, previous *forwardedSample, now time.Time) {
	upload, download := f.upload.Load(), f.download.Load()
	if previous.at.IsZero() {
		previous.at = f.started
	}
	p.ForwardedUploadBytes = upload
	p.ForwardedDownloadBytes = download
	p.ForwardedEpoch = f.epoch
	p.ForwardedSeconds = int64(max(0, now.Sub(f.started)) / time.Second)
	p.ForwardedUploadMbps, p.ForwardedDownloadMbps = 0, 0
	if elapsed := now.Sub(previous.at).Seconds(); elapsed > 0 {
		p.ForwardedUploadMbps = float64(upload-previous.upload) * 8 / elapsed / 1e6
		p.ForwardedDownloadMbps = float64(download-previous.download) * 8 / elapsed / 1e6
	}
	p.ForwardedReady = true
	*previous = forwardedSample{at: now, upload: upload, download: download}
}

// countingWriter adds the bytes it writes to a forwarded-traffic counter.
type countingWriter struct {
	w       io.Writer
	counter *atomic.Int64
}

func (c countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	if n > 0 {
		c.counter.Add(int64(n))
	}
	return n, err
}

// datagramBytes is the payload of the first n datagrams.
func datagramBytes(datagrams [][]byte, n int) int64 {
	var total int64
	for _, p := range datagrams[:min(n, len(datagrams))] {
		total += int64(len(p))
	}
	return total
}
