package control

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// pgTestSchema installs the panel schema and every migration in a schema of
// its own, so the test runs beside a real database.
func pgTestSchema(t *testing.T, ctx context.Context, conn *pgx.Conn) string {
	t.Helper()
	name := fmt.Sprintf("first_server_%d", time.Now().UnixNano())
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+name); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, "SET search_path TO "+name); err != nil {
		t.Fatal(err)
	}
	base, err := os.ReadFile(filepath.Join("..", "store", "schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = conn.Exec(ctx, string(base)); err != nil {
		t.Fatalf("schema: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join("..", "store"))
	if err != nil {
		t.Fatal(err)
	}
	var migrations []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, "migration") && strings.HasSuffix(name, ".sql") {
			migrations = append(migrations, name)
		}
	}
	sort.Strings(migrations)
	for _, name := range migrations {
		data, err := os.ReadFile(filepath.Join("..", "store", name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = conn.Exec(ctx, string(data)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	return name
}

// pgTestConn opens the database named by NEKOPASS_TEST_DATABASE_URL, which must
// be a dedicated *_test database.
func pgTestConn(t *testing.T) (*pgx.Conn, context.Context) {
	t.Helper()
	dsn := os.Getenv("NEKOPASS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires a dedicated PostgreSQL test database")
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil || !strings.HasSuffix(config.Database, "_test") {
		t.Fatal("refusing to run outside a dedicated test database")
	}
	ctx := t.Context()
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn, ctx
}

// The first server is the node itself, so deleting it hands the node's
// identity to another machine: the node keeps its id, name, rules and policy,
// while the machine that stopped reporting is gone.
func TestReplaceFirstServerMovesMachine(t *testing.T) {
	conn, ctx := pgTestConn(t)
	pgTestSchema(t, ctx, conn)
	exec := func(sql string) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users(id,username,password_hash,is_admin) VALUES(1,'admin','x',true)`)
	// Node 1 is the node identity and its first machine is gone; servers 2 and
	// 3 are extra machines, 2 still reporting and 3 offline.
	exec(`INSERT INTO nodes(id,parent_node_id,name,token_hash,enabled,last_seen,probe,public_address,port_min,port_max)
	 VALUES(1,NULL,'普通出口','hash-first',true,NULL,'{"platform":"old"}','10.0.0.1',20000,30000);
	 INSERT INTO nodes(id,parent_node_id,name,token_hash,enabled,last_seen,probe,public_address)
	 VALUES(2,1,'srv-online','hash-second',true,now(),'{"platform":"new"}','10.0.0.2');
	 INSERT INTO nodes(id,parent_node_id,name,token_hash,enabled,last_seen)
	 VALUES(3,1,'srv-idle','hash-third',true,now()-interval '5 minutes');
	 INSERT INTO rules(user_id,node_id,listen_port,target_host,target_port) VALUES(1,1,20443,'example.com',443);
	 INSERT INTO grants(node_id,user_id,issued,spent) VALUES(2,1,100,10);`)
	if _, err := conn.Exec(ctx, `SELECT setval(pg_get_serial_sequence('nodes','id'), 10)`); err != nil {
		t.Fatal(err)
	}

	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	srv := &Server{}
	if !srv.replaceFirstServer(ctx, tx, 1, 1, recorder) {
		t.Fatalf("replaceFirstServer refused: %s", recorder.Body.String())
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	var name, tokenHash, platform, address string
	var lastSeen time.Time
	if err = conn.QueryRow(ctx, `SELECT name,token_hash,COALESCE(probe->>'platform',''),public_address,last_seen
		FROM nodes WHERE id=1`).Scan(&name, &tokenHash, &platform, &address, &lastSeen); err != nil {
		t.Fatal(err)
	}
	if name != "普通出口" {
		t.Fatalf("node renamed to %q: the node keeps its own name", name)
	}
	if tokenHash != "hash-second" || platform != "new" || address != "10.0.0.2" {
		t.Fatalf("machine not moved: %q %q %q", tokenHash, platform, address)
	}
	if time.Since(lastSeen) > time.Minute {
		t.Fatalf("last_seen not taken from the successor: %v", lastSeen)
	}
	var kept int
	if err = conn.QueryRow(ctx, `SELECT count(*) FROM nodes`).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != 2 {
		t.Fatalf("%d rows left, want the node and the idle server", kept)
	}
	var rules int
	if err = conn.QueryRow(ctx, `SELECT count(*) FROM rules WHERE node_id=1`).Scan(&rules); err != nil {
		t.Fatal(err)
	}
	if rules != 1 {
		t.Fatalf("the node lost its rules: %d", rules)
	}
	// The moved machine's own ledger is archived, not lost.
	var archived int
	if err = conn.QueryRow(ctx, `SELECT count(*) FROM deleted_node_grants WHERE node_id=2`).Scan(&archived); err != nil {
		t.Fatal(err)
	}
	if archived != 1 {
		t.Fatalf("grants of the moved machine not archived: %d", archived)
	}
}

// Without another machine online there is nothing to take over the node's
// identity, so the request is refused and the node is untouched.
func TestReplaceFirstServerNeedsSuccessor(t *testing.T) {
	conn, ctx := pgTestConn(t)
	pgTestSchema(t, ctx, conn)
	exec := func(sql string) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users(id,username,password_hash,is_admin) VALUES(1,'admin','x',true)`)
	exec(`INSERT INTO nodes(id,parent_node_id,name,token_hash,enabled,last_seen)
	 VALUES(1,NULL,'node','hash-first',true,NULL);
	 INSERT INTO nodes(id,parent_node_id,name,token_hash,enabled,last_seen)
	 VALUES(2,1,'srv','hash-second',true,now()-interval '5 minutes');`)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	recorder := httptest.NewRecorder()
	srv := &Server{}
	if srv.replaceFirstServer(ctx, tx, 1, 1, recorder) {
		t.Fatal("replaceFirstServer accepted a node without an online successor")
	}
	var refused struct{ Error string }
	if err = json.Unmarshal(recorder.Body.Bytes(), &refused); err != nil || !strings.Contains(refused.Error, "没有别的在线服务器") {
		t.Fatalf("refusal %q: %v", recorder.Body.String(), err)
	}
	var tokenHash string
	if err = conn.QueryRow(ctx, `SELECT token_hash FROM nodes WHERE id=1`).Scan(&tokenHash); err != nil {
		t.Fatal(err)
	}
	if tokenHash != "hash-first" {
		t.Fatalf("the node was modified: %q", tokenHash)
	}
}

// A first server that still reports is refused: deleting a live machine would
// interrupt forwarding.
func TestReplaceFirstServerRefusesOnlineMachine(t *testing.T) {
	conn, ctx := pgTestConn(t)
	pgTestSchema(t, ctx, conn)
	exec := func(sql string) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users(id,username,password_hash,is_admin) VALUES(1,'admin','x',true)`)
	exec(`INSERT INTO nodes(id,parent_node_id,name,token_hash,enabled,last_seen)
	 VALUES(1,NULL,'node','hash-first',true,now());
	 INSERT INTO nodes(id,parent_node_id,name,token_hash,enabled,last_seen)
	 VALUES(2,1,'srv','hash-second',true,now());`)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	recorder := httptest.NewRecorder()
	srv := &Server{}
	if srv.replaceFirstServer(ctx, tx, 1, 1, recorder) {
		t.Fatal("a server that still reports was replaced")
	}
	if !strings.Contains(recorder.Body.String(), "已启用且在线") {
		t.Fatalf("refusal %q", recorder.Body.String())
	}
}
