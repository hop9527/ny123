package control

import (
	"encoding/json"
	"testing"
)

// storedNode is the node a partial save starts from: everything the dialogs do
// not show, as the database holds it.
func storedNode() NodeInput {
	return NodeInput{
		Name:              "专线出口",
		Enabled:           true,
		ListenHost:        "0.0.0.0",
		PortMin:           1024,
		PortMax:           65535,
		AllowDirect:       true,
		IngressEnabled:    true,
		TunnelExitEnabled: true,
		TunnelTransport:   "raw_tcp",
		TunnelSecurity:    "none",
		TunnelProtocol:    "plain_tcp",
		TunnelListenHost:  "40.50.0.28",
		TunnelListenPort:  30124,
		TunnelPublicHost:  "40.50.0.28",
	}
}

// The transport dialog sends the transport and nothing else. Merging it must
// leave the address it never showed untouched — the bug was that the decoded
// struct was marshalled back and every omitted field reset to its zero value.
func TestMergeNodePartialKeepsFieldsTheDialogOmits(t *testing.T) {
	stored := storedNode()
	raw := json.RawMessage(`{"tunnel_transport":"h3"}`)
	if err := mergeNodePartial(&stored, raw); err != nil {
		t.Fatal(err)
	}
	if stored.TunnelTransport != "h3" {
		t.Fatalf("the sent key was not applied: %q", stored.TunnelTransport)
	}
	if stored.TunnelListenHost != "40.50.0.28" || stored.TunnelListenPort != 30124 || stored.TunnelPublicHost != "40.50.0.28" {
		t.Fatalf("the tunnel address was reset: %+v", stored)
	}
	if !stored.AllowDirect || !stored.IngressEnabled || !stored.TunnelExitEnabled {
		t.Fatalf("node flags were reset: %+v", stored)
	}
	if stored.Name != "专线出口" || stored.ListenHost != "0.0.0.0" || stored.MaxConnections != 0 {
		t.Fatalf("unrelated fields were reset: %+v", stored)
	}
}

// A basic dialog save carries none of the transport fields.
func TestMergeNodePartialKeepsTheTransportTheBasicDialogOmits(t *testing.T) {
	stored := storedNode()
	if err := mergeNodePartial(&stored, json.RawMessage(`{"name":"改名后"}`)); err != nil {
		t.Fatal(err)
	}
	if stored.Name != "改名后" {
		t.Fatalf("the sent key was not applied: %q", stored.Name)
	}
	if stored.TunnelProtocol != "plain_tcp" || stored.TunnelListenHost != "40.50.0.28" || stored.TunnelListenPort != 30124 {
		t.Fatalf("a basic save reset the transport: %+v", stored)
	}
}

// False is a real value: a dialog that switches a flag off must be able to.
func TestMergeNodePartialAppliesExplicitFalse(t *testing.T) {
	stored := storedNode()
	if err := mergeNodePartial(&stored, json.RawMessage(`{"allow_direct":false,"ingress_enabled":false}`)); err != nil {
		t.Fatal(err)
	}
	if stored.AllowDirect || stored.IngressEnabled {
		t.Fatalf("an explicit false was ignored: %+v", stored)
	}
	if stored.TunnelListenHost != "40.50.0.28" || stored.TunnelProtocol != "plain_tcp" {
		t.Fatalf("the transport was reset: %+v", stored)
	}
}

// This is the shape the old code used: marshal the decoded section struct and
// unmarshal it over the stored node. It documents why the dialog failed with
// "节点配置参数无效" — the zero values of the omitted fields win.
func TestMarshallingTheSectionStructResetsOmittedFields(t *testing.T) {
	var section NodeProtocolsInput // what decode produced from {"tunnel_transport":"h3"}
	section.TunnelTransport = "h3"
	data, err := json.Marshal(section)
	if err != nil {
		t.Fatal(err)
	}
	broken := storedNode()
	if err := json.Unmarshal(data, &broken); err != nil {
		t.Fatal(err)
	}
	if broken.TunnelListenHost != "" || broken.TunnelListenPort != 0 {
		t.Fatalf("expected the old approach to blank the address, got %+v", broken)
	}
}
