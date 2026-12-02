package agent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nekopass/nekopass/internal/control"
	"github.com/nekopass/nekopass/internal/store"
)

// Machines installed with a node's connect command reach the panel through
// its URL with the node's join token. The first becomes the node's first
// server, the next one a new server; each stores its own credential and
// reports with it.
func TestMachinesJoinNodeThroughPanelURL(t *testing.T) {
	dsn := os.Getenv("NEKOPASS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated test database")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasSuffix(cfg.ConnConfig.Database, "_test") {
		t.Fatal("requires *_test database")
	}
	ctx := context.Background()
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err = store.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	join, primary := control.Secret(), control.Secret()
	var node int64
	if err = pool.QueryRow(ctx, "INSERT INTO nodes(name,token,token_hash,join_token,join_token_hash) VALUES($1,$2,$3,$4,$5) RETURNING id",
		control.Secret(), primary, control.Hash(primary), join, control.Hash(join)).Scan(&node); err != nil {
		t.Fatal(err)
	}
	defer func() {
		pool.Exec(ctx, "DELETE FROM nodes WHERE parent_node_id=$1", node)
		pool.Exec(ctx, "DELETE FROM nodes WHERE id=$1", node)
	}()
	panel := httptest.NewServer(control.New(pool).Handler(http.NotFoundHandler()))
	defer panel.Close()
	endpoint := strings.Replace(panel.URL, "http://", "ws://", 1)
	start := func() *State {
		state, e := resilienceEngine(t)
		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- Run(runCtx, e, endpoint, join) }()
		t.Cleanup(func() {
			cancel()
			<-done
		})
		return state
	}
	// await waits until server is bound to state's instance with the
	// credential state stored, and has reported.
	await := func(state *State, query string, args ...any) int64 {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			var server int64
			var token string
			if pool.QueryRow(ctx, query, append(args, state.Instance)...).Scan(&server, &token) == nil {
				if stored, _ := state.Credential(join); stored == token {
					return server
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("machine did not join with its own credential")
		return 0
	}
	first := start()
	if got := await(first, "SELECT id,token FROM nodes WHERE id=$1 AND instance_id=$2 AND last_seen IS NOT NULL", node); got != node {
		t.Fatalf("first machine joined server %d, want the node's first server %d", got, node)
	}
	second := start()
	child := await(second, "SELECT id,token FROM nodes WHERE parent_node_id=$1 AND instance_id=$2 AND last_seen IS NOT NULL", node)
	var weight int
	var enabled bool
	if err = pool.QueryRow(ctx, "SELECT server_weight,enabled FROM nodes WHERE id=$1", child).Scan(&weight, &enabled); err != nil || weight != 1 || !enabled {
		t.Fatalf("joined server weight %d enabled %v: %v", weight, enabled, err)
	}
	if credential, _ := first.Credential(join); credential != primary {
		t.Fatal("first machine lost its credential")
	}
}

// An administrator deletes a joined server. Its machine still holds the
// node's join token and the deleted server's accounting: it re-joins as a new
// server, archives that accounting, restarts and comes online, instead of
// being refused forever for usage the new server never had.
func TestDeletedServerRejoinsWithCleanAccounting(t *testing.T) {
	dsn := os.Getenv("NEKOPASS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated test database")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasSuffix(cfg.ConnConfig.Database, "_test") {
		t.Fatal("requires *_test database")
	}
	ctx := context.Background()
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err = store.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	join, primary := control.Secret(), control.Secret()
	var node int64
	if err = pool.QueryRow(ctx, "INSERT INTO nodes(name,token,token_hash,instance_id,last_seen,join_token,join_token_hash) VALUES($1,$2,$3,$4,now(),$5,$6) RETURNING id",
		control.Secret(), primary, control.Hash(primary), control.Secret(), join, control.Hash(join)).Scan(&node); err != nil {
		t.Fatal(err)
	}
	defer func() {
		pool.Exec(ctx, "DELETE FROM nodes WHERE parent_node_id=$1", node)
		pool.Exec(ctx, "DELETE FROM nodes WHERE id=$1", node)
	}()
	panel := httptest.NewServer(control.New(pool).Handler(http.NotFoundHandler()))
	defer panel.Close()
	endpoint := strings.Replace(panel.URL, "http://", "ws://", 1)
	path := t.TempDir() + "/state.db"
	run := func() (*State, chan error, context.CancelFunc) {
		state, err := OpenState(path)
		if err != nil {
			t.Fatal(err)
		}
		e, err := NewEngine(state, 100)
		if err != nil {
			t.Fatal(err)
		}
		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			err := Run(runCtx, e, endpoint, join)
			e.Close()
			state.Close()
			done <- err
		}()
		return state, done, cancel
	}
	online := func(query string, args ...any) int64 {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			var id int64
			if pool.QueryRow(ctx, query, args...).Scan(&id) == nil {
				return id
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("server did not come online")
		return 0
	}
	// The machine joins as an additional server (the first one is in use).
	state, done, cancel := run()
	first := online("SELECT id FROM nodes WHERE parent_node_id=$1 AND instance_id=$2 AND last_seen IS NOT NULL", node, state.Instance)
	cancel()
	<-done
	// It holds accounting for its server; then an administrator deletes it.
	state, err = OpenState(path)
	if err != nil {
		t.Fatal(err)
	}
	instance := state.Instance
	if err = state.SaveUser(424242, DiskUser{Issued: 1000, Spent: 100, Traffic: 80, Charged: 80, Metered: true}); err != nil {
		t.Fatal(err)
	}
	state.Close()
	if _, err = pool.Exec(ctx, "DELETE FROM nodes WHERE id=$1", first); err != nil {
		t.Fatal(err)
	}
	// The machine re-joins as a new server and stops; its next start archives
	// the old accounting before anything is forwarded.
	_, done, cancel = run()
	select {
	case err = <-done:
		if !errors.Is(err, ErrStateReset) {
			t.Fatalf("Run ended with %v, want ErrStateReset", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("rejoining machine kept running with the deleted server's accounting")
	}
	cancel()
	if backups, _ := filepath.Glob(path + ".before-join-*"); len(backups) != 0 {
		t.Fatalf("state archived while the old configuration was running: %v", backups)
	}
	state, err = OpenState(path)
	if err != nil {
		t.Fatal(err)
	}
	if backups, _ := filepath.Glob(path + ".before-join-*"); len(backups) != 1 {
		t.Fatalf("previous state not backed up: %v", backups)
	}
	users, _ := state.LoadUsers()
	pending, _ := state.RestorePending()
	credential, _ := state.Credential(join)
	if len(users) != 0 || !pending || state.Instance != instance || credential == "" {
		t.Fatalf("state not reset for the new server: users %v, restore pending %v, credential kept %v", users, pending, credential != "")
	}
	state.Close()
	// After the restart it restores from the panel and comes online.
	_, done, cancel = run()
	defer func() {
		cancel()
		<-done
	}()
	second := online("SELECT id FROM nodes WHERE parent_node_id=$1 AND instance_id=$2 AND last_seen IS NOT NULL AND id<>$3 AND sync_error NOT LIKE '%主控拒绝同步%'", node, instance, first)
	if second == first {
		t.Fatal("deleted server came back")
	}
}
