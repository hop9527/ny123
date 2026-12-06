package store

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const testDSN = "postgres://nekopass@/nekopass?host=/var/run/postgresql&sslmode=disable"

func parseTestConfig(t *testing.T) *pgxpool.Config {
	t.Helper()
	config, err := pgxpool.ParseConfig(testDSN)
	if err != nil {
		t.Fatalf("parse config: %v", err)
	}
	return config
}

func TestApplyPoolSizingUsesDefaultsWithoutEnvironment(t *testing.T) {
	config := parseTestConfig(t)
	before := *config
	applyPoolSizing(config)
	if config.MaxConns != before.MaxConns || config.MinConns != before.MinConns {
		t.Fatalf("pool sizing changed without environment: max %d->%d min %d->%d",
			before.MaxConns, config.MaxConns, before.MinConns, config.MinConns)
	}
}

func TestApplyPoolSizingReadsEnvironment(t *testing.T) {
	t.Setenv("NEKOPASS_DB_MAX_CONNS", "12")
	t.Setenv("NEKOPASS_DB_MIN_CONNS", "3")
	t.Setenv("NEKOPASS_DB_CONN_MAX_LIFETIME", "30m")
	t.Setenv("NEKOPASS_DB_CONN_MAX_IDLE_TIME", "5m")
	config := parseTestConfig(t)
	applyPoolSizing(config)
	if config.MaxConns != 12 || config.MinConns != 3 {
		t.Fatalf("got max %d min %d, want 12/3", config.MaxConns, config.MinConns)
	}
	if config.MaxConnLifetime != 30*time.Minute || config.MaxConnIdleTime != 5*time.Minute {
		t.Fatalf("got lifetime %s idle %s", config.MaxConnLifetime, config.MaxConnIdleTime)
	}
}

func TestApplyPoolSizingClampsMinimumAboveMaximum(t *testing.T) {
	t.Setenv("NEKOPASS_DB_MAX_CONNS", "4")
	t.Setenv("NEKOPASS_DB_MIN_CONNS", "20")
	config := parseTestConfig(t)
	applyPoolSizing(config)
	if config.MinConns != config.MaxConns {
		t.Fatalf("MinConns %d not clamped to MaxConns %d", config.MinConns, config.MaxConns)
	}
}

func TestApplyPoolSizingIgnoresInvalidValues(t *testing.T) {
	t.Setenv("NEKOPASS_DB_MAX_CONNS", "many")
	t.Setenv("NEKOPASS_DB_CONN_MAX_LIFETIME", "-1h")
	config := parseTestConfig(t)
	before := *config
	applyPoolSizing(config)
	if config.MaxConns != before.MaxConns || config.MaxConnLifetime != before.MaxConnLifetime {
		t.Fatalf("invalid environment changed the pool")
	}
}

func TestApplyStatementTimeoutSetsRuntimeParameter(t *testing.T) {
	config := parseTestConfig(t)
	applyStatementTimeout(config, 15*time.Second)
	if got := config.ConnConfig.RuntimeParams["statement_timeout"]; got != "15000" {
		t.Fatalf("statement_timeout = %q, want \"15000\"", got)
	}
}

func TestApplyStatementTimeoutKeepsDSNValue(t *testing.T) {
	config, err := pgxpool.ParseConfig(testDSN + "&statement_timeout=2500")
	if err != nil {
		t.Fatalf("parse config: %v", err)
	}
	applyStatementTimeout(config, 15*time.Second)
	if got := config.ConnConfig.RuntimeParams["statement_timeout"]; got != "2500" {
		t.Fatalf("statement_timeout = %q, want the DSN value \"2500\"", got)
	}
}

func TestApplyStatementTimeoutDisabledByZero(t *testing.T) {
	config := parseTestConfig(t)
	applyStatementTimeout(config, 0)
	if _, set := config.ConnConfig.RuntimeParams["statement_timeout"]; set {
		t.Fatalf("statement_timeout set although the bound is disabled")
	}
}

func TestServeStatementTimeoutUsesDefaultAndExplicitZero(t *testing.T) {
	t.Setenv("NEKOPASS_DB_STATEMENT_TIMEOUT", "")
	if got := ServeStatementTimeout(); got != defaultStatementTimeout {
		t.Fatalf("unset timeout = %s, want %s", got, defaultStatementTimeout)
	}
	t.Setenv("NEKOPASS_DB_STATEMENT_TIMEOUT", "0")
	if got := ServeStatementTimeout(); got != 0 {
		t.Fatalf("explicit zero = %s, want 0", got)
	}
	t.Setenv("NEKOPASS_DB_STATEMENT_TIMEOUT", "5s")
	if got := ServeStatementTimeout(); got != 5*time.Second {
		t.Fatalf("configured timeout = %s, want 5s", got)
	}
}
