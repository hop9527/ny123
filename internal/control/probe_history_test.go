package control

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"google.golang.org/protobuf/proto"
)

func TestProbeTrafficDayBoundaries(t *testing.T) {
	end := time.Date(2026, 10, 29, 0, 0, 5, 0, probeLocation)
	days := splitProbeTraffic(end.Add(-10*time.Second), end, 101, 203)
	if len(days) != 2 || days[0].RX != 50 || days[1].RX != 51 || days[0].TX != 101 || days[1].TX != 102 {
		t.Fatal(days)
	}
	for _, start := range []time.Time{end, end.Add(time.Second), end.Add(-40 * 24 * time.Hour)} {
		days = splitProbeTraffic(start, end, 100000, 200000)
		if len(days) == 0 || len(days) > 30 {
			t.Fatal("unbounded daily history", len(days))
		}
		for _, d := range days {
			if d.RX < 0 || d.TX < 0 {
				t.Fatal("negative allocation")
			}
		}
	}
	days = splitProbeTraffic(end.Add(-time.Second), end, math.MaxInt64, math.MaxInt64)
	if len(days) != 1 || days[0].RX != math.MaxInt64 {
		t.Fatal("large byte count overflow", days)
	}
}

func TestProbeForwardingIsSanitized(t *testing.T) {
	base := func() *pb.Probe {
		return &pb.Probe{SampledAt: 1, CpuReady: true, CpuPercent: 5, ForwardedReady: true, ForwardedEpoch: 9, ForwardedSeconds: 60,
			ForwardedUploadBytes: 100, ForwardedDownloadBytes: 200, ForwardedUploadMbps: 1.5, ForwardedDownloadMbps: 2.5}
	}
	p := base()
	cleanProbeForwarding(p)
	if !proto.Equal(p, base()) {
		t.Fatal("valid forwarding counters changed", p)
	}
	for _, change := range []func(*pb.Probe){
		func(p *pb.Probe) { p.ForwardedEpoch = 0 }, func(p *pb.Probe) { p.ForwardedEpoch = -1 },
		func(p *pb.Probe) { p.ForwardedUploadBytes = -1 }, func(p *pb.Probe) { p.ForwardedDownloadBytes = -1 },
		func(p *pb.Probe) { p.ForwardedSeconds = -1 }, func(p *pb.Probe) { p.ForwardedUploadMbps = math.NaN() },
		func(p *pb.Probe) { p.ForwardedDownloadMbps = math.Inf(1) }, func(p *pb.Probe) { p.ForwardedDownloadMbps = -2 },
	} {
		p := base()
		change(p)
		cleanProbeForwarding(p)
		// The rest of the sample stays usable.
		if p.ForwardedReady || p.ForwardedEpoch != 0 || p.ForwardedUploadBytes != 0 || p.ForwardedDownloadBytes != 0 || p.ForwardedUploadMbps != 0 || p.ForwardedDownloadMbps != 0 || !p.CpuReady {
			t.Fatal("invalid forwarding counters kept", p)
		}
	}
	// Without the ready flag nothing was measured.
	p = base()
	p.ForwardedReady = false
	cleanProbeForwarding(p)
	if p.ForwardedEpoch != 0 || p.ForwardedUploadMbps != 0 {
		t.Fatal("unmeasured forwarding kept", p)
	}
}

func TestProbeValidatesNewFields(t *testing.T) {
	base := func() *pb.Probe {
		return &pb.Probe{SampledAt: 1, BootId: "boot-fixture", NetworkCountersReady: true, NetworkCounters: []*pb.InterfaceTraffic{{Name: "eth0", RxBytes: 100, TxBytes: 200}}}
	}
	if !validProbe(base()) {
		t.Fatal("valid counters rejected")
	}
	for _, change := range []func(*pb.Probe){
		func(p *pb.Probe) { p.DiskReadBytesPerSecond = math.NaN() }, func(p *pb.Probe) { p.DiskWriteBytesPerSecond = -1 }, func(p *pb.Probe) { p.UptimeSeconds = -1 },
		func(p *pb.Probe) { p.BootId = "" }, func(p *pb.Probe) { p.NetworkCounters[0].RxBytes = -1 }, func(p *pb.Probe) { p.NetworkCounters = append(p.NetworkCounters, p.NetworkCounters[0]) },
		func(p *pb.Probe) {
			p.NetworkCounters[0].RxBytes = math.MaxInt64
			p.NetworkCounters = append(p.NetworkCounters, &pb.InterfaceTraffic{Name: "eth1", RxBytes: 1})
		},
	} {
		p := base()
		change(p)
		if validProbe(p) {
			t.Fatal("invalid probe accepted")
		}
	}
}

func TestProbePersistentTrafficHistoryAndPrivacy(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := context.Background()
	var node int64
	if err := f.p.QueryRow(ctx, "INSERT INTO nodes(name,token_hash,public_address) VALUES($1,$2,'203.0.113.91') RETURNING id", Secret(), Secret()).Scan(&node); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.p.Exec(ctx, "DELETE FROM nodes WHERE id=$1", node) })
	group := testAuthorize(t, f.p, f.user, node)
	base := time.Now().Add(-2 * time.Minute)
	// apply reports the counters of one counting session (epoch) of the
	// server's Agent, which has been counting for seconds.
	apply := func(at time.Time, epoch, seconds, upload, download int64) {
		t.Helper()
		p := &pb.Probe{SampledAt: at.Unix(), CpuReady: true, CpuPercent: 25, MemoryReady: true, MemoryTotal: 100, MemoryUsed: 40, DiskReady: true, DiskTotal: 100, DiskUsed: 60, UptimeReady: true, UptimeSeconds: 100,
			// Interface counters, which older Agents send, are ignored.
			BootId: "boot-b", NetworkCountersReady: true, NetworkCounters: []*pb.InterfaceTraffic{{Name: "eth1", RxBytes: at.Unix() * 1000, TxBytes: at.Unix() * 3000}},
			DiskIoReady: true, DiskReadBytesPerSecond: 2e6, DiskWriteBytesPerSecond: 3e6,
			ForwardedReady: true, ForwardedEpoch: epoch, ForwardedSeconds: seconds, ForwardedUploadBytes: upload, ForwardedDownloadBytes: download, ForwardedUploadMbps: 1.5, ForwardedDownloadMbps: 2.5}
		tr, err := f.p.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tr.Rollback(ctx)
		if err = acceptProbe(ctx, tr, node, p, at); err != nil {
			t.Fatal(err)
		}
		if err = tr.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// Upload is stored as tx_bytes and download as rx_bytes.
	totals := func(wantUpload, wantDownload int64) {
		t.Helper()
		var rx, txBytes int64
		if err := f.p.QueryRow(ctx, "SELECT COALESCE(sum(rx_bytes),0)::bigint,COALESCE(sum(tx_bytes),0)::bigint FROM node_probe_traffic_daily WHERE node_id=$1", node).Scan(&rx, &txBytes); err != nil || txBytes != wantUpload || rx != wantDownload {
			t.Fatalf("got upload %d download %d, want %d and %d; %v", txBytes, rx, wantUpload, wantDownload, err)
		}
		var total int64
		if err := f.p.QueryRow(ctx, "SELECT total_bytes FROM node_probe_traffic_totals WHERE owner_id=$1 AND server_id=$1", node).Scan(&total); err != nil || total != wantUpload+wantDownload {
			t.Fatalf("lifetime total %d, want %d; %v", total, wantUpload+wantDownload, err)
		}
	}
	apply(base, 11, 0, 0, 0)
	totals(0, 0)
	apply(base.Add(time.Second), 11, 1, 100, 200)
	totals(100, 200)
	apply(base.Add(time.Second), 11, 1, 100, 200)
	totals(100, 200) // Cached heartbeat is not counted twice.
	apply(base, 11, 0, 9999, 9999)
	totals(100, 200) // Stale sample is ignored.
	apply(base.Add(2*time.Second), 11, 2, 90, 200)
	totals(100, 200) // A session's counters never decrease: an older report.
	var sampled int64
	var received time.Time
	var history int
	if err := f.p.QueryRow(ctx, `SELECT (probe->>'sampled_at')::bigint,probe_received_at,
 (SELECT count(*) FROM node_probe_history WHERE node_id=$1) FROM nodes WHERE id=$1`, node).Scan(&sampled, &received, &history); err != nil {
		t.Fatal(err)
	}
	last := base.Add(time.Second).Truncate(time.Microsecond)
	if sampled != last.Unix() || !received.Equal(last) || history != 2 {
		t.Fatalf("stale report changed probe: sampled=%d received=%v history=%d, want %v and 2 samples", sampled, received, history, last)
	}
	apply(base.Add(3*time.Second), 11, 3, 110, 230)
	totals(110, 230)
	apply(base.Add(4*time.Second), 22, 1, 30, 40)
	totals(140, 270) // The Agent restarted: the new session counts from zero.
	apply(base.Add(3*time.Second), 11, 3, 115, 240)
	totals(145, 280) // A late report of the previous session adds only its growth.
	apply(base.Add(5*time.Second), 22, 2, 40, 60)
	totals(155, 300)
	// A server keeps the counters of a bounded number of sessions.
	for i := range int64(10) {
		apply(base.Add(time.Duration(6+i)*time.Second), 100+i, 0, 0, 0)
	}
	totals(155, 300)
	var sessions int
	if err := f.p.QueryRow(ctx, "SELECT count(*) FROM node_traffic_counters WHERE node_id=$1", node).Scan(&sessions); err != nil || sessions != forwardedSessions {
		t.Fatal("session counters were not bounded", sessions, err)
	}
	// A new controller object reads durable counters, rather than starting over.
	f.s = New(f.p)
	for i := 16; i < 150; i++ {
		apply(base.Add(time.Duration(i)*time.Second), 777, int64(i-16), 0, 0)
	}
	totals(155, 300)
	var count int
	if err := f.p.QueryRow(ctx, "SELECT count(*) FROM node_probe_history WHERE node_id=$1", node).Scan(&count); err != nil || count != 120 {
		t.Fatal("history was not bounded", count, err)
	}
	path := fmt.Sprintf("node-status/%d/history", node)
	securityStatus(t, f.request(0, path, "GET", nil), 401)
	securityStatus(t, f.request(f.other, path, "GET", nil), 404)
	w := f.request(f.user, path, "GET", nil)
	securityStatus(t, w, 200)
	var points []probeHistoryPoint
	if json.Unmarshal(w.Body.Bytes(), &points) != nil || len(points) != 120 || points[0].CPU == nil || *points[0].CPU != 25 {
		t.Fatal("chart history unreadable")
	}
	if points[0].DiskRead == nil || *points[0].DiskRead != 2e6 || points[0].DiskWrite == nil || *points[0].DiskWrite != 3e6 {
		t.Fatal("disk read/write history missing")
	}
	if _, err := f.p.Exec(ctx, "UPDATE node_probe_history SET disk_read_bytes_per_second=NULL,disk_write_bytes_per_second=NULL WHERE node_id=$1 AND reported_at=(SELECT min(reported_at) FROM node_probe_history WHERE node_id=$1)", node); err != nil {
		t.Fatal(err)
	}
	w = f.request(f.user, path, "GET", nil)
	securityStatus(t, w, 200)
	if json.Unmarshal(w.Body.Bytes(), &points) != nil || points[0].DiskRead != nil || points[0].DiskWrite != nil || points[len(points)-1].DiskRead == nil {
		t.Fatal("missing legacy I/O samples were turned into zeroes")
	}
	if _, err := f.p.Exec(ctx, "UPDATE nodes SET last_seen=now() WHERE id=$1", node); err != nil {
		t.Fatal(err)
	}
	w = f.request(f.user, "node-status", "GET", nil)
	securityStatus(t, w, 200)
	if !strings.Contains(w.Body.String(), "traffic_30d_tx_bytes") || !strings.Contains(w.Body.String(), "uptime_seconds") || !strings.Contains(w.Body.String(), "forwarded_download_mbps") {
		t.Fatal("new probe fields missing")
	}
	for _, value := range []string{"203.0.113.91", "boot-b", "network_counters", "eth1", "public_address", "token_hash", "forwarded_epoch", "forwarded_seconds", "forwarded_upload_bytes"} {
		if strings.Contains(w.Body.String(), value) {
			t.Fatal("private probe data leaked", value)
		}
	}
	var preceding int
	if err := f.p.QueryRow(ctx, "SELECT count(*) FROM nodes WHERE id<$1", node).Scan(&preceding); err != nil {
		t.Fatal(err)
	}
	text, _, err := f.s.telegramNodes(ctx, preceding/2)
	if err != nil || !strings.Contains(text, "今日转发") || !strings.Contains(text, "首次上线") || !strings.Contains(text, "主磁盘 I/O") {
		t.Fatal("Telegram node details missing", err)
	}
	if _, err := f.p.Exec(ctx, "DELETE FROM user_node_groups WHERE user_id=$1 AND group_id=$2", f.user, group); err != nil {
		t.Fatal(err)
	}
	securityStatus(t, f.request(f.user, path, "GET", nil), 404)
	// A disconnected server can return with a delta spanning more than the
	// daily retention period. Keep every byte even as old daily rows expire.
	afterGap := base.Add(45 * 24 * time.Hour)
	apply(afterGap, 777, 45*86400, 40000, 50000)
	apply(afterGap, 777, 45*86400, 40000, 50000)
	var total, recent int64
	if err := f.p.QueryRow(ctx, `SELECT t.total_bytes,
 (SELECT sum(d.rx_bytes+d.tx_bytes) FROM node_probe_traffic_daily d WHERE d.node_id=t.server_id)
 FROM node_probe_traffic_totals t WHERE t.owner_id=$1 AND t.server_id=$1`, node).Scan(&total, &recent); err != nil || total != 155+300+40000+50000 || recent <= 0 || recent >= total {
		t.Fatalf("after a 45-day gap got lifetime=%d recent=%d; %v", total, recent, err)
	}
}

// Clock steps on either side neither stop a session's samples nor make its
// traffic count twice.
func TestForwardedTrafficSurvivesClockSteps(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := context.Background()
	var node int64
	if err := f.p.QueryRow(ctx, "INSERT INTO nodes(name,token_hash) VALUES($1,$2) RETURNING id", Secret(), Secret()).Scan(&node); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.p.Exec(ctx, "DELETE FROM nodes WHERE id=$1", node) })
	// apply delivers a sample taken at sampled by the Agent's clock and
	// received at now by the panel's.
	apply := func(sampled, now time.Time, epoch, seconds, upload, download int64) {
		t.Helper()
		p := &pb.Probe{SampledAt: sampled.Unix(), CpuReady: true, CpuPercent: 10,
			ForwardedReady: true, ForwardedEpoch: epoch, ForwardedSeconds: seconds, ForwardedUploadBytes: upload, ForwardedDownloadBytes: download}
		tr, err := f.p.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tr.Rollback(ctx)
		if err = acceptProbe(ctx, tr, node, p, now); err != nil {
			t.Fatal(err)
		}
		if err = tr.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(what string, upload, download int64, received time.Time) {
		t.Helper()
		var up, down int64
		var at time.Time
		if err := f.p.QueryRow(ctx, `SELECT COALESCE(sum(d.tx_bytes),0)::bigint,COALESCE(sum(d.rx_bytes),0)::bigint,n.probe_received_at
 FROM nodes n LEFT JOIN node_probe_traffic_daily d ON d.node_id=n.id WHERE n.id=$1 GROUP BY n.probe_received_at`, node).Scan(&up, &down, &at); err != nil {
			t.Fatal(err)
		}
		if up != upload || down != download || !at.Equal(received.Truncate(time.Microsecond)) {
			t.Fatalf("%s: upload %d download %d received %v; want %d, %d and %v", what, up, down, at, upload, download, received)
		}
	}
	base := time.Now().Add(-time.Hour)
	apply(base, base, 1, 10, 100, 200)
	expect("first session", 100, 200, base)
	// The Agent's clock steps back an hour: the session's later samples count.
	apply(base.Add(-time.Hour+5*time.Second), base.Add(5*time.Second), 1, 15, 150, 260)
	expect("after the Agent's clock stepped back", 150, 260, base.Add(5*time.Second))
	apply(base.Add(-time.Hour+5*time.Second), base.Add(6*time.Second), 1, 15, 150, 260)
	expect("repeated sample", 150, 260, base.Add(5*time.Second))
	apply(base.Add(-2*time.Hour), base.Add(7*time.Second), 1, 12, 140, 250)
	expect("older sample of the session", 150, 260, base.Add(5*time.Second))
	apply(base.Add(time.Minute), base.Add(8*time.Second), 1, 12, 150, 260)
	expect("older session age despite newer wall time", 150, 260, base.Add(5*time.Second))
	// Newer sessions fill the retained set, then the panel's clock steps back
	// as another session starts: its counters must survive pruning.
	for i := range int64(forwardedSessions) {
		at := base.Add(time.Minute + time.Duration(i)*time.Second)
		apply(at, at, 100+i, 0, 0, 0)
	}
	behind := base.Add(30 * time.Second)
	apply(base.Add(2*time.Minute), behind, 500, 1, 10, 20)
	expect("session started while the panel's clock was behind", 160, 280, behind)
	apply(base.Add(2*time.Minute+5*time.Second), behind.Add(5*time.Second), 500, 6, 10, 20)
	expect("that session's next sample", 160, 280, behind.Add(5*time.Second))
	var kept bool
	if err := f.p.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM node_traffic_counters WHERE node_id=$1 AND epoch=500)", node).Scan(&kept); err != nil || !kept {
		t.Fatal("the reporting session was pruned", err)
	}
}

// Two Agents wrongly sharing one server's credential take turns reporting.
// Both their bytes count, but the hourly chart measures each moment once.
func TestSharedCredentialSessionsObserveTimeOnce(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := context.Background()
	var node int64
	if err := f.p.QueryRow(ctx, "INSERT INTO nodes(name,token_hash) VALUES($1,$2) RETURNING id", Secret(), Secret()).Scan(&node); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.p.Exec(ctx, "DELETE FROM nodes WHERE id=$1", node) })
	hour := time.Now().Truncate(time.Hour).Add(-3 * time.Hour)
	apply := func(minutes int, epoch, upload, download int64) {
		t.Helper()
		now := hour.Add(time.Duration(minutes) * time.Minute)
		// Both Agents started on the hour.
		p := &pb.Probe{SampledAt: now.Unix(), ForwardedReady: true, ForwardedEpoch: epoch, ForwardedSeconds: int64(minutes * 60),
			ForwardedUploadBytes: upload, ForwardedDownloadBytes: download}
		tr, err := f.p.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tr.Rollback(ctx)
		if err = acceptProbe(ctx, tr, node, p, now); err != nil {
			t.Fatal(err)
		}
		if err = tr.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(what string, minutes int, upload, download int64) {
		t.Helper()
		var up, down, observed int64
		if err := f.p.QueryRow(ctx, "SELECT tx_bytes,rx_bytes,observed_ns FROM node_probe_traffic_hourly WHERE node_id=$1 AND bucket_at=$2", node, hour).Scan(&up, &down, &observed); err != nil {
			t.Fatal(what, err)
		}
		if up != upload || down != download || observed != int64(time.Duration(minutes)*time.Minute) {
			t.Fatalf("%s: upload %d download %d observed %v; want %d, %d and %d min", what, up, down, time.Duration(observed), upload, download, minutes)
		}
	}
	apply(5, 1, 100, 1000)
	expect("first Agent", 5, 100, 1000)
	apply(10, 1, 200, 2000)
	expect("first Agent again", 10, 200, 2000)
	// The second Agent's first report covers the whole hour so far.
	apply(12, 2, 50, 500)
	expect("second Agent takes over", 12, 250, 2500)
	apply(15, 1, 260, 2600)
	expect("first Agent returns", 15, 310, 3100)
	apply(20, 2, 70, 700)
	expect("second Agent returns", 20, 330, 3300)
}

func TestProbeFirstConnectionIsStable(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := context.Background()
	var node int64
	if err := f.p.QueryRow(ctx, "INSERT INTO nodes(name,token_hash) VALUES($1,$2) RETURNING id", Secret(), Secret()).Scan(&node); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.p.Exec(ctx, "DELETE FROM nodes WHERE id=$1", node) })
	stream := &StreamServer{Server: f.s}
	instance := Secret()
	var first, timeAgain time.Time
	for i, target := range []*time.Time{&first, &timeAgain} {
		if _, err := stream.exchange(ctx, f.p, node, &pb.AgentMessage{InstanceId: instance, ProtocolVersion: pb.CurrentVersion, AppliedRevision: int64(i)}); err != nil {
			t.Fatal(err)
		}
		if err := f.p.QueryRow(ctx, "SELECT first_connected_at FROM nodes WHERE id=$1", node).Scan(target); err != nil {
			t.Fatal(err)
		}
	}
	if first.IsZero() || !first.Equal(timeAgain) {
		t.Fatal("first connection was overwritten")
	}
}

func TestProbeTrafficCalendarWindow(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := context.Background()
	var node int64
	if err := f.p.QueryRow(ctx, "INSERT INTO nodes(name,token_hash) VALUES($1,$2) RETURNING id", Secret(), Secret()).Scan(&node); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.p.Exec(ctx, "DELETE FROM nodes WHERE id=$1", node) })
	testAuthorize(t, f.p, f.user, node)
	for _, d := range []struct {
		age    int
		rx, tx int64
	}{{0, 20, 30}, {1, 40, 50}, {29, 60, 70}, {30, 1000, 1000}} {
		if _, err := f.p.Exec(ctx, "INSERT INTO node_probe_traffic_daily(node_id,day,rx_bytes,tx_bytes) VALUES($1,(now() AT TIME ZONE 'Asia/Shanghai')::date-$2::integer,$3,$4)", node, d.age, d.rx, d.tx); err != nil {
			t.Fatal(err)
		}
	}
	w := f.request(f.user, "node-status", "GET", nil)
	securityStatus(t, w, 200)
	var nodes []struct {
		TodayRX int64 `json:"traffic_today_rx_bytes"`
		TodayTX int64 `json:"traffic_today_tx_bytes"`
		MonthRX int64 `json:"traffic_30d_rx_bytes"`
		MonthTX int64 `json:"traffic_30d_tx_bytes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &nodes); err != nil || len(nodes) != 1 {
		t.Fatal("node traffic not readable", err)
	}
	if n := nodes[0]; n.TodayRX != 20 || n.TodayTX != 30 || n.MonthRX != 120 || n.MonthTX != 150 {
		t.Fatal("today or thirty-day boundary incorrect", n)
	}
}
