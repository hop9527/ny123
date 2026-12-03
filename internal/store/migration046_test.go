package store

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestProbeTotalsBackfillAndDeletion(t *testing.T) {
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
	name := fmt.Sprintf("probe_totals_%d", time.Now().UnixNano())
	exec("CREATE SCHEMA " + name)
	exec("SET LOCAL search_path TO " + name)
	exec(schema)
	for i := 2; i <= 45; i++ {
		data, err := os.ReadFile(fmt.Sprintf("migration%03d.sql", i))
		if err != nil {
			t.Fatal(err)
		}
		exec(string(data))
	}
	exec(`INSERT INTO nodes(id,name,token_hash,parent_node_id)
 VALUES(1,'owner','fixture-owner',NULL),(2,'member','fixture-member',1),
       (3,'idle','fixture-idle',NULL),(4,'unknown','fixture-unknown',NULL);
 INSERT INTO node_probe_counters(node_id,boot_id,sampled_at,received_at,counters)
 SELECT id,'boot',1,now(),'{}' FROM nodes WHERE id IN (1,2,3);
 INSERT INTO node_probe_traffic_daily(node_id,day,rx_bytes,tx_bytes)
 VALUES(1,current_date-60,100,200),(1,current_date,10,20),
       (2,current_date,9223372036854775807,9223372036854775807);`)
	exec(migration046)
	exec("DELETE FROM nodes WHERE id=2")
	var correct bool
	if err := tx.QueryRow(ctx, `SELECT
 (SELECT sum(total_bytes)=18446744073709551944 FROM node_probe_traffic_totals WHERE owner_id=1)
 AND (SELECT total_bytes=0 FROM node_probe_traffic_totals WHERE owner_id=3)
 AND NOT EXISTS (SELECT 1 FROM node_probe_traffic_totals WHERE owner_id=4)`).Scan(&correct); err != nil || !correct {
		t.Fatalf("backfill or removed server contribution incorrect: %v", err)
	}
	exec("DELETE FROM nodes WHERE id=1")
	if err := tx.QueryRow(ctx, "SELECT NOT EXISTS(SELECT 1 FROM node_probe_traffic_totals WHERE owner_id=1)").Scan(&correct); err != nil || !correct {
		t.Fatalf("deleted owner retained lifetime counters: %v", err)
	}
}
