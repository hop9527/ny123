package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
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
				if stored, _ := state.Credential(); stored == token {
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
	if credential, _ := first.Credential(); credential != primary {
		t.Fatal("first machine lost its credential")
	}
}
