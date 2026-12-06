package store

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// defaultStatementTimeout bounds a single request statement when the operator
// sets no override. Long migrations run through modes that pass no Options, so
// they are never cut short by this value.
const defaultStatementTimeout = 30 * time.Second

// Options tunes a pool that serves requests. The zero value keeps the library
// defaults, which suit the one-shot CLI modes: they run one statement at a
// time and must never be cut short by a request timeout.
type Options struct {
	// StatementTimeout bounds one statement on the serve pool. A panel request
	// waiting on a lock must fail fast instead of holding the connection every
	// other request needs. Zero disables the bound.
	StatementTimeout time.Duration
}

// Open opens the pool used by the CLI modes: the same sizing as serve, no
// per-statement timeout.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	return OpenWithOptions(ctx, url, Options{})
}

// OpenWithOptions opens the pool with the sizing from the environment and the
// statement timeout from options.
func OpenWithOptions(ctx context.Context, url string, options Options) (*pgxpool.Pool, error) {
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		// pgx parsing errors may quote the entire DSN, including its password.
		return nil, errInvalidConfiguration
	}
	if _, set := config.ConnConfig.RuntimeParams["application_name"]; !set {
		// Names the panel in pg_stat_activity and every slow-query log.
		config.ConnConfig.RuntimeParams["application_name"] = "nekopass"
	}
	applyPoolSizing(config)
	applyStatementTimeout(config, options.StatementTimeout)
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, errInvalidConfiguration
	}
	if err = pool.Ping(ctx); err != nil {
		pool.Close()
		if cause := connectFailure(err); cause != "" {
			return nil, fmt.Errorf("cannot connect to PostgreSQL: %s; check database availability and connection configuration", cause)
		}
		return nil, cannotConnectError
	}
	return pool, nil
}

// ServeStatementTimeout reads NEKOPASS_DB_STATEMENT_TIMEOUT for the panel's
// own pool. Unset means the default; "0" disables the bound explicitly.
func ServeStatementTimeout() time.Duration {
	raw := strings.TrimSpace(os.Getenv("NEKOPASS_DB_STATEMENT_TIMEOUT"))
	if raw == "" {
		return defaultStatementTimeout
	}
	return envDuration("NEKOPASS_DB_STATEMENT_TIMEOUT")
}

// applyPoolSizing reads the pool ceiling from the environment so a one-vCPU
// box can be told to open no more connections than PostgreSQL has workers, and
// a busy controller can raise it without a rebuild.
func applyPoolSizing(config *pgxpool.Config) {
	if n := envInt32("NEKOPASS_DB_MAX_CONNS"); n > 0 {
		config.MaxConns = n
	}
	if n := envInt32("NEKOPASS_DB_MIN_CONNS"); n > 0 {
		config.MinConns = n
	}
	if config.MinConns > config.MaxConns {
		// pgx validates MinConns<=MaxConns while connecting; clamp instead of
		// refusing to start over an environment typo.
		config.MinConns = config.MaxConns
	}
	if d := envDuration("NEKOPASS_DB_CONN_MAX_LIFETIME"); d > 0 {
		config.MaxConnLifetime = d
	}
	if d := envDuration("NEKOPASS_DB_CONN_MAX_IDLE_TIME"); d > 0 {
		config.MaxConnIdleTime = d
	}
}

// applyStatementTimeout leaves a statement_timeout already present in the DSN
// alone: an operator who set it there has decided, and a silent override would
// be a surprise.
func applyStatementTimeout(config *pgxpool.Config, timeout time.Duration) {
	if timeout <= 0 {
		return
	}
	if _, set := config.ConnConfig.RuntimeParams["statement_timeout"]; set {
		return
	}
	config.ConnConfig.RuntimeParams["statement_timeout"] = strconv.FormatInt(timeout.Milliseconds(), 10)
}

func envInt32(name string) int32 {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return 0
	}
	value, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || value <= 0 {
		slog.Warn("ignoring invalid pool setting", "variable", name, "value", raw)
		return 0
	}
	return int32(value)
}

func envDuration(name string) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return 0
	}
	value, err := time.ParseDuration(raw)
	if err != nil || value < 0 {
		slog.Warn("ignoring invalid duration", "variable", name, "value", raw)
		return 0
	}
	return value
}
