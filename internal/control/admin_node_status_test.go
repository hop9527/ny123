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
	addGroup := func() int64 {
		var id int64
		if err := f.p.QueryRow(ctx, "INSERT INTO node_groups(name) VALUES($1) RETURNING id", Secret()).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = f.p.Exec(context.Background(), "DELETE FROM node_groups WHERE id=$1", id) })
		return id
	}
	addServer := func(heartbeatAge, probeAge int) int64 {
		var id int64
		err := f.p.QueryRow(ctx, `INSERT INTO nodes(name, token_hash, last_seen, probe, probe_received_at, probe_interval_seconds)
			VALUES($1, $2, now()-make_interval(secs=>$3), '{"cpu_ready":true,"cpu_percent":42}',
				now()-make_interval(secs=>$4), 5) RETURNING id`, Secret(), Secret(), heartbeatAge, probeAge).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", id) })
		return id
	}
	group, empty := addGroup(), addGroup()
	fresh, stale, offline := addServer(0, 0), addServer(0, 60), addServer(60, 0)
	if _, err := f.p.Exec(ctx, "INSERT INTO node_group_members(group_id,node_id,role) VALUES($1,$2,'active'),($1,$3,'standby')", group, fresh, stale); err != nil {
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
	type member struct {
		ID      int64
		Role    string
		Online  bool
		Metrics map[string]any
	}
	var result []struct {
		ID      *int64
		Servers []member
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	var foundMembers, foundEmpty, foundUnassigned bool
	for _, g := range result {
		switch {
		case g.ID == nil:
			for _, s := range g.Servers {
				if s.ID == offline {
					foundUnassigned = !s.Online && s.Metrics == nil
				}
			}
		case *g.ID == empty:
			foundEmpty = g.Servers != nil && len(g.Servers) == 0
		case *g.ID == group && len(g.Servers) == 2:
			a, b := g.Servers[0], g.Servers[1]
			foundMembers = a.ID == fresh && a.Online && a.Metrics["cpu_percent"] == float64(42) &&
				b.ID == stale && b.Online && b.Role == "standby" && b.Metrics == nil
		}
	}
	if !foundMembers || !foundEmpty || !foundUnassigned {
		t.Fatalf("group members=%v, empty group=%v, unassigned offline server=%v", foundMembers, foundEmpty, foundUnassigned)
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
