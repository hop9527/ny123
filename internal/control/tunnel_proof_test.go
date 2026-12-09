package control

import (
	"testing"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

func TestTunnelProofAllowedRequiresBothEnds(t *testing.T) {
	for _, c := range []struct {
		name            string
		ingress, egress int32
		want            bool
	}{
		{name: "both upgraded", ingress: pb.TunnelProofVersion, egress: pb.TunnelProofVersion, want: true},
		{name: "both newer", ingress: pb.TunnelProofVersion + 5, egress: pb.TunnelProofVersion + 1, want: true},
		{name: "ingress behind", ingress: pb.TunnelProofVersion - 1, egress: pb.TunnelProofVersion, want: false},
		{name: "egress behind", ingress: pb.TunnelProofVersion, egress: pb.TunnelProofVersion - 1, want: false},
		{name: "both behind", ingress: 40, egress: 41, want: false},
		{name: "unknown versions", ingress: 0, egress: 0, want: false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := tunnelProofAllowed(c.ingress, c.egress); got != c.want {
				t.Fatalf("tunnelProofAllowed(%d, %d) = %v, want %v", c.ingress, c.egress, got, c.want)
			}
		})
	}
}
