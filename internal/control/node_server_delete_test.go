package control

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

func TestNodeServerWeightsAndDeletion(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := t.Context()
	var all []int64
	insert := func(parent int64, exit, enabled bool, seen string) int64 {
		t.Helper()
		var id int64
		err := f.p.QueryRow(ctx, `INSERT INTO nodes(name,token_hash,parent_node_id,ingress_enabled,tunnel_exit_enabled,enabled,
			tunnel_public_host,tunnel_listen_port,protocol_version,last_seen)
			VALUES($1,$2,NULLIF($3,0),NOT $4,$4,$5,'127.0.0.'||(SELECT count(*)+1 FROM nodes WHERE COALESCE(parent_node_id,id)=NULLIF($3,0)),16220,$6,now()-$7::interval) RETURNING id`,
			Secret(), Secret(), parent, exit, enabled, pb.CurrentVersion, seen).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, id)
		return id
	}
	entry, exit := insert(0, false, true, "0s"), insert(0, true, true, "0s")
	online := insert(exit, true, true, "0s")
	stale := insert(exit, true, true, "2 minutes")
	disabled := insert(exit, true, false, "0s")
	testAuthorize(t, f.p, f.user, entry)
	testAuthorize(t, f.p, f.user, exit)
	t.Cleanup(func() {
		ctx := context.Background()
		for _, table := range []string{"grants", "rule_usage", "deleted_node_grants", "deleted_node_rule_usage"} {
			f.p.Exec(ctx, "DELETE FROM "+table+" WHERE node_id=ANY($1)", all)
		}
		f.p.Exec(ctx, "DELETE FROM rules WHERE node_id=$1", entry)
		f.p.Exec(ctx, "DELETE FROM deleted_nodes WHERE id=ANY($1)", all)
		f.p.Exec(ctx, "DELETE FROM nodes WHERE parent_node_id=ANY($1)", []int64{entry, exit})
		f.p.Exec(ctx, "DELETE FROM nodes WHERE id=ANY($1)", []int64{entry, exit})
	})
	if _, err := f.p.Exec(ctx, "INSERT INTO node_tunnel_links(ingress_node_id,egress_node_id,token) VALUES($1,$2,$3)", entry, exit, Secret()); err != nil {
		t.Fatal(err)
	}
	securityStatus(t, f.request(f.user, "rules", "POST", RuleInput{NodeID: entry, EgressNodeID: exit, Targets: []string{"127.0.0.1:1777"}, Enabled: true}), 200)
	var rule int64
	if err := f.p.QueryRow(ctx, "SELECT id FROM rules WHERE node_id=$1", entry).Scan(&rule); err != nil {
		t.Fatal(err)
	}
	routes := func() []int64 {
		t.Helper()
		var servers []int64
		if err := f.p.QueryRow(ctx, "SELECT COALESCE(array_agg(server_id ORDER BY server_id),'{}') FROM rule_server_routes WHERE rule_id=$1", rule).Scan(&servers); err != nil {
			t.Fatal(err)
		}
		return servers
	}
	wantRoutes := func(want ...int64) {
		t.Helper()
		if got := routes(); !slices.Equal(got, want) {
			t.Fatalf("forwarding servers %v, want %v", got, want)
		}
	}
	wantRoutes(exit, online, stale)
	weight := func(server int64, body any) *httptest.ResponseRecorder {
		return f.request(f.admin, fmt.Sprintf("admin/nodes/%d/servers/%d/weight", exit, server), "PUT", body)
	}
	for _, bad := range []any{map[string]int{"weight": -1}, map[string]int{"weight": 1001}, map[string]any{}} {
		securityStatus(t, weight(online, bad), 400)
	}
	// Weight 0 keeps a server connected but out of forwarding.
	securityStatus(t, weight(online, map[string]int{"weight": 0}), 200)
	wantRoutes(exit, stale)
	securityStatus(t, weight(stale, map[string]int{"weight": 0}), 200)
	wantRoutes(exit)
	refused := weight(exit, map[string]int{"weight": 0})
	securityStatus(t, refused, 409)
	if !strings.Contains(refused.Body.String(), "权重大于 0") {
		t.Fatalf("missing explanation: %s", refused.Body.String())
	}
	wantRoutes(exit)
	securityStatus(t, weight(online, map[string]int{"weight": 5}), 200)
	securityStatus(t, weight(exit, map[string]int{"weight": 0}), 200)
	wantRoutes(online)
	peers := (&StreamServer{Server: f.s}).exchangeForTest(t, entry).Rules[0].EgressPeers
	if len(peers) != 1 || peers[0].NodeId != online || peers[0].Weight != 5 {
		t.Fatalf("ingress was sent %v", peers)
	}
	// Disabling the last server that forwards is refused as well.
	var onlineName string
	if err := f.p.QueryRow(ctx, "SELECT name FROM nodes WHERE id=$1", online).Scan(&onlineName); err != nil {
		t.Fatal(err)
	}
	member := fmt.Sprintf("admin/nodes/%d/servers/%d", exit, online)
	securityStatus(t, f.request(f.admin, member, "PUT", map[string]any{"name": onlineName, "enabled": false}), 409)
	securityStatus(t, f.request(f.admin, member, "PUT", map[string]any{"name": onlineName, "enabled": true, "weight": 0}), 409)
	securityStatus(t, f.request(f.admin, member, "PUT", map[string]any{"name": onlineName, "enabled": true, "weight": 9}), 200)
	wantRoutes(online)

	inventory := f.request(f.admin, fmt.Sprintf("admin/nodes/%d/servers", exit), "GET", nil)
	securityStatus(t, inventory, 200)
	var list struct {
		Servers []map[string]any `json:"servers"`
	}
	if err := json.Unmarshal(inventory.Body.Bytes(), &list); err != nil || len(list.Servers) != 4 {
		t.Fatal("inventory", err, inventory.Body.String())
	}
	removable := map[int64]bool{}
	for _, server := range list.Servers {
		for _, field := range []string{"hostname", "agent_version", "protocol_version", "reported_ipv4", "last_seen", "terminal_supported", "removable", "weight"} {
			if _, ok := server[field]; !ok {
				t.Fatalf("server lacks %s: %v", field, server)
			}
		}
		removable[int64(server["id"].(float64))] = server["removable"].(bool)
	}
	if !maps.Equal(removable, map[int64]bool{exit: false, online: false, stale: true, disabled: true}) {
		t.Fatalf("removable servers %v", removable)
	}

	remove := func(node, server int64) *httptest.ResponseRecorder {
		return f.request(f.admin, fmt.Sprintf("admin/nodes/%d/servers/%d", node, server), "DELETE", map[string]any{})
	}
	securityStatus(t, f.request(f.user, fmt.Sprintf("admin/nodes/%d/servers/%d", exit, disabled), "DELETE", map[string]any{}), 403)
	securityStatus(t, remove(exit, exit), 409)
	securityStatus(t, remove(exit, online), 409)
	securityStatus(t, remove(entry, disabled), 404)
	securityStatus(t, remove(online, disabled), 409)
	// A disabled server goes with its ledger archived, as for a deleted node.
	if _, err := f.p.Exec(ctx, "INSERT INTO grants(node_id,user_id,quota_epoch,issued,spent,traffic) SELECT $1,id,quota_epoch,100,40,40 FROM users WHERE id=$2", disabled, f.user); err != nil {
		t.Fatal(err)
	}
	if _, err := f.p.Exec(ctx, "INSERT INTO rule_usage(node_id,rule_id,user_id,traffic) VALUES($1,$2,$3,77)", disabled, rule, f.user); err != nil {
		t.Fatal(err)
	}
	securityStatus(t, remove(exit, disabled), 200)
	var rows, archivedGrants, archivedUsage, deleted int
	if err := f.p.QueryRow(ctx, `SELECT (SELECT count(*) FROM nodes WHERE id=$1)+(SELECT count(*) FROM grants WHERE node_id=$1)+(SELECT count(*) FROM rule_usage WHERE node_id=$1),
		(SELECT count(*) FROM deleted_node_grants WHERE node_id=$1 AND spent=40),(SELECT count(*) FROM deleted_node_rule_usage WHERE node_id=$1 AND traffic=77),
		(SELECT count(*) FROM deleted_nodes WHERE id=$1)`, disabled).Scan(&rows, &archivedGrants, &archivedUsage, &deleted); err != nil {
		t.Fatal(err)
	}
	if rows != 0 || archivedGrants != 1 || archivedUsage != 1 || deleted != 1 {
		t.Fatalf("server deletion left %d rows, archived %d grants %d counters %d nodes", rows, archivedGrants, archivedUsage, deleted)
	}
	securityStatus(t, remove(exit, disabled), 404)
	// An enabled server is deleted once it has been offline for a minute,
	// unless it is the last one that forwards.
	if _, err := f.p.Exec(ctx, "UPDATE nodes SET last_seen=now()-interval '2 minutes' WHERE id=$1", online); err != nil {
		t.Fatal(err)
	}
	refused = remove(exit, online)
	securityStatus(t, refused, 409)
	if !strings.Contains(refused.Body.String(), "权重大于 0") {
		t.Fatalf("missing explanation: %s", refused.Body.String())
	}
	securityStatus(t, remove(exit, stale), 200)
	wantRoutes(online)
}

// appliedEverything is an applied revision above any configuration revision:
// the shared test database's revision counter keeps growing across runs.
const appliedEverything = 1 << 40

// exchangeForTest runs one report of node through the exchange.
func (s *StreamServer) exchangeForTest(t *testing.T, node int64) *pb.ControlMessage {
	t.Helper()
	out, err := s.exchange(t.Context(), s.Server.Pool, node, &pb.AgentMessage{ProtocolVersion: pb.CurrentVersion, InstanceId: Hash(fmt.Sprint(node)), AppliedRevision: appliedEverything})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Weights are free on a node that is not an exit, but it cannot become one
// while none of its servers forwards: ingress nodes would tunnel to a server
// with no route for the rule.
func TestEnablingExitNeedsAForwardingServer(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := t.Context()
	var node int64
	if err := f.p.QueryRow(ctx, `INSERT INTO nodes(name,token,token_hash,ingress_enabled,tunnel_exit_enabled,tunnel_listen_port)
		VALUES($1,$2,$3,true,false,16221) RETURNING id`, Secret(), Secret(), Secret()).Scan(&node); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", node) })
	weight := fmt.Sprintf("admin/nodes/%d/servers/%d/weight", node, node)
	securityStatus(t, f.request(f.admin, weight, "PUT", map[string]int{"weight": 0}), 200)
	v, _, err := loadNodeInput(ctx, f.p, node)
	if err != nil {
		t.Fatal(err)
	}
	v.TunnelExitEnabled = true
	path := fmt.Sprintf("admin/nodes/%d", node)
	refused := f.request(f.admin, path, "PUT", v)
	securityStatus(t, refused, 409)
	if !strings.Contains(refused.Body.String(), "权重大于 0") {
		t.Fatalf("missing explanation: %s", refused.Body.String())
	}
	var exit bool
	if err = f.p.QueryRow(ctx, "SELECT tunnel_exit_enabled FROM nodes WHERE id=$1", node).Scan(&exit); err != nil || exit {
		t.Fatal("refused change was saved", err)
	}
	securityStatus(t, f.request(f.admin, weight, "PUT", map[string]int{"weight": 1}), 200)
	securityStatus(t, f.request(f.admin, path, "PUT", v), 200)
	// Saving the exit again is not refused for its weights.
	securityStatus(t, f.request(f.admin, path, "PUT", v), 200)
}
