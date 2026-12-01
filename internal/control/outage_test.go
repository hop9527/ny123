package control

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgxpool"
)

// captureLog sends the default logger to a buffer until the test ends.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &out
}

// fakePostgres returns a pool for a local server speaking the PostgreSQL wire
// protocol. With startupError set it refuses every connection with it, as a
// server in recovery does; otherwise reply answers each query.
func fakePostgres(t *testing.T, startupError *pgproto3.ErrorResponse, reply func(query string) []pgproto3.BackendMessage) *pgxpool.Pool {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				backend := pgproto3.NewBackend(conn, conn)
				if _, err := backend.ReceiveStartupMessage(); err != nil {
					return
				}
				if startupError != nil {
					backend.Send(startupError)
					_ = backend.Flush()
					return
				}
				backend.Send(&pgproto3.AuthenticationOk{})
				backend.Send(&pgproto3.ParameterStatus{Name: "client_encoding", Value: "UTF8"})
				backend.Send(&pgproto3.ParameterStatus{Name: "standard_conforming_strings", Value: "on"})
				backend.Send(&pgproto3.BackendKeyData{ProcessID: 1, SecretKey: []byte{0, 0, 0, 1}})
				backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
				for backend.Flush() == nil {
					message, err := backend.Receive()
					query, ok := message.(*pgproto3.Query)
					if err != nil || !ok {
						return
					}
					for _, m := range reply(query.String) {
						backend.Send(m)
					}
					backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
				}
			}()
		}
	}()
	p, err := pgxpool.New(context.Background(), "postgres://nekopass@"+ln.Addr().String()+"/nekopass?sslmode=disable&default_query_exec_mode=simple_protocol")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

var recoveryMode = &pgproto3.ErrorResponse{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "57P03", Message: "the database system is in recovery mode"}

func TestDBErrorAnswersOutagesWith503(t *testing.T) {
	out := captureLog(t)
	s := New(nil)
	for _, tc := range []struct {
		name   string
		err    error
		status int
		text   string
	}{
		{"recovery mode", &pgconn.PgError{Code: "57P03"}, 503, "数据库暂时不可用"},
		{"disk full", &pgconn.PgError{Code: "53100"}, 503, "数据库暂时不可用"},
		{"too many connections", &pgconn.PgError{Code: "53300"}, 503, "数据库暂时不可用"},
		{"connection refused", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}, 503, "数据库暂时不可用"},
		{"unique violation", &pgconn.PgError{Code: "23505"}, 409, "唯一约束"},
	} {
		w := httptest.NewRecorder()
		s.dbError(w, tc.err)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.text) {
			t.Errorf("%s: got %d %s, want %d containing %q", tc.name, w.Code, w.Body.String(), tc.status, tc.text)
		}
	}
	if !strings.Contains(out.String(), "database operation failed") || !strings.Contains(out.String(), "23505") {
		t.Fatalf("a rejected write is no longer logged:\n%s", out.String())
	}
}

func TestOutageLogThrottlesConcurrentRequestsUntilRecovery(t *testing.T) {
	out := captureLog(t)
	var l outageLog
	start := time.Unix(1000, 0)
	failure := &pgconn.PgError{Severity: "FATAL", Code: "57P03", Message: "the database system is in recovery mode"}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 100 {
				l.failure(start.Add(time.Duration(i)*100*time.Millisecond), failure)
			}
		}()
	}
	wg.Wait()
	if lines := strings.Count(out.String(), "database unavailable"); lines != 1 || !strings.Contains(out.String(), "57P03") {
		t.Fatalf("800 failures within 10 s logged %d lines, want 1 with the cause:\n%s", lines, out.String())
	}
	// Reads that still work while writes fail do not end the outage.
	l.succeeded(start.Add(30 * time.Second))
	if strings.Contains(out.String(), "available again") {
		t.Fatalf("success during an outage reported as recovery:\n%s", out.String())
	}
	l.failure(start.Add(75*time.Second), failure)
	if lines := strings.Count(out.String(), "database unavailable"); lines != 2 || !strings.Contains(out.String(), "suppressed=799") {
		t.Fatalf("withheld failures not reported a minute later:\n%s", out.String())
	}
	l.succeeded(start.Add(100 * time.Second))
	if strings.Contains(out.String(), "available again") {
		t.Fatalf("recovery reported within a minute of a failure:\n%s", out.String())
	}
	l.succeeded(start.Add(136 * time.Second))
	if !strings.Contains(out.String(), "database available again") {
		t.Fatalf("recovery not logged:\n%s", out.String())
	}
	out.Reset()
	l.succeeded(start.Add(200 * time.Second))
	l.failure(start.Add(201*time.Second), failure)
	if strings.Count(out.String(), "database unavailable") != 1 || strings.Contains(out.String(), "available again") {
		t.Fatalf("a new outage after recovery must log at once:\n%s", out.String())
	}
}

func TestSessionLookupDuringOutageIs503AndLoggedOnce(t *testing.T) {
	out := captureLog(t)
	s := New(fakePostgres(t, recoveryMode, nil))
	h := s.Handler(http.NotFoundHandler())
	for range 20 {
		r := httptest.NewRequest("GET", "http://panel.example.test/api/v1/me", nil)
		r.AddCookie(&http.Cookie{Name: "nekopass_session_http", Value: "session-token"})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 503 || !strings.Contains(w.Body.String(), "暂时无法验证登录状态") {
			t.Fatalf("session lookup during an outage answered %d %s", w.Code, w.Body.String())
		}
	}
	if lines := strings.Count(out.String(), "level="); lines != 1 || !strings.Contains(out.String(), "session lookup") || !strings.Contains(out.String(), "57P03") {
		t.Fatalf("20 failed session lookups logged %d lines, want 1 naming the cause:\n%s", lines, out.String())
	}
}
