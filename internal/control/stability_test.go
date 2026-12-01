package control

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestDatabaseUnavailableClassifiesOutages(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"recovery mode", &pgconn.PgError{Code: "57P03"}, true},
		{"disk full", &pgconn.PgError{Code: "53100"}, true},
		{"too many connections", &pgconn.PgError{Code: "53300"}, true},
		{"connection failure", &pgconn.PgError{Code: "08006"}, true},
		{"wrapped admin shutdown", fmt.Errorf("query: %w", &pgconn.PgError{Code: "57P01"}), true},
		{"unique violation", &pgconn.PgError{Code: "23505"}, false},
		{"malformed code", &pgconn.PgError{Code: "57"}, false},
		{"no rows", pgx.ErrNoRows, false},
		{"validation", errors.New("usage counters regressed"), false},
		{"nil", nil, false},
	} {
		if got := databaseUnavailable(tc.err); got != tc.want {
			t.Errorf("%s: databaseUnavailable = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestControlStoreErrorIsRetryableAndHidesDetails(t *testing.T) {
	err := controlStoreError(errors.New("failed to connect to `user=nekopass database=nekopass`: /var/run/postgresql/.s.PGSQL.5433"))
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("code %v, want Unavailable", status.Code(err))
	}
	if strings.Contains(err.Error(), "postgresql") || strings.Contains(err.Error(), "nekopass") {
		t.Fatalf("database details sent to the node: %v", err)
	}
	if code := status.Code(controlStoreError(context.Canceled)); code != codes.Canceled {
		t.Fatalf("cancelled stream reported as %v", code)
	}
}

func TestThrottledErrorLogLimitsRepeats(t *testing.T) {
	var out bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	defer slog.SetDefault(previous)
	l := throttledErrorLog{message: "automatic renewal", interval: time.Minute}
	start := time.Unix(1000, 0)
	failure := errors.New("database down")
	for i := range 120 {
		l.record(start.Add(time.Duration(i)*time.Second), failure)
	}
	if lines := strings.Count(out.String(), "automatic renewal"); lines != 2 {
		t.Fatalf("120 failures over two minutes logged %d lines, want 2:\n%s", lines, out.String())
	}
	if !strings.Contains(out.String(), "suppressed=59") {
		t.Fatalf("withheld repeats not counted:\n%s", out.String())
	}
	out.Reset()
	l.record(start.Add(3*time.Minute), nil)
	if !strings.Contains(out.String(), "automatic renewal recovered") {
		t.Fatalf("recovery not logged:\n%s", out.String())
	}
	out.Reset()
	l.record(start.Add(4*time.Minute), nil)
	l.record(start.Add(5*time.Minute), failure)
	if strings.Count(out.String(), "automatic renewal") != 1 || strings.Contains(out.String(), "recovered") {
		t.Fatalf("a new failure after recovery must log once:\n%s", out.String())
	}
}
