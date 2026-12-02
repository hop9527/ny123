package control

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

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
	var created struct{ ID int64 }
	if err := json.Unmarshal(res.Body.Bytes(), &created); err != nil || created.ID == 0 {
		t.Fatal("missing member ID", err)
	}
	member := fmt.Sprintf("%s/%d", path, created.ID)
	var independent bool
	// Check the stored hash using the same encoder as real agent enrollment.
	var token, hash string
	if err := f.p.QueryRow(ctx, "SELECT token,token_hash FROM nodes WHERE id=$1", created.ID).Scan(&token, &hash); err != nil || !validNodeToken(token) || hash != Hash(token) {
		t.Fatal("invalid independent enrollment credential")
	}
	if err := f.p.QueryRow(ctx, `SELECT c.token<>p.token AND c.token_hash<>p.token_hash AND c.tunnel_listen_port=p.tunnel_listen_port AND c.probe_interval_seconds=11
		FROM nodes c JOIN nodes p ON c.parent_node_id=p.id WHERE c.id=$1 AND p.id=$2`, created.ID, parent).Scan(&independent); err != nil || !independent {
		t.Fatal("member identity or inherited policy", err)
	}
	securityStatus(t, f.request(f.admin, member+"/weight", "PUT", map[string]int{"weight": 0}), 400)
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
	terminal := member + "/terminal"
	securityStatus(t, f.request(0, terminal, "GET", nil), 401)
	securityStatus(t, f.request(f.user, terminal, "GET", nil), 403)
	securityStatus(t, f.request(f.admin, terminal, "GET", nil), 404)
	const consoleURL = "https://console.example.org/terminal"
	if _, err := f.p.Exec(ctx, "UPDATE nodes SET terminal_url=$1 WHERE id=$2", consoleURL, created.ID); err != nil {
		t.Fatal(err)
	}
	securityStatus(t, f.request(f.admin, terminal, "PUT", map[string]string{"url": ""}), 405)
	securityStatus(t, f.raw(f.admin, terminal, "GET", "", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer test")
	}), 403)
	own := f.request(f.admin, terminal, "GET", nil)
	securityStatus(t, own, 200)
	if !strings.Contains(own.Body.String(), consoleURL) {
		t.Fatal("member binding not returned")
	}
	securityStatus(t, f.request(f.admin, fmt.Sprintf("admin/nodes/%d/servers/%d/terminal", other, created.ID), "GET", nil), 404)
	if _, err := f.p.Exec(ctx, "UPDATE nodes SET terminal_url='http://console.example.org' WHERE id=$1", created.ID); err != nil {
		t.Fatal(err)
	}
	securityStatus(t, f.request(f.admin, terminal, "GET", nil), 404)
}
