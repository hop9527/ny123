package control

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

func TestRuleSelectedNodeDistributesAcrossItsServers(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := t.Context()
	insert := func(parent int64, exit bool, weight int) int64 {
		t.Helper()
		var id int64
		err := f.p.QueryRow(ctx, `INSERT INTO nodes(name,token_hash,parent_node_id,ingress_enabled,tunnel_exit_enabled,
			tunnel_public_host,tunnel_listen_port,server_weight,protocol_version)
			VALUES($1,$2,NULLIF($3,0),NOT $4,$4,'127.0.0.1',16220,$5,$6) RETURNING id`, Secret(), Secret(), parent, exit, weight, pb.CurrentVersion).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	entry, exit := insert(0, false, 1), insert(0, true, 2)
	entryMember, exitMember := insert(entry, false, 1), insert(exit, true, 7)
	testAuthorize(t, f.p, f.user, entry)
	testAuthorize(t, f.p, f.user, exit)
	physical := []int64{entry, exit, entryMember, exitMember}
	t.Cleanup(func() {
		ctx := context.Background()
		f.p.Exec(ctx, "DELETE FROM rules WHERE node_id=$1", entry)
		f.p.Exec(ctx, "DELETE FROM rule_usage WHERE node_id=ANY($1)", physical)
		f.p.Exec(ctx, "DELETE FROM grants WHERE node_id=ANY($1)", physical)
		f.p.Exec(ctx, "DELETE FROM nodes WHERE parent_node_id=ANY($1)", []int64{entry, exit})
		f.p.Exec(ctx, "DELETE FROM nodes WHERE id=ANY($1)", []int64{entry, exit})
	})
	rootToken := Secret()
	if _, err := f.p.Exec(ctx, "INSERT INTO node_tunnel_links(ingress_node_id,egress_node_id,token) VALUES($1,$2,$3)", entry, exit, rootToken); err != nil {
		t.Fatal(err)
	}
	input := RuleInput{NodeID: entry, EgressNodeID: exit, Targets: []string{"127.0.0.1:1777"}, Enabled: true}
	securityStatus(t, f.request(f.user, "rules", "POST", input), 200)
	var ruleID int64
	if err := f.p.QueryRow(ctx, "SELECT id FROM rules WHERE node_id=$1", entry).Scan(&ruleID); err != nil {
		t.Fatal(err)
	}
	stream := &StreamServer{Server: f.s}
	exchange := func(id int64, version int32, bytes int64) *pb.ControlMessage {
		t.Helper()
		report := &pb.AgentMessage{ProtocolVersion: version, InstanceId: Hash(fmt.Sprint(id)), AppliedRevision: appliedEverything}
		if bytes > 0 {
			report.RuleUsage = []*pb.RuleUsage{{RuleId: ruleID, Traffic: bytes}}
		}
		out, err := stream.exchange(ctx, f.p, id, report)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	keys := map[[2]int64]string{}
	for _, source := range []int64{entry, entryMember} {
		c := exchange(source, pb.CurrentVersion, 100)
		if len(c.Rules) != 1 || !c.Rules[0].Enabled || c.Rules[0].IngressNodeId != source || len(c.Rules[0].EgressPeers) != 2 {
			t.Fatal("missing physical candidates", c.Rules)
		}
		rule := c.Rules[0]
		if rule.Id != ruleID || rule.EgressGroupId != -exit || rule.EgressStrategy != "round_robin" || rule.EgressPeers[0].Weight != 2 || rule.EgressPeers[1].Weight != 7 {
			t.Fatal("invalid node pool policy", rule)
		}
		for _, p := range rule.EgressPeers {
			keys[[2]int64{source, p.NodeId}] = p.Token
		}
	}
	distinct := map[string]bool{}
	for _, v := range keys {
		distinct[v] = true
	}
	if len(distinct) != 4 || keys[[2]int64{entry, exit}] != rootToken {
		t.Fatal("physical link credentials are not independent or legacy link changed")
	}
	for _, server := range []int64{exit, exitMember} {
		c := exchange(server, pb.CurrentVersion, 0)
		if len(c.EgressRules) != 2 || len(c.TunnelLinks) != 2 {
			t.Fatal("exit missing per-server grants", c.EgressRules)
		}
		for i, l := range c.TunnelLinks {
			if keys[[2]int64{l.IngressNodeId, server}] != l.Token || c.EgressRules[i].RuleId != ruleID || c.EgressRules[i].IngressNodeId != l.IngressNodeId {
				t.Fatal("physical tunnel credential mismatch")
			}
		}
	}
	var total int64
	if err := f.p.QueryRow(ctx, "SELECT sum(traffic)::bigint FROM rule_usage WHERE rule_id=$1", ruleID).Scan(&total); err != nil || total != 200 {
		t.Fatal("usage did not aggregate independent ingress counters", total, err)
	}
	var choices []struct {
		ID    int64
		Count int `json:"server_count"`
	}
	if err := json.Unmarshal(f.request(f.user, "rule-nodes", "GET", nil).Body.Bytes(), &choices); err != nil {
		t.Fatal(err)
	}
	if len(choices) != 2 || choices[0].Count != 2 || choices[1].Count != 2 {
		t.Fatal("rule choices did not resolve logical nodes", choices)
	}
	// A newly enrolled server without a configured address joins the pool
	// on its first public IP sample, even at the same configuration revision.
	if _, err := f.p.Exec(ctx, "UPDATE nodes SET tunnel_public_host='' WHERE id=$1", exitMember); err != nil {
		t.Fatal(err)
	}
	before := exchange(entry, pb.CurrentVersion, 0)
	if len(before.Rules[0].EgressPeers) != 1 {
		t.Fatal("unaddressed server published as an exit")
	}
	if _, err := stream.exchange(ctx, f.p, exitMember, &pb.AgentMessage{ProtocolVersion: pb.CurrentVersion,
		InstanceId: Hash(fmt.Sprint(exitMember)), AppliedRevision: appliedEverything,
		PublicIp: &pb.PublicIPStatus{Ipv6: "2001:db8::7", CheckedUnix: time.Now().Unix()}}); err != nil {
		t.Fatal(err)
	}
	after := exchange(entry, pb.CurrentVersion, 0)
	if before.Revision != after.Revision || len(after.Rules[0].EgressPeers) != 2 || after.Rules[0].EgressPeers[1].Host != "2001:db8::7" {
		t.Fatal("discovered server address missing from unchanged revision")
	}
	tlsConfig := DefaultTunnelTLS()
	tlsConfig.ServerName = "node.example.test"
	encoded, err := json.Marshal(tlsConfig)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.p.Exec(ctx, "UPDATE nodes SET tunnel_protocol='tls_h2',tls_config=$2,tls_ca='fixture-public-ca' WHERE id=ANY($1)", []int64{exit, exitMember}, encoded); err != nil {
		t.Fatal(err)
	}
	if _, err = f.p.Exec(ctx, "INSERT INTO node_acme_challenges(node_id,domain,token,key_authorization,revision,expires_at) VALUES($1,$2,'challenge','proof',1,now()+interval '1 hour')", exit, tlsConfig.ServerName); err != nil {
		t.Fatal(err)
	}
	peer := exchange(entryMember, pb.CurrentVersion, 0).Rules[0].EgressPeers[1]
	if peer.Host != "2001:db8::7" || peer.Tls.GetServerName() != tlsConfig.ServerName || peer.Tls.GetRootCa() != "fixture-public-ca" {
		t.Fatal("IP discovery replaced the configured TLS identity")
	}
	if challenge := exchange(exitMember, pb.CurrentVersion, 0).Node.Tls.GetChallenges(); len(challenge) != 1 || challenge[0].Token != "challenge" {
		t.Fatal("server did not receive the shared node certificate challenge")
	}
	if _, err := f.p.Exec(ctx, "UPDATE nodes SET tunnel_public_host='10.42.0.7' WHERE id=$1", exitMember); err != nil {
		t.Fatal(err)
	}
	if got := exchange(entry, pb.CurrentVersion, 0).Rules[0].EgressPeers[1].Host; got != "10.42.0.7" {
		t.Fatalf("explicit private route lost to discovered IP: %q", got)
	}
	exchange(exit, pb.NodeServersVersion-1, 0)
	c := exchange(entryMember, pb.CurrentVersion, 0)
	if len(c.Rules[0].EgressPeers) != 1 || c.Rules[0].EgressPeers[0].NodeId != exitMember {
		t.Fatal("member ingress sent to an exit unable to distinguish its grant")
	}
	if _, err := f.p.Exec(ctx, "UPDATE nodes SET last_seen=now()-interval '1 day' WHERE id=ANY($1)", []int64{entry, exit}); err != nil {
		t.Fatal(err)
	}
	var statuses []struct{ Status string }
	if err := json.Unmarshal(f.request(f.user, "rules", "GET", nil).Body.Bytes(), &statuses); err != nil || len(statuses) != 1 || statuses[0].Status != "active" {
		t.Fatal("healthy server members failed rule status", statuses, err)
	}
	if _, err := f.p.Exec(ctx, "DELETE FROM node_tunnel_links WHERE ingress_node_id=$1 AND egress_node_id=$2", entry, exit); err != nil {
		t.Fatal(err)
	}
	c = exchange(entryMember, pb.CurrentVersion, 0)
	if c.Rules[0].Enabled || len(c.Rules[0].EgressPeers) > 0 || len(exchange(exitMember, pb.CurrentVersion, 0).EgressRules) > 0 {
		t.Fatal("revoked node pair continued authorizing physical tunnels")
	}
}
