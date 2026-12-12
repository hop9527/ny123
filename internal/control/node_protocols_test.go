package control

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
)

type savedNode struct {
	ID               int64
	TunnelProtocol   string
	TunnelListenHost string
	TunnelListenPort int
	TunnelPublicHost string
	AllowDirect      bool
	IngressEnabled   bool
}

// readSavedNode reads back the fields a partial save must not disturb.
func readSavedNode(t *testing.T, f *securityFixture, id int64) savedNode {
	t.Helper()
	row := savedNode{ID: id}
	err := f.p.QueryRow(context.Background(), `SELECT tunnel_protocol,tunnel_listen_host,tunnel_listen_port,tunnel_public_host,allow_direct,ingress_enabled FROM nodes WHERE id=$1`, id).
		Scan(&row.TunnelProtocol, &row.TunnelListenHost, &row.TunnelListenPort, &row.TunnelPublicHost, &row.AllowDirect, &row.IngressEnabled)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

// A dialog saves its own section. The transport one sends the transport fields
// and nothing else, so a save that rebuilt the node from its typed struct would
// blank the tunnel address and fail with "节点配置参数无效" — exactly what the
// 编辑传输协议 dialog used to do.
func TestNodeTransportSaveKeepsTheAddressItDoesNotShow(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := context.Background()
	created := f.request(f.admin, "admin/nodes", "POST", map[string]any{
		"name":               Secret(),
		"listen_host":        "0.0.0.0",
		"port_min":           1024,
		"port_max":           65535,
		"tunnel_listen_host": "10.1.2.3",
		"tunnel_listen_port": 30124,
		"tunnel_public_host": "10.1.2.3",
	})
	securityStatus(t, created, 200)
	var node struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &node); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.p.Exec(ctx, "DELETE FROM nodes WHERE id=$1", node.ID) })

	before := readSavedNode(t, f, node.ID)
	if before.TunnelListenHost != "10.1.2.3" || before.TunnelListenPort != 30124 || before.TunnelPublicHost != "10.1.2.3" {
		t.Fatalf("fixture did not store the tunnel address: %+v", before)
	}

	path := fmt.Sprintf("admin/nodes/%d/protocols", node.ID)
	securityStatus(t, f.request(f.admin, path, "PUT", map[string]any{"tunnel_transport": "h3"}), 200)

	after := readSavedNode(t, f, node.ID)
	if after.TunnelProtocol != "tls_h3" {
		t.Fatalf("transport was not stored: %q", after.TunnelProtocol)
	}
	if after.TunnelListenHost != before.TunnelListenHost || after.TunnelListenPort != before.TunnelListenPort || after.TunnelPublicHost != before.TunnelPublicHost {
		t.Fatalf("a transport-only save changed the tunnel address: before %+v, after %+v", before, after)
	}
	if after.AllowDirect != before.AllowDirect || after.IngressEnabled != before.IngressEnabled {
		t.Fatalf("a transport-only save changed node flags: before %+v, after %+v", before, after)
	}

	// Changing transport alone keeps TLS. Plain TCP requires choosing it.
	securityStatus(t, f.request(f.admin, path, "PUT", map[string]any{"tunnel_transport": "raw_tcp"}), 200)
	if back := readSavedNode(t, f, node.ID); back.TunnelProtocol != "tls_tcp" || back.TunnelListenPort != 30124 {
		t.Fatalf("transport-only save lost TLS or the address: %+v", back)
	}
	securityStatus(t, f.request(f.admin, path, "PUT", map[string]any{"tunnel_security": "none"}), 200)
	if back := readSavedNode(t, f, node.ID); back.TunnelProtocol != "plain_tcp" || back.TunnelListenPort != 30124 {
		t.Fatalf("switching back lost the transport or the address: %+v", back)
	}
}

// The basic dialog omits every transport field, so saving it must leave the
// tunnel configuration untouched.
func TestNodeBasicSaveKeepsTheTransportItDoesNotShow(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := context.Background()
	created := f.request(f.admin, "admin/nodes", "POST", map[string]any{
		"name":               Secret(),
		"listen_host":        "0.0.0.0",
		"port_min":           1024,
		"port_max":           65535,
		"tunnel_protocol":    "tls_tcp",
		"tunnel_listen_host": "10.9.9.9",
		"tunnel_listen_port": 30200,
		"tunnel_public_host": "10.9.9.9",
	})
	securityStatus(t, created, 200)
	var node struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &node); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.p.Exec(ctx, "DELETE FROM nodes WHERE id=$1", node.ID) })
	before := readSavedNode(t, f, node.ID)
	if before.TunnelProtocol != "tls_tcp" {
		t.Fatalf("fixture did not store the transport: %+v", before)
	}

	path := fmt.Sprintf("admin/nodes/%d/basic", node.ID)
	securityStatus(t, f.request(f.admin, path, "PUT", map[string]any{"name": Secret(), "listen_host": "0.0.0.0", "port_min": 1024, "port_max": 65535}), 200)

	after := readSavedNode(t, f, node.ID)
	if after.TunnelProtocol != "tls_tcp" || after.TunnelListenHost != "10.9.9.9" || after.TunnelListenPort != 30200 {
		t.Fatalf("a basic-only save changed the tunnel configuration: before %+v, after %+v", before, after)
	}

	// An IP address is a valid endpoint, but enabling a TLS exit still
	// requires a DNS name. A rejected save must not change the node.
	path = fmt.Sprintf("admin/nodes/%d/protocols", node.ID)
	securityStatus(t, f.request(f.admin, path, "PUT", map[string]any{"tunnel_exit_enabled": true}), 400)
	securityStatus(t, f.request(f.admin, path, "PUT", map[string]any{"tunnel_exit_enabled": true, "tls": map[string]any{"server_name": "relay.example.test"}}), 200)
}

// Switching transport on an exit breaks every ingress link and rule that dials
// it, so the dialog reads the blast radius from the same response that carries
// the config. Both counters must be present even when they are zero.
func TestNodeProtocolsReportTransportChangeImpact(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := context.Background()
	created := f.request(f.admin, "admin/nodes", "POST", map[string]any{
		"name":               Secret(),
		"listen_host":        "0.0.0.0",
		"port_min":           1024,
		"port_max":           65535,
		"tunnel_listen_host": "10.7.7.7",
		"tunnel_listen_port": 30300,
		"tunnel_public_host": "10.7.7.7",
	})
	securityStatus(t, created, 200)
	var node struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &node); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.p.Exec(ctx, "DELETE FROM nodes WHERE id=$1", node.ID) })

	got := f.request(f.admin, fmt.Sprintf("admin/nodes/%d/protocols", node.ID), "GET", nil)
	securityStatus(t, got, 200)
	var body struct {
		LinkedIngressCount *int64 `json:"linked_ingress_count"`
		EgressRuleCount    *int64 `json:"egress_rule_count"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.LinkedIngressCount == nil || body.EgressRuleCount == nil {
		t.Fatalf("protocols response omitted the change impact: %s", got.Body.String())
	}
	if *body.LinkedIngressCount != 0 || *body.EgressRuleCount != 0 {
		t.Fatalf("a fresh node reported existing dependants: %s", got.Body.String())
	}
}
