package control

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestAdminNodeTrafficAndOnlineDevices(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := t.Context()
	add := func(parent any, enabled, online bool) int64 {
		t.Helper()
		var id int64
		err := f.p.QueryRow(ctx, `INSERT INTO nodes(name,token_hash,parent_node_id,enabled,last_seen)
			VALUES($1,$2,$3,$4,CASE WHEN $5 THEN now() ELSE now()-interval '1 hour' END) RETURNING id`,
			Secret(), Secret(), parent, enabled, online).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", id) })
		return id
	}
	parent := add(nil, true, true)
	live := add(parent, true, true)
	offline := add(parent, true, false)
	disabled := add(parent, false, true)
	empty := add(nil, true, false)
	unmeasured := add(nil, false, false)
	add(unmeasured, true, true)
	_, err := f.p.Exec(ctx, `INSERT INTO node_probe_counters(node_id,boot_id,sampled_at,received_at,counters)
		SELECT id,'boot',1,now(),'{}' FROM nodes WHERE id=ANY($1)`, []int64{parent, live, offline, disabled, empty})
	if err != nil {
		t.Fatal(err)
	}
	// One row per server today, plus another day on the same server. Offline
	// and disabled machines still contribute the bytes observed today.
	_, err = f.p.Exec(ctx, `INSERT INTO node_probe_traffic_daily(node_id,day,rx_bytes,tx_bytes)
		SELECT node_id,(now() AT TIME ZONE 'Asia/Shanghai')::date-age,rx,tx FROM (VALUES
		($1::bigint,0,10,20),($2::bigint,0,30,40),($3::bigint,0,50,60),
		($4::bigint,0,70,80),($1::bigint,1,300,500)) v(node_id,age,rx,tx)`, parent, live, offline, disabled)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.p.Exec(ctx, `INSERT INTO node_probe_traffic_totals(owner_id,server_id,total_bytes) VALUES
		($1,$1,830),($1,$2,70),($1,$3,110),($1,$4,150),($5,$5,0)`, parent, live, offline, disabled, empty)
	if err != nil {
		t.Fatal(err)
	}
	w := f.request(f.admin, "admin/nodes", "GET", nil)
	securityStatus(t, w, 200)
	type counts struct {
		ID      int64
		Traffic json.RawMessage `json:"today_traffic_bytes"`
		Total   json.RawMessage `json:"total_traffic_bytes"`
		Online  int             `json:"online_server_count"`
		Servers int             `json:"server_count"`
	}
	var rows []counts
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	byID := make(map[int64]counts)
	for _, row := range rows {
		byID[row.ID] = row
	}
	for _, expected := range []struct {
		id      int64
		traffic string
		total   string
		online  int
		servers int
	}{{parent, "360", "1160", 2, 4}, {empty, "0", "0", 0, 1}, {unmeasured, "null", "null", 0, 2}} {
		row := byID[expected.id]
		if row.Online != expected.online || row.Servers != expected.servers || string(row.Traffic) != expected.traffic || string(row.Total) != expected.total {
			t.Errorf("node %d: got online=%d servers=%d today=%s total=%s, want %+v", expected.id, row.Online, row.Servers, row.Traffic, row.Total, expected)
		}
	}
	if _, ok := byID[live]; ok {
		t.Fatal("physical member appeared as an independent logical node")
	}
	if _, err := f.p.Exec(ctx, "DELETE FROM nodes WHERE id=$1", offline); err != nil {
		t.Fatal(err)
	}
	w = f.request(f.admin, "admin/nodes", "GET", nil)
	securityStatus(t, w, 200)
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ID == parent {
			if row.Servers != 3 || string(row.Total) != "1160" {
				t.Fatalf("removing a member changed lifetime traffic: %+v", row)
			}
			return
		}
	}
	t.Fatal("logical node missing after removing its server")
}

func TestNodeServerMembershipLifecycle(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := t.Context()
	var parent, other int64
	for _, id := range []*int64{&parent, &other} {
		err := f.p.QueryRow(ctx, `INSERT INTO nodes(name,token,token_hash,tunnel_exit_enabled,
			tunnel_public_host,tunnel_listen_port,probe_interval_seconds) VALUES($1,$2,$3,true,'10.90.1.1',31234,11) RETURNING id`, Secret(), Secret(), Secret()).Scan(id)
		if err != nil {
			t.Fatal(err)
		}
		v := *id
		t.Cleanup(func() {
			_, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE parent_node_id=$1", v)
			_, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", v)
		})
	}
	path := fmt.Sprintf("admin/nodes/%d/servers", parent)
	in := map[string]any{"name": Secret(), "weight": 4}
	securityStatus(t, f.request(0, path, "POST", in), 401)
	securityStatus(t, f.request(f.user, path, "POST", in), 403)
	res := f.request(f.admin, path, "POST", in)
	securityStatus(t, res, 200)
	// Registering a server ahead of time (management API only) returns the
	// credential that machine is installed with.
	var created struct {
		ID    int64
		Token string
	}
	if err := json.Unmarshal(res.Body.Bytes(), &created); err != nil || created.ID == 0 {
		t.Fatal("missing member ID", err)
	}
	member := fmt.Sprintf("%s/%d", path, created.ID)
	var independent bool
	// Check the stored hash using the same encoder as real agent enrollment.
	var token, hash string
	if err := f.p.QueryRow(ctx, "SELECT token,token_hash FROM nodes WHERE id=$1", created.ID).Scan(&token, &hash); err != nil || !validNodeToken(token) || hash != Hash(token) || created.Token != token {
		t.Fatal("invalid independent enrollment credential")
	}
	if err := f.p.QueryRow(ctx, `SELECT c.token<>p.token AND c.token_hash<>p.token_hash AND c.tunnel_listen_port=p.tunnel_listen_port AND c.probe_interval_seconds=11
		FROM nodes c JOIN nodes p ON c.parent_node_id=p.id WHERE c.id=$1 AND p.id=$2`, created.ID, parent).Scan(&independent); err != nil || !independent {
		t.Fatal("member identity or inherited policy", err)
	}
	securityStatus(t, f.request(f.admin, member+"/weight", "PUT", map[string]int{"weight": -1}), 400)
	securityStatus(t, f.request(f.admin, member+"/weight", "PUT", map[string]int{"weight": 1001}), 400)
	securityStatus(t, f.request(f.admin, member+"/weight", "PUT", map[string]int{"weight": 7}), 200)
	securityStatus(t, f.request(f.admin, member, "PUT", map[string]any{"name": in["name"], "enabled": true}), 200)
	securityStatus(t, f.request(f.admin, fmt.Sprintf("admin/nodes/%d/servers/%d/weight", other, created.ID), "PUT", map[string]int{"weight": 3}), 404)
	securityStatus(t, f.request(f.admin, path+"/strategy", "PUT", map[string]string{"strategy": "ip_hash"}), 200)
	got := f.request(f.admin, path, "GET", nil)
	securityStatus(t, got, 200)
	var list struct {
		Strategy string
		Servers  []struct {
			ID      int64
			Weight  int
			Primary bool
		}
	}
	if err := json.Unmarshal(got.Body.Bytes(), &list); err != nil || list.Strategy != "ip_hash" || len(list.Servers) != 2 || !list.Servers[0].Primary || list.Servers[1].ID != created.ID || list.Servers[1].Weight != 7 {
		t.Fatal("invalid logical node inventory", err, list)
	}
	if strings.Contains(got.Body.String(), token) {
		t.Fatal("inventory leaked enrollment credential")
	}
	// A saved terminal address no longer opens anything: terminals go
	// through the server's own Agent, which has never connected here.
	if _, err := f.p.Exec(ctx, "UPDATE nodes SET terminal_url='https://console.example.org/terminal' WHERE id=$1", created.ID); err != nil {
		t.Fatal(err)
	}
	terminal := member + "/terminal"
	securityStatus(t, f.request(0, terminal, "POST", map[string]any{}), 401)
	securityStatus(t, f.request(f.user, terminal, "POST", map[string]any{}), 403)
	securityStatus(t, f.request(f.admin, terminal, "GET", nil), 405)
	securityStatus(t, f.raw(f.admin, terminal, "POST", "{}", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer test")
	}), 403)
	offline := f.request(f.admin, terminal, "POST", map[string]any{})
	securityStatus(t, offline, 409)
	if !strings.Contains(offline.Body.String(), "离线") || strings.Contains(offline.Body.String(), "console.example.org") {
		t.Fatal("unexpected answer for a server that never connected")
	}
	securityStatus(t, f.request(f.admin, fmt.Sprintf("admin/nodes/%d/servers/%d/terminal", other, created.ID), "POST", map[string]any{}), 404)
}
