package agent

import (
	"context"
	"time"

	"github.com/nekopass/nekopass/internal/probe"
	pb "github.com/nekopass/nekopass/internal/protocol"
	"google.golang.org/protobuf/proto"
)

func defaultNodeConfig() *pb.NodeConfig {
	return &pb.NodeConfig{Enabled: true, ListenHost: "0.0.0.0", PortMin: 1024, PortMax: 65535, MaxConnections: 10000, DialTimeoutSeconds: 8, IdleTimeoutSeconds: 300, ProbeIntervalSeconds: 5, DiskPath: "/"}
}
func (e *Engine) nodeConfiguration() *pb.NodeConfig {
	if c := e.node.Load(); c != nil {
		return proto.Clone(c).(*pb.NodeConfig)
	}
	return defaultNodeConfig()
}
func (e *Engine) collectProbe(ctx context.Context) {
	sampler := probe.NewSampler()
	var forwarded forwardedSample
	for {
		c := e.nodeConfiguration()
		if p := sampler.Sample(c); p != nil {
			e.publishProbe(p, &forwarded, time.Now())
		}
		interval := max(int32(1), c.ProbeIntervalSeconds)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(interval) * time.Second):
		}
	}
}

// publishProbe stores a sample for the next report, with the traffic the
// Agent forwarded. The panel counts traffic from that, so the interface
// counters, which include every other program on the server, are not sent.
func (e *Engine) publishProbe(p *pb.Probe, previous *forwardedSample, now time.Time) {
	p.BootId, p.NetworkCounters, p.NetworkCountersReady = "", nil, false
	e.forwarded.record(p, previous, now)
	e.probe.Store(p)
}
