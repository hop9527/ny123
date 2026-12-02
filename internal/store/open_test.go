package store

import (
	"context"
	"net"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestInvalidDatabaseConfigurationDoesNotExposePassword(t *testing.T) {
	password := "fixture-" + strings.Repeat("private", 3)
	dsn := "postgres://example:" + password + "@localhost:invalid/database"
	p, err := Open(context.Background(), dsn)
	if p != nil || err == nil {
		t.Fatal("invalid configuration was accepted")
	}
	if strings.Contains(err.Error(), password) || strings.Contains(err.Error(), dsn) {
		t.Fatal("database initialization error disclosed credentials")
	}
}

const fakePassword = "fixture-private-password"

// fakePostgres returns a DSN, password included, for a local server speaking
// the PostgreSQL wire protocol. With startupError set it refuses every
// connection with it, as a server in recovery does; otherwise reply answers
// each query.
func fakePostgres(t *testing.T, startupError *pgproto3.ErrorResponse, reply func(query string) []pgproto3.BackendMessage) string {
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
	return "postgres://nekopass:" + fakePassword + "@" + ln.Addr().String() + "/nekopass?sslmode=disable&default_query_exec_mode=simple_protocol"
}

func TestOpenReportsWhyPostgreSQLRefused(t *testing.T) {
	for _, refusal := range []*pgproto3.ErrorResponse{
		{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "57P03", Message: "the database system is in recovery mode"},
		{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "53100", Message: "could not write init file"},
		{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "28P01", Message: `password authentication failed for user "nekopass"`},
	} {
		p, err := Open(context.Background(), fakePostgres(t, refusal, nil))
		if p != nil || err == nil {
			t.Fatalf("%s: connection accepted", refusal.Code)
		}
		if !strings.Contains(err.Error(), refusal.Code) || !strings.Contains(err.Error(), refusal.Message) {
			t.Errorf("%s: startup error hides the cause: %v", refusal.Code, err)
		}
		if strings.Contains(err.Error(), fakePassword) {
			t.Fatalf("%s: startup error disclosed the password: %v", refusal.Code, err)
		}
	}
}

func TestOpenReportsUnreachableServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := ln.Addr().String()
	ln.Close()
	dsn := url.URL{Scheme: "postgres", User: url.UserPassword("nekopass", fakePassword), Host: address, Path: "/nekopass", RawQuery: "sslmode=disable&connect_timeout=5"}
	_, err = Open(context.Background(), dsn.String())
	if err == nil || !strings.Contains(err.Error(), address) || strings.Contains(err.Error(), fakePassword) {
		t.Fatalf("unreachable server reported as %v", err)
	}
}

func schemaVersionRow(version string) []pgproto3.BackendMessage {
	return []pgproto3.BackendMessage{
		&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{{Name: []byte("coalesce"), DataTypeOID: 23, DataTypeSize: 4, TypeModifier: -1}}},
		&pgproto3.DataRow{Values: [][]byte{[]byte(version)}},
		&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")},
	}
}

func TestCheckSchemaAdvisesMigrationOnlyForVersionMismatch(t *testing.T) {
	answer := func(schema []pgproto3.BackendMessage) func(string) []pgproto3.BackendMessage {
		return func(query string) []pgproto3.BackendMessage {
			if strings.Contains(query, "schema_version") {
				return schema
			}
			return []pgproto3.BackendMessage{&pgproto3.EmptyQueryResponse{}}
		}
	}
	for _, tc := range []struct {
		name       string
		startup    *pgproto3.ErrorResponse
		schema     []pgproto3.BackendMessage
		want, deny string
	}{
		{"current", nil, schemaVersionRow(strconv.Itoa(CurrentSchemaVersion)), "", ""},
		{"older", nil, schemaVersionRow(strconv.Itoa(CurrentSchemaVersion - 1)), "run -mode migrate", ""},
		{"never migrated", nil, []pgproto3.BackendMessage{&pgproto3.ErrorResponse{Severity: "ERROR", Code: "42P01", Message: `relation "schema_version" does not exist`}}, "run -mode migrate", ""},
		{"recovering", &pgproto3.ErrorResponse{Severity: "FATAL", Code: "57P03", Message: "the database system is in recovery mode"}, nil, "57P03", "migrate"},
		{"permission denied", nil, []pgproto3.BackendMessage{&pgproto3.ErrorResponse{Severity: "ERROR", Code: "42501", Message: "permission denied for table schema_version"}}, "42501", "migrate"},
	} {
		p, err := pgxpool.New(context.Background(), fakePostgres(t, tc.startup, answer(tc.schema)))
		if err != nil {
			t.Fatal(err)
		}
		err = CheckSchema(context.Background(), p)
		p.Close()
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: got %v, want an error mentioning %q", tc.name, err, tc.want)
		case tc.deny != "" && strings.Contains(err.Error(), tc.deny):
			t.Errorf("%s: %v must not advise %q", tc.name, err, tc.deny)
		}
	}
}
