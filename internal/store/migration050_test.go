package store

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Migration 050 lets a node sample every second: the default drops to 1, the
// constraint accepts it, and nodes that kept the old default follow it.
func TestSecondProbeIntervalMigration(t *testing.T) {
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
	name := fmt.Sprintf("second_probe_interval_%d", time.Now().UnixNano())
	exec("CREATE SCHEMA " + name)
	exec("SET LOCAL search_path TO " + name)
	exec(schema)
	for i := 2; i <= 49; i++ {
		data, err := os.ReadFile(fmt.Sprintf("migration%03d.sql", i))
		if err != nil {
			t.Fatal(err)
		}
		exec(string(data))
	}
	exec(`INSERT INTO nodes(id,name,token_hash,probe_interval_seconds) VALUES(1,'old','fixture-old',5);
 INSERT INTO nodes(id,name,token_hash,probe_interval_seconds) VALUES(2,'custom','fixture-custom',10);`)
	// The bound may carry any name a previous deployment gave it: the
	// migration must drop it by definition, not by name.
	exec("ALTER TABLE nodes RENAME CONSTRAINT nodes_probe_interval_seconds_check TO nodes_probe_interval_bound")
	exec(migration050)
	check("exactly one bound on the column", `SELECT count(*)=1 FROM pg_constraint
 WHERE conrelid='nodes'::regclass AND contype='c' AND pg_get_constraintdef(oid) ILIKE '%probe_interval_seconds%'`)
	check("the renamed bound is gone", `SELECT NOT EXISTS(SELECT 1 FROM pg_constraint
 WHERE conrelid='nodes'::regclass AND conname='nodes_probe_interval_bound')`)
	check("the previous default now samples every second", "SELECT probe_interval_seconds=1 FROM nodes WHERE id=1")
	check("an explicit interval is kept", "SELECT probe_interval_seconds=10 FROM nodes WHERE id=2")
	check("schema version advanced", "SELECT max(version)=50 FROM schema_version")
	if _, err := tx.Exec(ctx, "UPDATE nodes SET probe_interval_seconds=1 WHERE id=2"); err != nil {
		t.Fatalf("one-second sampling rejected: %v", err)
	}
	// A failed check aborts the transaction, so this stays last.
	if _, err := tx.Exec(ctx, "UPDATE nodes SET probe_interval_seconds=0 WHERE id=2"); err == nil {
		t.Fatal("zero-second sampling accepted")
	}
}
