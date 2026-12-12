package control

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/store"
)

// Exercise a whole exchange with stored counters but no outbound rule config,
// so config generation doesn't obscure the cost of accepting the report.
func BenchmarkRuleTrafficReport(b *testing.B) {
	for _, mode := range []string{"replay", "growth"} {
		b.Run(mode, func(b *testing.B) {
			const size = 1000
			ctx := b.Context()
			p := testDB(b)
			var node int64
			if err := p.QueryRow(ctx, "INSERT INTO nodes(name,token_hash) VALUES($1,$2) RETURNING id", Secret(), Secret()).Scan(&node); err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _, _ = p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", node) })
			user, _ := testUser(b, p, 1000000, size, false)
			if _, err := p.Exec(ctx, "INSERT INTO rule_usage(node_id,rule_id,user_id) SELECT $1,i,$2 FROM generate_series(1,$3::int) AS i", node, user, size); err != nil {
				b.Fatal(err)
			}
			stream := &StreamServer{Server: New(p)}
			report := &pb.AgentMessage{ProtocolVersion: pb.CurrentVersion, InstanceId: Secret()}
			for i := 1; i <= size; i++ {
				report.RuleUsage = append(report.RuleUsage, &pb.RuleUsage{RuleId: int64(i)})
			}
			if _, err := stream.exchange(ctx, p, node, report); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if mode == "growth" {
					for _, u := range report.RuleUsage {
						u.Traffic++
					}
				}
				if _, err := stream.exchange(ctx, p, node, report); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestRuleTrafficReportBatchesAndRetries(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := context.Background()
	var node, rule int64
	if err := f.p.QueryRow(ctx, "INSERT INTO nodes(name,token_hash) VALUES($1,$2) RETURNING id", Secret(), Secret()).Scan(&node); err != nil {
		t.Fatal(err)
	}
	testAuthorize(t, f.p, f.user, node)
	path := fmt.Sprintf("admin/users/%d/rules", f.user)
	securityStatus(t, f.request(f.admin, path, "POST", RuleInput{NodeID: node, Targets: []string{"127.0.0.1:80"}, Enabled: true}), 200)
	if err := f.p.QueryRow(ctx, "SELECT id FROM rules WHERE node_id=$1 AND user_id=$2", node, f.user).Scan(&rule); err != nil {
		t.Fatal(err)
	}
	stream := &StreamServer{Server: f.s}
	report := &pb.AgentMessage{ProtocolVersion: 10, InstanceId: Secret(), RuleUsage: []*pb.RuleUsage{
		{RuleId: rule, Traffic: 30}, {RuleId: rule, Traffic: 70}, {RuleId: rule, Traffic: 60},
	}}
	for range 3 {
		if _, err := stream.exchange(ctx, f.p, node, report); err != nil {
			t.Fatal(err)
		}
	}
	var count, bytes int64
	if err := f.p.QueryRow(ctx, "SELECT count(*),sum(traffic_bytes)::bigint FROM rule_traffic_minute WHERE node_id=$1 AND rule_id=$2", node, rule).Scan(&count, &bytes); err != nil || count != 1 || bytes != 70 {
		t.Fatalf("bucket after replay: %d rows, %d bytes, %v", count, bytes, err)
	}
	report.RuleUsage = []*pb.RuleUsage{{RuleId: rule, Traffic: 90}}
	// DDNS validation runs after the chart and rule counters have been written.
	report.DdnsStatus = &pb.DDNSStatus{Generation: 1, State: "invalid"}
	if _, err := stream.exchange(ctx, f.p, node, report); err == nil {
		t.Fatal("accepted invalid DDNS status")
	}
	report.DdnsStatus = nil
	var cumulative int64
	if err := f.p.QueryRow(ctx, "SELECT traffic FROM rule_usage WHERE node_id=$1 AND rule_id=$2", node, rule).Scan(&cumulative); err != nil || cumulative != 70 {
		t.Fatal("failed report advanced the rule baseline", cumulative, err)
	}
	if _, err := stream.exchange(ctx, f.p, node, report); err != nil {
		t.Fatal(err)
	}
	chartPath := fmt.Sprintf("rules/stats?rule_id=%d", rule)
	for _, request := range []struct {
		actor int64
		path  string
	}{{f.user, chartPath}, {f.admin, fmt.Sprintf("admin/users/%d/%s", f.user, chartPath)}} {
		response := f.request(request.actor, request.path, "GET", nil)
		securityStatus(t, response, 200)
		var points []struct{ Bytes int64 }
		if err := json.Unmarshal(response.Body.Bytes(), &points); err != nil {
			t.Fatal(err)
		}
		var total int64
		for _, point := range points {
			total += point.Bytes
		}
		if total != 90 {
			t.Fatalf("chart shows %d bytes, want 90", total)
		}
	}
	securityStatus(t, f.request(f.other, chartPath, "GET", nil), 404)
}

func TestRuleTrafficReportKeepsNodeAndOwner(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := t.Context()
	var nodes [2]int64
	for i := range nodes {
		if err := f.p.QueryRow(ctx, "INSERT INTO nodes(name,token_hash) VALUES($1,$2) RETURNING id", Secret(), Secret()).Scan(&nodes[i]); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, q := range []string{"DELETE FROM rule_usage WHERE node_id=ANY($1)", "DELETE FROM nodes WHERE id=ANY($1)"} {
			_, _ = f.p.Exec(context.Background(), q, nodes[:])
		}
	})
	// One rule has history on both servers, another belongs to a different
	// user, and a third has never belonged to the reporting server.
	if _, err := f.p.Exec(ctx, `INSERT INTO rule_usage(node_id,rule_id,user_id,traffic) VALUES
 ($1,1,$3,10),($1,2,$4,25),($2,1,$3,5),($2,3,$3,1)`, nodes[0], nodes[1], f.user, f.other); err != nil {
		t.Fatal(err)
	}
	stream := &StreamServer{Server: f.s}
	report := &pb.AgentMessage{ProtocolVersion: pb.CurrentVersion, InstanceId: Secret(), RuleUsage: []*pb.RuleUsage{
		{RuleId: 1, Traffic: 30}, {RuleId: 2, Traffic: 40}, {RuleId: 3, Traffic: 900}, {RuleId: 1, Traffic: -1},
	}}
	if _, err := stream.exchange(ctx, f.p, nodes[0], report); err == nil {
		t.Fatal("negative counter hidden by a larger duplicate")
	}
	report.RuleUsage[3].Traffic = 20
	if _, err := stream.exchange(ctx, f.p, nodes[0], report); err != nil {
		t.Fatal(err)
	}
	var count, first, second, otherNode int64
	if err := f.p.QueryRow(ctx, `SELECT count(*),
 sum(traffic_bytes) FILTER (WHERE node_id=$1 AND rule_id=1 AND user_id=$3),
 sum(traffic_bytes) FILTER (WHERE node_id=$1 AND rule_id=2 AND user_id=$4),
 (SELECT sum(traffic) FROM rule_usage WHERE node_id=$2)
 FROM rule_traffic_minute WHERE node_id IN ($1,$2)`, nodes[0], nodes[1], f.user, f.other).Scan(&count, &first, &second, &otherNode); err != nil {
		t.Fatal(err)
	}
	if count != 2 || first != 20 || second != 15 || otherNode != 6 {
		t.Fatalf("wrong deltas or scope: rows=%d first=%d second=%d other node=%d", count, first, second, otherNode)
	}
}

func TestRuleTrafficUpgradeAndDiskReclamation(t *testing.T) {
	root := testDB(t)
	ctx := context.Background()
	name := fmt.Sprintf("rule_traffic_test_%d", time.Now().UnixNano())
	schema := pgx.Identifier{name}.Sanitize()
	if _, err := root.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = root.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE") })
	config := root.Config()
	config.ConnConfig.RuntimeParams["search_path"] = name
	p, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	exec := func(sql string) {
		t.Helper()
		if _, err := p.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	// Build the actual pre-upgrade schema, independently of the current release.
	for version := 1; version <= 41; version++ {
		name := fmt.Sprintf("migration%03d.sql", version)
		if version == 1 {
			name = "schema.sql"
		}
		sql, e := os.ReadFile(filepath.Join("..", "store", name))
		if e != nil {
			t.Fatal(e)
		}
		exec(string(sql))
	}
	exec(`CREATE TABLE usage_events(id bigserial PRIMARY KEY,node_id bigint NOT NULL,user_id bigint NOT NULL,traffic_bytes bigint NOT NULL,created_at timestamptz NOT NULL DEFAULT now());
 INSERT INTO usage_events(node_id,user_id,traffic_bytes) VALUES(1,1,50);
 INSERT INTO rule_events(node_id,rule_id,user_id,traffic_bytes,created_at) VALUES(1,1,1,40,now()-interval '1 hour');
 INSERT INTO rule_events(node_id,rule_id,user_id,traffic_bytes,created_at)
 SELECT 1,1,1,1,now()-interval '2 days' FROM generate_series(1,20000);`)
	for range 2 {
		if err = store.Migrate(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO rule_traffic_minute(bucket_at,node_id,rule_id,user_id,traffic_bytes) VALUES
 (date_trunc('minute',now(),'UTC'),1,1,1,60), (date_trunc('minute',now(),'UTC'),1,2,1,61);
 INSERT INTO rule_traffic_minute(bucket_at,node_id,rule_id,user_id,traffic_bytes)
 SELECT date_trunc('minute',now()-interval '3 days','UTC'),1,i,1,99 FROM generate_series(1,10001) AS i;`)
	chart := func(want int64) {
		t.Helper()
		var got int64
		if err := p.QueryRow(ctx, `SELECT sum(traffic_bytes)::bigint FROM rule_traffic_chart WHERE observed_at>now()-interval '24 hours' AND rule_id=1`).Scan(&got); err != nil || got != want {
			t.Fatalf("chart totals %d, want %d: %v", got, want, err)
		}
	}
	chart(100)
	var legacyOID uint32
	var legacyBytes int64
	var usageDropped bool
	if err := p.QueryRow(ctx, "SELECT 'rule_events_legacy'::regclass::oid,pg_total_relation_size('rule_events_legacy'),to_regclass('usage_events') IS NULL").Scan(&legacyOID, &legacyBytes, &usageDropped); err != nil || legacyBytes == 0 || !usageDropped {
		t.Fatal("upgrade did not leave only the legacy rule history", legacyBytes, usageDropped, err)
	}
	s := New(p)
	if retired, err := s.retireLegacyRuleTraffic(ctx); err != nil || retired {
		t.Fatal("legacy rule history retired early", retired, err)
	}
	for _, want := range []int64{ruleTrafficPruneLimit, 1, 0} {
		if deleted, err := s.pruneRuleTraffic(ctx); err != nil || deleted != want {
			t.Fatalf("prune removed %d, want %d: %v", deleted, want, err)
		}
	}
	chart(100)
	exec(`UPDATE rule_traffic_retirement SET drop_after=now()-interval '1 second';
 UPDATE rule_events_legacy SET created_at=now()-interval '2 days' WHERE traffic_bytes=40;`)
	lock, err := p.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback(ctx)
	if _, err = lock.Exec(ctx, "LOCK TABLE rule_events_legacy IN ACCESS SHARE MODE"); err != nil {
		t.Fatal(err)
	}
	if retired, err := s.retireLegacyRuleTraffic(ctx); err == nil || retired {
		t.Fatal("retired legacy table while a reader held a lock", retired, err)
	}
	if err = lock.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	chart(60)
	if retired, err := s.retireLegacyRuleTraffic(ctx); err != nil || !retired {
		t.Fatal("legacy retirement did not retry", retired, err)
	}
	if retired, err := s.retireLegacyRuleTraffic(ctx); err != nil || retired {
		t.Fatal("legacy retirement did not remain complete", retired, err)
	}
	if err = store.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	var diskReclaimed bool
	if err := p.QueryRow(ctx, "SELECT pg_total_relation_size($1::oid) IS NULL AND to_regclass('usage_events') IS NULL", legacyOID).Scan(&diskReclaimed); err != nil || !diskReclaimed {
		t.Fatal("legacy tables still occupy space after retirement or repeated migration", err)
	}
	chart(60)
}
