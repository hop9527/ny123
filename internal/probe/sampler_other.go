//go:build !linux

package probe

import pb "github.com/nekopass/nekopass/internal/protocol"

// Sampler reports nothing outside Linux: those builds serve development
// only, and a probe without measurements, even one with just the machine
// description, would show such a host as reporting.
type Sampler struct{}

func NewSampler() *Sampler                           { return &Sampler{} }
func (s *Sampler) Sample(c *pb.NodeConfig) *pb.Probe { return nil }
