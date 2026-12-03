package control

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

func TestDashboardRateSplitsPreserveBytesAndBoundStorage(t *testing.T) {
	end := time.Date(2026, 11, 10, 0, 0, 5, 0, probeLocation)
	for _, resolution := range [...]trafficResolution{hourlyTraffic, minuteTraffic} {
		parts := resolution.split(end.Add(-10*time.Second), end, 101, 203)
		if len(parts) != 2 || parts[0].RX != 50 || parts[1].RX != 51 || parts[0].TX != 101 || parts[1].TX != 102 || parts[0].ObservedNS != int64(5*time.Second) {
			t.Fatal(parts)
		}
		parts = resolution.split(end.Add(-time.Second), end, math.MaxInt64, math.MaxInt64)
		if len(parts) != 1 || parts[0].RX != math.MaxInt64 {
			t.Fatal("large counters overflowed", parts)
		}
		parts = resolution.split(end.Add(-40*24*time.Hour), end, 10000000, 20000000)
		if len(parts) != resolution.retain || !parts[0].At.Equal(resolution.oldest(end)) {
			t.Fatal("unexpected retention", resolution, len(parts))
		}
		for _, p := range parts {
			if p.RX < 0 || p.TX < 0 || p.ObservedNS <= 0 || p.ObservedNS > int64(resolution.width) {
				t.Fatal("invalid bucket", p)
			}
		}
		if len(resolution.split(end, end, 1, 1)) != 0 {
			t.Fatal("zero duration manufactured a rate")
		}
	}
}

func TestNodeAvailabilityAcrossServers(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := t.Context()
	dashboard := func() dashboardStats {
		t.Helper()
		w := f.request(f.admin, "admin/dashboard", "GET", nil)
		securityStatus(t, w, 200)
		var d dashboardResponse
		if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		return d.Stats
	}
	baseline := dashboard()
	add := func(parent any, enabled, online bool, connections, cpu int) int64 {
		t.Helper()
		var id int64
		err := f.p.QueryRow(ctx, `INSERT INTO nodes(name,token_hash,parent_node_id,enabled,last_seen,active_connections,probe,probe_received_at)
		 VALUES($1,$2,$3,$4,CASE WHEN $5 THEN now() ELSE now()-interval '1 day' END,$6,
		 jsonb_build_object('cpu_ready',true,'cpu_percent',$7::int),now()) RETURNING id`, Secret(), Secret(), parent, enabled, online, connections, cpu).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", id) })
		return id
	}
	root := add(nil, true, false, 4, 10)
	child := add(root, true, true, 5, 80)
	add(root, false, true, 11, 50)
	disabled := add(nil, false, false, 12, 60)
	other := add(disabled, true, true, 13, 70)
	d := dashboard()
	if d.Nodes != baseline.Nodes+2 || d.EnabledNodes != baseline.EnabledNodes+1 || d.OnlineNodes != baseline.OnlineNodes+1 ||
		d.OfflineNodes != baseline.OfflineNodes || d.Connections != baseline.Connections+5 {
		t.Fatalf("wrong dashboard membership counts before=%+v after=%+v", baseline, d)
	}
	testAuthorize(t, f.p, f.user, root)
	type userNode struct {
		ID           int64
		Online       bool
		ProbeServer  int64 `json:"probe_server_id"`
		ServerNumber int   `json:"server_number"`
		ServerCount  int   `json:"server_count"`
		Metrics      *pb.Probe
	}
	status := func() userNode {
		t.Helper()
		w := f.request(f.user, "node-status", "GET", nil)
		securityStatus(t, w, 200)
		var list []userNode
		if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].ID != root {
			t.Fatal("wrong public node list", list, err)
		}
		return list[0]
	}
	n := status()
	if !n.Online || n.ProbeServer != child || n.ServerNumber != 2 || n.ServerCount != 3 || n.Metrics.GetCpuPercent() != 80 {
		t.Fatalf("public card did not sample the live server: %+v", n)
	}
	_, err := f.p.Exec(ctx, "INSERT INTO node_probe_history(node_id,reported_at,cpu_percent) VALUES($1,now(),80)", child)
	if err != nil {
		t.Fatal(err)
	}
	history := func(actor, id int64, code int) string {
		t.Helper()
		w := f.request(actor, fmt.Sprintf("node-status/%d/history", id), "GET", nil)
		securityStatus(t, w, code)
		return w.Body.String()
	}
	if !strings.Contains(history(f.user, n.ProbeServer, 200), `"cpu":80`) {
		t.Fatal("public graph did not select sampled server history")
	}
	history(f.other, child, 404)
	history(f.user, other, 404)
	if _, err = f.p.Exec(ctx, "UPDATE nodes SET last_seen=now() WHERE id=$1", root); err != nil {
		t.Fatal(err)
	}
	if n = status(); !n.Online || n.ProbeServer != root || n.Metrics.GetCpuPercent() != 10 {
		t.Fatalf("primary server did not resume reporting: %+v", n)
	}
	if _, err = f.p.Exec(ctx, "UPDATE nodes SET enabled=false WHERE id=$1", root); err != nil {
		t.Fatal(err)
	}
	if n = status(); n.Online || n.Metrics != nil {
		t.Fatal("disabled node appeared available through a member")
	}
}

func TestAdminDashboardAuthorizationMoneyAndDurableTraffic(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := context.Background()
	now := time.Now()
	local := now.In(probeLocation)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, probeLocation)
	securityStatus(t, f.request(0, "admin/dashboard", "GET", nil), 401)
	securityStatus(t, f.request(f.user, "admin/dashboard", "GET", nil), 403)
	securityStatus(t, f.request(f.admin, "admin/dashboard?range=bad", "GET", nil), 400)
	var baselineMoney, baselineCount int64
	if err := f.p.QueryRow(ctx, "SELECT COALESCE(sum(amount_cents),0)::bigint,count(*) FROM shop_orders WHERE kind='recharge' AND status='paid' AND paid_at>=$1 AND paid_at<=$2", day, now).Scan(&baselineMoney, &baselineCount); err != nil {
		t.Fatal(err)
	}
	initialResponse := f.request(f.admin, "admin/dashboard", "GET", nil)
	securityStatus(t, initialResponse, 200)
	var initial dashboardResponse
	if err := json.Unmarshal(initialResponse.Body.Bytes(), &initial); err != nil {
		t.Fatal(err)
	}
	if initial.Stats.RechargeCents != baselineMoney || initial.Stats.RechargeOrders != baselineCount {
		t.Fatal("empty recharge aggregates became a maximum value", initial.Stats)
	}
	if initial.Stats.OnlineNodes == 0 && initial.Stats.Connections != 0 {
		t.Fatal("empty connection aggregate became a maximum value")
	}
	if !initial.Stats.TrafficReady && (initial.Stats.TodayRX != 0 || initial.Stats.TodayTX != 0) {
		t.Fatal("unmeasured traffic became a maximum value")
	}
	for _, o := range []struct {
		kind, status string
		amount       int64
		created      time.Time
		paid         any
	}{
		{"recharge", "paid", 10000, day.Add(-time.Hour), day.Add(now.Sub(day) / 2)},
		{"recharge", "paid", 2500, day.Add(now.Sub(day) / 3), day.Add(now.Sub(day) / 2)},
		{"recharge", "pending", 70000, now, nil},
		{"purchase", "paid", 90000, now, now},
		{"rebate", "paid", 1000, now, now},
		{"recharge", "paid", 3000, day.Add(-2 * time.Hour), day.Add(-time.Hour)},
	} {
		if _, err := f.p.Exec(ctx, "INSERT INTO shop_orders(order_no,user_id,kind,status,amount_cents,request_key,created_at,paid_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8)", Secret(), f.user, o.kind, o.status, o.amount, Secret(), o.created, o.paid); err != nil {
			t.Fatal(err)
		}
	}
	var node, disabled int64
	key := Secret()
	if err := f.p.QueryRow(ctx, "INSERT INTO nodes(name,token_hash,token,last_seen,active_connections) VALUES('dashboard-live',$1,$2,now(),7) RETURNING id", Hash(key), key).Scan(&node); err != nil {
		t.Fatal(err)
	}
	if err := f.p.QueryRow(ctx, "INSERT INTO nodes(name,token_hash,enabled,active_connections) VALUES('dashboard-disabled',$1,false,999) RETURNING id", Secret()).Scan(&disabled); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.p.Exec(ctx, "DELETE FROM nodes WHERE id=ANY($1)", []int64{node, disabled}) })
	p := &pb.Probe{SampledAt: now.Add(-5 * time.Second).Unix(), BootId: "fixture-dashboard-private-boot", NetworkCountersReady: true, NetworkCounters: []*pb.InterfaceTraffic{{Name: "fixture-private-interface", RxBytes: 1000, TxBytes: 2000}}, CpuReady: true, CpuPercent: 12, MemoryReady: true, MemoryUsed: 40, MemoryTotal: 100,
		ForwardedReady: true, ForwardedEpoch: 5}
	apply := func(at time.Time) {
		t.Helper()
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
	apply(now.Add(-5 * time.Second))
	p.SampledAt = now.Unix()
	// Interface counters are ignored; the forwarded payload is counted.
	p.NetworkCounters[0].RxBytes += 7000000
	p.NetworkCounters[0].TxBytes += 9000000
	p.ForwardedSeconds = 5
	p.ForwardedDownloadBytes += 1000000
	p.ForwardedUploadBytes += 2000000
	apply(now)
	f.s.panelProbe.Store(p)
	get := func(period string) dashboardResponse {
		t.Helper()
		w := f.request(f.admin, "admin/dashboard?range="+period, "GET", nil)
		securityStatus(t, w, 200)
		for _, secret := range []string{key, p.BootId, "fixture-private-interface", "token_hash", "private_key", "network_counters"} {
			if strings.Contains(w.Body.String(), secret) {
				t.Fatal("dashboard exposed private node material", secret)
			}
		}
		var d dashboardResponse
		if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := get("24h")
	if d.Stats.RechargeCents != baselineMoney+12500 || d.Stats.RechargeOrders != baselineCount+2 {
		t.Fatal("recharges double counted purchases, pending orders or wrong day", d.Stats)
	}
	if len(d.Nodes) > 5 || len(d.Orders) > 4 || !d.Stats.TrafficReady || len(d.Traffic) == 0 || len(d.Traffic) > 24 {
		t.Fatal("unbounded or missing dashboard data", d)
	}
	if d.Host == nil || d.Host.BootId != "" || len(d.Host.NetworkCounters) != 0 {
		t.Fatal("host metrics missing or private")
	}
	for _, v := range d.Nodes {
		if (!v.Online && v.Metrics != nil) || len(v.History) > 24 {
			t.Fatal("stale node shown as measured or unbounded history")
		}
	}
	var rx, txBytes, observed int64
	if err := f.p.QueryRow(ctx, "SELECT sum(rx_bytes)::bigint,sum(tx_bytes)::bigint,sum(observed_ns)::bigint FROM node_probe_traffic_hourly WHERE node_id=$1", node).Scan(&rx, &txBytes, &observed); err != nil || rx != 1000000 || txBytes != 2000000 || observed != int64(5*time.Second) {
		t.Fatal("hourly traffic disagrees with real counters", rx, txBytes, observed, err)
	}
	f.s = New(f.p)
	f.h = f.s.Handler(http.NotFoundHandler())
	if len(get("24h").Traffic) != len(d.Traffic) {
		t.Fatal("restart lost durable hourly data")
	}
	for _, period := range []string{"7d", "30d"} {
		d = get(period)
		if d.Unit != "bytes" || len(d.Traffic) > 30 || len(d.Traffic) == 0 {
			t.Fatal("daily history missing", period, d)
		}
	}
	// A measured idle period remains zero, instead of a missing sample.
	p.SampledAt = now.Add(time.Second).Unix()
	apply(now.Add(time.Second))
	if err := f.p.QueryRow(ctx, "SELECT sum(observed_ns)::bigint FROM node_probe_traffic_hourly WHERE node_id=$1", node).Scan(&observed); err != nil || observed != int64(6*time.Second) {
		t.Fatal("idle samples lost coverage", observed, err)
	}
	// Stale probe replay cannot duplicate either bytes or duration.
	apply(now.Add(time.Second))
	if err := f.p.QueryRow(ctx, "SELECT sum(observed_ns)::bigint FROM node_probe_traffic_hourly WHERE node_id=$1", node).Scan(&observed); err != nil || observed != int64(6*time.Second) {
		t.Fatal("probe replay duplicated hourly coverage", observed, err)
	}
}

func TestDashboardHourlyAndDailyBuckets(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := t.Context()
	get := func(period string) dashboardResponse {
		t.Helper()
		w := f.request(f.admin, "admin/dashboard?range="+period, "GET", nil)
		securityStatus(t, w, 200)
		var d dashboardResponse
		if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	before := map[string]map[int64]dashboardTrafficPoint{}
	for _, period := range []string{"24h", "7d", "30d"} {
		before[period] = map[int64]dashboardTrafficPoint{}
		for _, p := range get(period).Traffic {
			before[period][p.At] = p
		}
	}
	hour := time.Now().Truncate(time.Hour)
	today := hour.In(probeLocation).Format("2006-01-02")
	// Seed both sides of each window. The two servers observed different
	// portions of each hour, so the API must sum their duration-weighted rates.
	for i := 1; i <= 2; i++ {
		var id int64
		if err := f.p.QueryRow(ctx, "INSERT INTO nodes(name,token_hash) VALUES($1,$2) RETURNING id", Secret(), Secret()).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", id) })
		_, err := f.p.Exec(ctx, `INSERT INTO node_probe_traffic_hourly(node_id,bucket_at,rx_bytes,tx_bytes,observed_ns)
 SELECT $1, $2::timestamptz + h*interval '1 hour', 7500000, 15000000, $3 FROM generate_series(-24,1) h`,
			id, hour, int64(i)*int64(60*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.p.Exec(ctx, `INSERT INTO node_probe_traffic_daily(node_id,day,rx_bytes,tx_bytes)
 SELECT $1, $2::date + d, 100, 200 FROM generate_series(-30,1) d`, id, today); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		period, unit string
		count        int
		step         time.Duration
		rx, tx       float64
	}{
		{"24h", "mbps", 24, time.Hour, 1.5, 3},
		{"7d", "bytes", 7, 24 * time.Hour, 200, 400},
		{"30d", "bytes", 30, 24 * time.Hour, 200, 400},
	} {
		d := get(tc.period)
		if d.Unit != tc.unit || len(d.Traffic) != tc.count {
			t.Fatalf("%s: got %d buckets in %s", tc.period, len(d.Traffic), d.Unit)
		}
		end := d.Generated.Truncate(time.Hour)
		if tc.unit == "bytes" {
			local := d.Generated.In(probeLocation)
			end = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, probeLocation)
		}
		start := end.Add(-time.Duration(tc.count-1) * tc.step)
		for i, p := range d.Traffic {
			at := start.Add(time.Duration(i) * tc.step).Unix()
			wantRX, wantTX := tc.rx, tc.tx
			if prev, ok := before[tc.period][at]; ok {
				wantRX += *prev.RX
				wantTX += *prev.TX
			}
			if p.At != at || p.RX == nil || p.TX == nil || math.Abs(*p.RX-wantRX) > 1e-6 || math.Abs(*p.TX-wantTX) > 1e-6 {
				t.Fatalf("%s: incorrect timestamp or network aggregate at %d", tc.period, at)
			}
		}
	}
}

func TestDashboardMinuteForwardedTraffic(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := t.Context()
	base := time.Now().Truncate(time.Minute).Add(-10 * time.Minute)
	node := func() int64 {
		t.Helper()
		var id int64
		if err := f.p.QueryRow(ctx, "INSERT INTO nodes(name,token_hash,probe_interval_seconds) VALUES($1,$2,5) RETURNING id", Secret(), Secret()).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", id) })
		return id
	}
	report := func(id int64, at time.Time, epoch, age, up, down int64) {
		t.Helper()
		tr, err := f.p.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tr.Rollback(ctx)
		p := &pb.Probe{SampledAt: at.Unix(), ForwardedReady: true, ForwardedEpoch: epoch,
			ForwardedSeconds: age, ForwardedUploadBytes: up, ForwardedDownloadBytes: down}
		if err = acceptProbe(ctx, tr, id, p, at); err != nil {
			t.Fatal(err)
		}
		if err = tr.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	a, b := node(), node()
	report(a, base.Add(-3*time.Hour), 1, 5, 100, 200)
	report(a, base, 1, 10805, 1000, 2000)
	report(b, base.Add(time.Second), 2, 7200, 500, 250)
	var n int
	if err := f.p.QueryRow(ctx, "SELECT count(*) FROM node_probe_traffic_minute WHERE node_id IN ($1,$2)", a, b).Scan(&n); err != nil || n != 0 {
		t.Fatal("stale retained minutes or fabricated outage history", n, err)
	}
	var total int64
	if err := f.p.QueryRow(ctx, "SELECT total_bytes::bigint FROM node_probe_traffic_totals WHERE server_id=$1", a).Scan(&total); err != nil || total != 3000 {
		t.Fatal("outage interrupted cumulative accounting", total, err)
	}
	report(a, base.Add(5*time.Second), 1, 10810, 5001000, 10002000)
	report(a, base.Add(5*time.Second), 1, 10810, 5001000, 10002000) // Replay.
	report(a, base.Add(10*time.Second), 3, 10, 1250000, 2500000)    // Overlapping session.
	report(b, base.Add(11*time.Second), 2, 7210, 5000500, 2500250)
	report(b, base.Add(2*time.Minute), 2, 7319, 5000500, 2500250) // Gap.
	report(b, base.Add(2*time.Minute+time.Second), 2, 7320, 5000500, 2500250)
	// A retained bucket older than the dashboard's 60-minute window.
	if _, err := f.p.Exec(ctx, "INSERT INTO node_probe_traffic_minute(node_id,bucket_at,observed_ns) VALUES($1,$2,1)", a, base.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	w := f.request(f.admin, "admin/dashboard?range=1h", "GET", nil)
	securityStatus(t, w, 200)
	var d dashboardResponse
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if d.Range != "1h" || d.Unit != "mbps" || len(d.Traffic) > 60 {
		t.Fatal("unexpected minute response", d.Range, d.Unit, len(d.Traffic))
	}
	end := d.Generated.Truncate(time.Minute)
	points := make(map[int64]dashboardTrafficPoint)
	var last int64
	for _, p := range d.Traffic {
		if p.At%60 != 0 || p.At <= last || p.At < end.Add(-59*time.Minute).Unix() || p.At > end.Unix() {
			t.Fatal("out-of-window or unordered minute", p.At, end)
		}
		last, points[p.At] = p.At, p
	}
	active := points[base.Unix()]
	if active.RX == nil || active.TX == nil || *active.RX != 12 || *active.TX != 9 {
		t.Fatal("expected sum of server rates using distinct observation times", active)
	}
	if _, ok := points[base.Add(time.Minute).Unix()]; ok {
		t.Fatal("offline minute produced a rate")
	}
	idle := points[base.Add(2*time.Minute).Unix()]
	if idle.RX == nil || idle.TX == nil || *idle.RX != 0 || *idle.TX != 0 {
		t.Fatal("observed idle minute did not return zero", idle)
	}
}

func TestTicketStatusFilterKeepsUserOwnership(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := context.Background()
	for _, v := range []struct {
		user     int64
		status   string
		priority string
	}{{f.user, "waiting_staff", "high"}, {f.user, "closed", "high"}, {f.other, "waiting_staff", "high"}, {f.user, "waiting_staff", "low"}, {f.user, "waiting_staff", "medium"}} {
		if _, err := f.p.Exec(ctx, "INSERT INTO tickets(user_id,title,priority,status) VALUES($1,'fixture filter',$3,$2)", v.user, v.status, v.priority); err != nil {
			t.Fatal(err)
		}
	}
	w := f.request(f.user, "tickets?status=waiting_staff", "GET", nil)
	securityStatus(t, w, 200)
	var result struct {
		Total int64 `json:"total"`
		Items []struct {
			User     int64  `json:"user_id"`
			Status   string `json:"status"`
			Priority string `json:"priority"`
		} `json:"items"`
	}
	json.Unmarshal(w.Body.Bytes(), &result)
	if result.Total != 3 || len(result.Items) != 3 {
		t.Fatal("status filter bypassed owner scope", w.Body.String())
	}
	for _, item := range result.Items {
		if item.User != f.user || item.Status != "waiting_staff" {
			t.Fatal("status filter exposed another user's ticket")
		}
	}
	for _, priority := range []string{"high", "medium", "low"} {
		w = f.request(f.user, "tickets?status=waiting_staff&priority="+priority, "GET", nil)
		securityStatus(t, w, 200)
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Total != 1 || len(result.Items) != 1 || result.Items[0].User != f.user || result.Items[0].Status != "waiting_staff" || result.Items[0].Priority != priority {
			t.Fatal("priority filter bypassed owner or status scope", w.Body.String())
		}
	}
	w = f.request(f.admin, "admin/dashboard", "GET", nil)
	securityStatus(t, w, 200)
	var summary dashboardResponse
	if err := json.Unmarshal(w.Body.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Stats.WaitingTickets != summary.Stats.HighTickets+summary.Stats.MediumTickets+summary.Stats.LowTickets || summary.Stats.HighTickets < 2 || summary.Stats.MediumTickets < 1 || summary.Stats.LowTickets < 1 {
		t.Fatal("pending ticket counts are inconsistent", summary.Stats)
	}
	securityStatus(t, f.request(f.admin, "admin/tickets?status=bad", "GET", nil), 400)
	securityStatus(t, f.request(f.admin, "admin/tickets?priority=bad", "GET", nil), 400)
}
