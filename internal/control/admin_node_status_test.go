package control

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"google.golang.org/grpc/peer"
)

func TestAdminNodeStatusInventory(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := t.Context()
	addServer := func(parent *int64, weight, heartbeatAge, probeAge int) int64 {
		var id int64
		err := f.p.QueryRow(ctx, `INSERT INTO nodes(name, token_hash, last_seen, probe, probe_received_at, probe_interval_seconds, parent_node_id, server_weight)
			VALUES($1, $2, CASE WHEN $3::int >= 0 THEN now()-make_interval(secs=>$3) END, '{"cpu_ready":true,"cpu_percent":42}',
			now()-make_interval(secs=>$4), 5, $5, $6) RETURNING id`, Secret(), Secret(), heartbeatAge, probeAge, parent, weight).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", id) })
		return id
	}
	parent := addServer(nil, 3, 0, 0)
	stale := addServer(&parent, 9, 0, 60)
	offline := addServer(nil, 1, 60, 0)
	pending := addServer(nil, 1, -1, 60)
	if _, err := f.p.Exec(ctx, "UPDATE nodes SET terminal_url='https://console.example.test/terminal' WHERE id=$1", stale); err != nil {
		t.Fatal(err)
	}
	var planGroup int64
	if err := f.p.QueryRow(ctx, "INSERT INTO node_groups(name) VALUES($1) RETURNING id", Secret()).Scan(&planGroup); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.p.Exec(context.Background(), "DELETE FROM node_groups WHERE id=$1", planGroup) })
	if _, err := f.p.Exec(ctx, "INSERT INTO node_group_members(group_id,node_id) VALUES($1,$2),($1,$3)", planGroup, parent, offline); err != nil {
		t.Fatal(err)
	}
	const endpoint = "admin/node-status"
	securityStatus(t, f.request(0, endpoint, "GET", nil), 401)
	securityStatus(t, f.request(f.user, endpoint, "GET", nil), 403)
	w := f.request(f.admin, endpoint, "GET", nil)
	securityStatus(t, w, 200)
	if strings.Contains(w.Body.String(), `"token"`) || strings.Contains(w.Body.String(), `"token_hash"`) {
		t.Fatal("inventory returned credentials")
	}
	if strings.Contains(w.Body.String(), "console.example.test") || strings.Contains(w.Body.String(), `"terminal_url"`) {
		t.Fatal("inventory returned a raw terminal URL")
	}
	type member struct {
		ID                 int64
		Bound              bool
		Weight             int
		TerminalConfigured bool `json:"terminal_configured"`
		Online             bool
		Metrics            map[string]any
	}
	var result []struct {
		ID      int64
		Servers []member
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	var foundMembers, foundOffline, foundPending bool
	for _, node := range result {
		switch node.ID {
		case parent:
			if len(node.Servers) != 2 {
				t.Fatalf("node has %d servers", len(node.Servers))
			}
			a, b := node.Servers[0], node.Servers[1]
			foundMembers = a.ID == parent && a.Bound && a.Online && a.Weight == 3 && a.Metrics["cpu_percent"] == float64(42) &&
				!a.TerminalConfigured && b.ID == stale && b.Bound && b.Online && b.Weight == 9 && b.Metrics == nil && b.TerminalConfigured
		case offline:
			foundOffline = len(node.Servers) == 1 && node.Servers[0].Bound && !node.Servers[0].Online && node.Servers[0].Metrics == nil
		case pending:
			foundPending = len(node.Servers) == 1 && !node.Servers[0].Bound && !node.Servers[0].Online && node.Servers[0].Metrics == nil
		case stale:
			t.Fatal("physical member appeared as its own node")
		}
	}
	if !foundMembers || !foundOffline || !foundPending {
		t.Fatalf("members=%v, offline=%v, pending=%v", foundMembers, foundOffline, foundPending)
	}
}

func TestStatusIPDiscoveryCadence(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := context.Background()
	var id int64
	if err := f.p.QueryRow(ctx, "INSERT INTO nodes(name,token_hash) VALUES($1,$2) RETURNING id", Secret(), Secret()).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.p.Exec(ctx, "DELETE FROM nodes WHERE id=$1", id) })
	stream := &StreamServer{Server: f.s}
	report := &pb.AgentMessage{InstanceId: Secret(), ProtocolVersion: 39}
	check := func(want bool) {
		t.Helper()
		out, err := stream.exchange(ctx, f.p, id, report)
		if err != nil || out.Node.ReportPublicIp != want {
			t.Fatalf("want discovery=%v, exchange error=%v", want, err)
		}
	}
	check(true)
	report.PublicIp = &pb.PublicIPStatus{CheckedUnix: 1} // failed discovery, node clock unavailable
	check(false)
	report.PublicIp = nil
	check(false)
	if _, err := f.p.Exec(ctx, "UPDATE node_ip_state SET checked_unix=checked_unix-3601 WHERE node_id=$1", id); err != nil {
		t.Fatal(err)
	}
	check(true)
	report.PublicIp = &pb.PublicIPStatus{Ipv4: "1.1.1.1", CheckedUnix: 2}
	check(false)
	report.PublicIp = nil
	check(false)
	var ipv4 string
	if err := f.p.QueryRow(ctx, "SELECT ipv4 FROM node_ip_state WHERE node_id=$1", id).Scan(&ipv4); err != nil || ipv4 != "1.1.1.1" {
		t.Fatalf("missing inventory address, error=%v", err)
	}
}

func TestStatusIPSources(t *testing.T) {
	s := New(nil)
	for _, addr := range []string{"0.0.0.0", "::", "127.0.0.1", "192.168.4.5", "100.65.6.7"} {
		if got := s.directStatusIP(&peer.Peer{Addr: &net.TCPAddr{IP: net.ParseIP(addr), Port: 8080}}); got != "" {
			t.Errorf("unexpected public IP for %s", addr)
		}
	}
	if err := s.SetTrustedProxies("1.2.3.0/24"); err != nil {
		t.Fatal(err)
	}
	for addr, want := range map[string]string{"1.2.3.4": "", "1.1.1.1": "1.1.1.1"} {
		if got := s.directStatusIP(&peer.Peer{Addr: &net.TCPAddr{IP: net.ParseIP(addr), Port: 8080}}); got != want {
			t.Errorf("directStatusIP(%s) = %s, want %s", addr, got, want)
		}
	}
	if configuredStatusAddress("0.0.0.0") != "" || configuredStatusAddress("[::]") != "" || configuredStatusAddress("exit.example") != "exit.example" {
		t.Fatal("incorrect configured address")
	}
}
