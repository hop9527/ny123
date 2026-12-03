package store

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Migration 049 splits interface sampling into a download and an upload list,
// starting every node from the list it sampled before.
func TestDirectionalProbeInterfacesMigration(t *testing.T) {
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
	name := fmt.Sprintf("directional_interfaces_%d", time.Now().UnixNano())
	exec("CREATE SCHEMA " + name)
	exec("SET LOCAL search_path TO " + name)
	exec(schema)
	for i := 2; i <= 48; i++ {
		data, err := os.ReadFile(fmt.Sprintf("migration%03d.sql", i))
		if err != nil {
			t.Fatal(err)
		}
		exec(string(data))
	}
	exec(`INSERT INTO nodes(id,name,token_hash,network_interfaces) VALUES(1,'owner','fixture-owner','["eth0","eth1"]');
 INSERT INTO nodes(id,name,token_hash) VALUES(2,'plain','fixture-plain');`)
	exec(migration049)
	check("previous interface list used for both directions", `SELECT probe_rx_interfaces='["eth0","eth1"]'::jsonb
 AND probe_tx_interfaces='["eth0","eth1"]'::jsonb FROM nodes WHERE id=1`)
	check("nodes without interfaces start empty", `SELECT probe_rx_interfaces='[]'::jsonb AND probe_tx_interfaces='[]'::jsonb FROM nodes WHERE id=2`)
	check("schema version advanced", "SELECT max(version)=49 FROM schema_version")
}
