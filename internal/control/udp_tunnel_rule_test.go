package control

import (
	"testing"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

func TestAssignUDPExitProtocols(t *testing.T) {
	udpRule := &pb.Rule{Id: 1, Protocol: "udp", EgressNodeId: 7, TunnelProtocol: "plain_tcp"}
	tcpRule := &pb.Rule{Id: 2, Protocol: "tcp", EgressNodeId: 7, TunnelProtocol: "plain_tcp"}
	noListenerRule := &pb.Rule{Id: 3, Protocol: "udp", EgressNodeId: 8, TunnelProtocol: "plain_tcp"}
	inheritedRule := &pb.Rule{Id: 4, Protocol: "udp", EgressNodeId: 9, TunnelProtocol: "plain_udp"}
	rules := []*pb.Rule{udpRule, tcpRule, noListenerRule, inheritedRule}
	assignUDPExitProtocols(rules, map[int64]string{7: "plain_udp"})
	if udpRule.TunnelProtocol != "plain_udp" {
		t.Fatalf("udp rule tunnel protocol = %q, want plain_udp", udpRule.TunnelProtocol)
	}
	if tcpRule.TunnelProtocol != "plain_tcp" {
		t.Fatalf("tcp rule tunnel protocol = %q, want plain_tcp", tcpRule.TunnelProtocol)
	}
	if noListenerRule.TunnelProtocol != "plain_tcp" {
		t.Fatalf("udp rule without a UDP exit listener = %q, want plain_tcp kept", noListenerRule.TunnelProtocol)
	}
	// An exit whose UDP tunnel is already the rule's value (the legacy layout
	// where the whole tunnel is UDP) is left alone.
	if inheritedRule.TunnelProtocol != "plain_udp" {
		t.Fatalf("rule without a published UDP protocol = %q, want plain_udp kept", inheritedRule.TunnelProtocol)
	}
}
