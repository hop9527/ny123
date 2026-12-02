package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	pb "github.com/nekopass/nekopass/internal/protocol"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestTransientExchangeErrorsAreRetriedNotFlagged(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"lock timeout", &pgconn.PgError{Code: "55P03"}, true},
		{"deadlock", fmt.Errorf("exchange: %w", &pgconn.PgError{Code: "40P01"}), true},
		{"serialization", &pgconn.PgError{Code: "40001"}, true},
		{"statement timeout", &pgconn.PgError{Code: "57014"}, true},
		{"stream closed", context.Canceled, true},
		{"check violation", &pgconn.PgError{Code: "23514"}, false},
		{"report validation", errors.New("invalid usage counters"), false},
	} {
		if got := transientExchangeError(tc.err); got != tc.want {
			t.Errorf("%s: transient = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestRejectionLogThrottlesPerNodeAndReason(t *testing.T) {
	var out bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	defer slog.SetDefault(previous)
	var l rejectionLog
	for range 5 {
		l.record(1, "invalid report", nil)
	}
	l.record(2, "invalid report", nil)
	if n := strings.Count(out.String(), "node report rejected"); n != 2 {
		t.Fatalf("repeated rejections logged %d lines, want one per node:\n%s", n, out.String())
	}
	l.record(1, "usage counters regressed", errors.New("usage counters regressed"))
	if n := strings.Count(out.String(), "node report rejected"); n != 3 {
		t.Fatal("a new reason was withheld")
	}
	l.clear(1)
	out.Reset()
	l.record(1, "usage counters regressed", nil)
	if !strings.Contains(out.String(), "node report rejected") {
		t.Fatal("rejection after an accepted report was withheld")
	}
}

func TestTruncateKeepsValidUTF8(t *testing.T) {
	s := "主控拒绝同步：" + strings.Repeat("x", 10)
	for n := range len(s) + 2 {
		got := truncate(s, n)
		if len(got) > n || !utf8.ValidString(got) || !strings.HasPrefix(s, got) {
			t.Fatalf("truncate(%d) = %q", n, got)
		}
	}
}

func TestStreamConnConfigBoundsLockWaits(t *testing.T) {
	base, err := pgx.ParseConfig("postgres://user@localhost/db?application_name=panel")
	if err != nil {
		t.Fatal(err)
	}
	config := streamConnConfig(base)
	if config.RuntimeParams["lock_timeout"] == "" || config.RuntimeParams["statement_timeout"] == "" || config.RuntimeParams["application_name"] != "panel" {
		t.Fatalf("stream session parameters %v", config.RuntimeParams)
	}
	if _, changed := base.RuntimeParams["lock_timeout"]; changed || base.BuildContextWatcherHandler != nil && config.BuildContextWatcherHandler == nil {
		t.Fatal("pool configuration modified")
	}
}

// A report the panel refuses must leave a visible reason on the node instead
// of making it look offline, and the next accepted report clears it.
func TestRejectedReportIsRecordedOnNode(t *testing.T) {
	f := newSecurityFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	pb.RegisterControlServer(srv, &StreamServer{Server: f.s})
	go srv.Serve(ln)
	defer srv.Stop()
	token := Secret()
	var node int64
	if err := f.p.QueryRow(ctx, "INSERT INTO nodes(name,token_hash,token,tunnel_exit_enabled,tunnel_public_host,tunnel_listen_port) VALUES($1,$2,$3,true,'exit.example.test',24443) RETURNING id", Secret(), Hash(token), token).Scan(&node); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", node) })
	client, err := grpc.NewClient(ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	instance := Secret()
	exchange := func(version int32) error {
		t.Helper()
		stream, err := pb.NewControlClient(client).Connect(metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token))
		if err != nil {
			return err
		}
		defer stream.CloseSend()
		if err := stream.Send(&pb.AgentMessage{InstanceId: instance, ProtocolVersion: version, AgentVersion: "dev"}); err != nil {
			return err
		}
		_, err = stream.Recv()
		return err
	}
	syncError := func() string {
		t.Helper()
		var value string
		if err := f.p.QueryRow(ctx, "SELECT sync_error FROM nodes WHERE id=$1", node).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	if err := exchange(5); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("old Agent with a tunnel exit accepted: %v", err)
	}
	if got := syncError(); !strings.HasPrefix(got, "主控拒绝同步：upgrade this Agent to protocol v6") {
		t.Fatalf("rejection not recorded: %q", got)
	}
	if _, err := f.p.Exec(ctx, "UPDATE nodes SET tunnel_exit_enabled=false WHERE id=$1", node); err != nil {
		t.Fatal(err)
	}
	if err := exchange(12); err != nil {
		t.Fatal(err)
	}
	if got := syncError(); got != "" {
		t.Fatalf("accepted report left the rejection: %q", got)
	}
}

// Agents repeat unchanged counters every second; the grant row must not be
// rewritten for them.
func TestRepeatedUsageReportLeavesGrantUntouched(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := context.Background()
	if _, err := f.p.Exec(ctx, "UPDATE users SET quota_bytes=1000000000 WHERE id=$1", f.user); err != nil {
		t.Fatal(err)
	}
	var node int64
	if err := f.p.QueryRow(ctx, "INSERT INTO nodes(name,token_hash,protocol_version) VALUES($1,$2,25) RETURNING id", Secret(), Secret()).Scan(&node); err != nil {
		t.Fatal(err)
	}
	testAuthorize(t, f.p, f.user, node)
	t.Cleanup(func() {
		f.p.Exec(context.Background(), "DELETE FROM grants WHERE node_id=$1", node)
		f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", node)
	})
	stream := &StreamServer{Server: f.s}
	report := &pb.AgentMessage{ProtocolVersion: 25, InstanceId: Secret(), RequestUsers: []int64{f.user}}
	if _, err := stream.exchange(ctx, f.p, node, report); err != nil {
		t.Fatal(err)
	}
	report.RequestUsers = nil
	report.Usage = []*pb.Usage{{UserId: f.user, Spent: 100, Traffic: 50, ChargedBytes: 50}}
	version := func() string {
		t.Helper()
		var xmin string
		if err := f.p.QueryRow(ctx, "SELECT xmin::text FROM grants WHERE node_id=$1 AND user_id=$2", node, f.user).Scan(&xmin); err != nil {
			t.Fatal(err)
		}
		return xmin
	}
	if _, err := stream.exchange(ctx, f.p, node, report); err != nil {
		t.Fatal(err)
	}
	before := version()
	if _, err := stream.exchange(ctx, f.p, node, report); err != nil {
		t.Fatal(err)
	}
	if version() != before {
		t.Fatal("unchanged usage rewrote the grant")
	}
	report.Usage[0].Traffic, report.Usage[0].ChargedBytes = 80, 80
	if _, err := stream.exchange(ctx, f.p, node, report); err != nil {
		t.Fatal(err)
	}
	var traffic int64
	if err := f.p.QueryRow(ctx, "SELECT traffic FROM grants WHERE node_id=$1 AND user_id=$2", node, f.user).Scan(&traffic); err != nil || traffic != 80 || version() == before {
		t.Fatal("changed usage not stored", traffic, err)
	}
}

// An Agent error that names one rule fails only that rule; errors without a
// rule or user scope still fail every rule on the node.
func TestRuleScopedSyncErrorFailsOnlyThatRule(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := context.Background()
	var entry int64
	if err := f.p.QueryRow(ctx, `INSERT INTO nodes(name,token_hash,protocol_version,last_seen,applied_revision) VALUES($1,$2,$3,now(),1000000) RETURNING id`, Secret(), Secret(), pb.ScopedSyncErrorVersion).Scan(&entry); err != nil {
		t.Fatal(err)
	}
	testAuthorize(t, f.p, f.user, entry)
	t.Cleanup(func() {
		f.p.Exec(context.Background(), "DELETE FROM rule_usage WHERE node_id=$1", entry)
		f.p.Exec(context.Background(), "DELETE FROM rules WHERE node_id=$1", entry)
		f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", entry)
	})
	var ids [2]int64
	for i := range ids {
		w := f.request(f.user, "rules", "POST", RuleInput{NodeID: entry, Targets: []string{"1.1.1.1:443"}, Protocol: "tcp", Enabled: true})
		securityStatus(t, w, 200)
		var created struct {
			ID int64 `json:"id"`
		}
		json.Unmarshal(w.Body.Bytes(), &created)
		ids[i] = created.ID
	}
	statuses := func(syncError string) [2]string {
		t.Helper()
		if _, err := f.p.Exec(ctx, "UPDATE nodes SET sync_error=$2,last_seen=now() WHERE id=$1", entry, syncError); err != nil {
			t.Fatal(err)
		}
		w := f.request(f.user, "rules", "GET", nil)
		securityStatus(t, w, 200)
		var rows []struct {
			ID     int64  `json:"id"`
			Status string `json:"status"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		var result [2]string
		for _, r := range rows {
			for i, id := range ids {
				if r.ID == id {
					result[i] = r.Status
				}
			}
		}
		return result
	}
	for syncError, want := range map[string][2]string{
		"": {"active", "active"},
		fmt.Sprintf("rule %d: listen tcp :80: bind: address already in use", ids[0]):             {"failed", "active"},
		fmt.Sprintf("UDP rule %d: x; TLS rule %d: SNI unavailable", ids[1], ids[1]):              {"active", "failed"},
		fmt.Sprintf("rule %d: x; tunnel: listen tcp :443: bind: address already in use", ids[0]): {"failed", "failed"},
		fmt.Sprintf("user %d: quota epoch regressed", f.user):                                    {"failed", "failed"},
		fmt.Sprintf("user %d: quota epoch regressed", f.user+1000000):                            {"active", "active"},
		"主控拒绝同步：invalid report":                                                                  {"failed", "failed"},
	} {
		if got := statuses(syncError); got != want {
			t.Errorf("sync error %q: statuses %v, want %v", syncError, got, want)
		}
	}
	// Older agents hold their revision back on any error, so every rule on
	// such a node still shows the failure rather than "pending".
	if _, err := f.p.Exec(ctx, "UPDATE nodes SET protocol_version=$2 WHERE id=$1", entry, pb.ScopedSyncErrorVersion-1); err != nil {
		t.Fatal(err)
	}
	if got := statuses(fmt.Sprintf("rule %d: listen tcp :80: bind: address already in use", ids[0])); got != [2]string{"failed", "failed"} {
		t.Errorf("old Agent with a rule error: statuses %v, want both failed", got)
	}
}

// Counters of deleted rules are recorded and then released to the Agent;
// counters of existing rules, including ones moved to another node, are kept.
func TestPanelReleasesCountersOfDeletedRules(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := context.Background()
	var node int64
	if err := f.p.QueryRow(ctx, "INSERT INTO nodes(name,token_hash,protocol_version) VALUES($1,$2,$3) RETURNING id", Secret(), Secret(), pb.CurrentVersion).Scan(&node); err != nil {
		t.Fatal(err)
	}
	testAuthorize(t, f.p, f.user, node)
	t.Cleanup(func() {
		f.p.Exec(context.Background(), "DELETE FROM rule_usage WHERE node_id=$1", node)
		f.p.Exec(context.Background(), "DELETE FROM rules WHERE node_id=$1", node)
		f.p.Exec(context.Background(), "DELETE FROM grants WHERE node_id=$1", node)
		f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", node)
	})
	var ids [2]int64
	for i := range ids {
		w := f.request(f.user, "rules", "POST", RuleInput{NodeID: node, Targets: []string{"1.1.1.1:443"}, Protocol: "tcp", Enabled: true})
		securityStatus(t, w, 200)
		var created struct {
			ID int64 `json:"id"`
		}
		json.Unmarshal(w.Body.Bytes(), &created)
		ids[i] = created.ID
	}
	kept, deleted := ids[0], ids[1]
	if _, err := f.p.Exec(ctx, "DELETE FROM rules WHERE id=$1", deleted); err != nil {
		t.Fatal(err)
	}
	stream := &StreamServer{Server: f.s}
	report := &pb.AgentMessage{ProtocolVersion: pb.CurrentVersion, InstanceId: Secret(), RuleUsage: []*pb.RuleUsage{{RuleId: kept, Traffic: 10}, {RuleId: deleted, Traffic: 25}}}
	out, err := stream.exchange(ctx, f.p, node, report)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.ForgetRuleUsage) != 1 || out.ForgetRuleUsage[0] != deleted {
		t.Fatalf("forget list %v, want only deleted rule %d", out.ForgetRuleUsage, deleted)
	}
	var traffic int64
	if err := f.p.QueryRow(ctx, "SELECT traffic FROM rule_usage WHERE node_id=$1 AND rule_id=$2", node, deleted).Scan(&traffic); err != nil || traffic != 25 {
		t.Fatalf("final traffic of the deleted rule not recorded: %d %v", traffic, err)
	}
	// Agents before ForgetRuleUsageVersion cannot use the list.
	report.ProtocolVersion = pb.ForgetRuleUsageVersion - 1
	if out, err = stream.exchange(ctx, f.p, node, report); err != nil || len(out.ForgetRuleUsage) != 0 {
		t.Fatalf("old Agent sent forget list %v, err %v", out.GetForgetRuleUsage(), err)
	}
	report.ProtocolVersion = pb.CurrentVersion
	report.RuleUsage = nil
	if out, err = stream.exchange(ctx, f.p, node, report); err != nil || len(out.ForgetRuleUsage) != 0 {
		t.Fatalf("report without counters: forget %v, err %v", out.GetForgetRuleUsage(), err)
	}
}

// controlFixture serves the control stream for one new node and returns a
// function that opens a stream with its token.
func controlFixture(t *testing.T) (*securityFixture, int64, func(context.Context) (pb.Control_ConnectClient, error)) {
	t.Helper()
	f := newSecurityFixture(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	pb.RegisterControlServer(srv, &StreamServer{Server: f.s})
	go srv.Serve(ln)
	t.Cleanup(srv.Stop)
	token := Secret()
	var node int64
	if err := f.p.QueryRow(context.Background(), "INSERT INTO nodes(name,token_hash,token) VALUES($1,$2,$3) RETURNING id", Secret(), Hash(token), token).Scan(&node); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", node) })
	client, err := grpc.NewClient(ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	open := func(ctx context.Context) (pb.Control_ConnectClient, error) {
		return pb.NewControlClient(client).Connect(metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token))
	}
	return f, node, open
}

func exchangeOnce(stream pb.Control_ConnectClient, instance string) error {
	if err := stream.Send(&pb.AgentMessage{InstanceId: instance, ProtocolVersion: pb.CurrentVersion, AgentVersion: "dev"}); err != nil {
		return err
	}
	_, err := stream.Recv()
	return err
}

// Behind a proxy a dead Agent connection can look alive to the panel. A
// reconnecting Agent replaces its own silent stream instead of being refused.
func TestReconnectingAgentReplacesItsSilentStream(t *testing.T) {
	previous := streamTakeoverAfter
	streamTakeoverAfter = 300 * time.Millisecond
	t.Cleanup(func() { streamTakeoverAfter = previous })
	_, _, open := controlFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	instance := Secret()
	old, err := open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := exchangeOnce(old, instance); err != nil {
		t.Fatal(err)
	}
	// While the current stream is live, a second one is refused.
	second, err := open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := exchangeOnce(second, instance); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("duplicate of a live stream: %v", err)
	}
	time.Sleep(500 * time.Millisecond)
	replacement, err := open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := exchangeOnce(replacement, instance); err != nil {
		t.Fatalf("reconnect refused while the old stream was silent: %v", err)
	}
	if _, err := old.Recv(); status.Code(err) != codes.Aborted {
		t.Fatalf("replaced stream ended with %v, want Aborted", err)
	}
	if err := exchangeOnce(replacement, instance); err != nil {
		t.Fatalf("replacement stream stopped working: %v", err)
	}
}

func TestSilentStreamIsClosedAndReleasesTheNode(t *testing.T) {
	previous := streamIdleTimeout
	streamIdleTimeout = 500 * time.Millisecond
	t.Cleanup(func() { streamIdleTimeout = previous })
	_, _, open := controlFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	instance := Secret()
	silent, err := open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := exchangeOnce(silent, instance); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if _, err := silent.Recv(); status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("silent stream ended with %v, want DeadlineExceeded", err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("silent stream closed after %v", elapsed)
	}
	next, err := open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := exchangeOnce(next, instance); err != nil {
		t.Fatalf("node still held after its stream was closed: %v", err)
	}
}
