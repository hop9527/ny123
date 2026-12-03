package store

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Migration 047 drops the interface-counter history so traffic statistics
// start again from the traffic Agents forward.
func TestForwardedTrafficReplacesInterfaceCounters(t *testing.T) {
	dsn := os.Getenv("NEKOPASS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires a dedicated PostgreSQL test database")
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil || !strings.HasSuffix(config.Database, "_test") {
		t.Fatal("refusing migration test outside a dedicated test database")
	}
	ctx := t.Context()
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	exec := func(sql string) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	check := func(what, sql string) {
		t.Helper()
		var correct bool
		if err := tx.QueryRow(ctx, sql).Scan(&correct); err != nil || !correct {
			t.Fatalf("%s: %v", what, err)
		}
	}
	name := fmt.Sprintf("forwarded_traffic_%d", time.Now().UnixNano())
	exec("CREATE SCHEMA " + name)
	exec("SET LOCAL search_path TO " + name)
	exec(schema)
	for i := 2; i <= 46; i++ {
		data, err := os.ReadFile(fmt.Sprintf("migration%03d.sql", i))
		if err != nil {
			t.Fatal(err)
		}
		exec(string(data))
	}
	exec(`INSERT INTO nodes(id,name,token_hash) VALUES(1,'owner','fixture-owner');
 INSERT INTO node_probe_counters(node_id,boot_id,sampled_at,received_at,counters) VALUES(1,'boot',1,now(),'{}');
 INSERT INTO node_probe_traffic_daily(node_id,day,rx_bytes,tx_bytes) VALUES(1,current_date,10,20);
 INSERT INTO node_probe_traffic_hourly(node_id,bucket_at,rx_bytes,tx_bytes,observed_ns) VALUES(1,date_trunc('hour',now()),10,20,1000);
 INSERT INTO node_probe_traffic_totals(owner_id,server_id,total_bytes) VALUES(1,1,30);`)
	exec(migration047)
	check("interface history discarded", `SELECT to_regclass('node_probe_counters') IS NULL
 AND NOT EXISTS(SELECT 1 FROM node_probe_traffic_daily) AND NOT EXISTS(SELECT 1 FROM node_probe_traffic_hourly)
 AND NOT EXISTS(SELECT 1 FROM node_probe_traffic_totals) AND (SELECT max(version) FROM schema_version)=47`)
	exec("INSERT INTO node_traffic_counters(node_id,epoch,upload_bytes,download_bytes,received_at) VALUES(1,5,1,2,now())")
	exec("SAVEPOINT negative")
	if _, err := tx.Exec(ctx, "INSERT INTO node_traffic_counters(node_id,epoch,upload_bytes,download_bytes,received_at) VALUES(1,6,-1,0,now())"); err == nil {
		t.Fatal("negative counters accepted")
	}
	exec("ROLLBACK TO SAVEPOINT negative")
	exec("DELETE FROM nodes WHERE id=1")
	check("counters removed with their server", "SELECT NOT EXISTS(SELECT 1 FROM node_traffic_counters)")
}
