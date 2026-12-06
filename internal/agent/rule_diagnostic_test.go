package agent

import (
	"context"
	"errors"
	"net/netip"
	"testing"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

func TestDiagnosticErrorMapsCause(t *testing.T) {
	cases := []struct {
		err  error
		want pb.DiagnosticStatus
	}{
		{errDiagnosticChanged, pb.DiagnosticStatus_DIAGNOSTIC_CHANGED},
		{errDiagnosticPolicy, pb.DiagnosticStatus_DIAGNOSTIC_POLICY},
		{context.DeadlineExceeded, pb.DiagnosticStatus_DIAGNOSTIC_TIMEOUT},
		{errors.New("socket closed"), pb.DiagnosticStatus_DIAGNOSTIC_UNAVAILABLE},
	}
	for _, c := range cases {
		if got := diagnosticError(c.err, pb.DiagnosticStatus_DIAGNOSTIC_UNAVAILABLE); got != c.want {
			t.Errorf("%v mapped to %v, want %v", c.err, got, c.want)
		}
	}
}

func TestDiagnosticResolveLiteralAddress(t *testing.T) {
	addresses, err := diagnosticResolve(context.Background(), "2001:db8::1")
	if err != nil || len(addresses) != 1 || addresses[0].String() != "2001:db8::1" {
		t.Fatalf("literal lookup: %v %v", addresses, err)
	}
	mapped, err := diagnosticResolve(context.Background(), "::ffff:203.0.113.9")
	if err != nil || len(mapped) != 1 || mapped[0].Is4In6() || mapped[0].String() != "203.0.113.9" {
		t.Fatalf("mapped address must be unmapped: %v %v", mapped, err)
	}
}

func TestDiagnosticProtectedHostRefusesOwnName(t *testing.T) {
	_, err := diagnosticProtectedAddresses(context.Background(), "node.example.com", []string{"NODE.example.com."})
	if !errors.Is(err, errDiagnosticPolicy) {
		t.Fatalf("a rule may not ping the node's own name: %v", err)
	}
}

func TestDiagnosticAddressDenied(t *testing.T) {
	var engine Engine
	blocked := map[netip.Addr]bool{netip.MustParseAddr("203.0.113.5"): true}
	if !engine.diagnosticAddressDenied(netip.MustParseAddr("203.0.113.5"), blocked) {
		t.Error("a protected address must be denied")
	}
	for _, loopback := range []string{"127.0.0.1", "::1"} {
		if !engine.diagnosticAddressDenied(netip.MustParseAddr(loopback), blocked) {
			t.Errorf("%s must be denied by the default policy", loopback)
		}
	}
	if engine.diagnosticAddressDenied(netip.MustParseAddr("1.1.1.1"), blocked) {
		t.Error("a public address must be allowed")
	}
}

func TestRuleDiagnosticRefusesStaleRevision(t *testing.T) {
	var engine Engine
	engine.node.Store(&pb.NodeConfig{Enabled: true})
	engine.diagnosticRevision = 9
	task := &pb.RuleDiagnosticTask{RuleId: 3, UserId: 1, IngressNodeId: 42, Revision: 8}
	if engine.diagnosticRuleCurrent(task) {
		t.Fatal("a task from an older revision must not run")
	}
	task.Revision = 9
	if !engine.diagnosticRuleCurrent(task) {
		t.Fatal("the current revision must run")
	}
}
