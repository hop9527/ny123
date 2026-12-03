package control

import (
	"context"
	"encoding/json"
	"errors"
	"math/bits"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	pb "github.com/nekopass/nekopass/internal/protocol"
	"google.golang.org/protobuf/proto"
)

var probeLocation = time.FixedZone("UTC+8", 8*3600)

// At most thirty daily rows and 120 chart points are retained per node.
const probeNodeColumns = `n.first_connected_at,n.last_seen AS last_report_at,
 COALESCE((n.probe->>'uptime_seconds')::bigint,0) AS uptime_seconds,
 COALESCE((n.probe->>'uptime_ready')::boolean,false) AS uptime_ready,
 COALESCE(pc.ready,false) AS traffic_ready,
 COALESCE(pt.today_rx,0)::bigint AS traffic_today_rx_bytes,COALESCE(pt.today_tx,0)::bigint AS traffic_today_tx_bytes,
 COALESCE(pt.month_rx,0)::bigint AS traffic_30d_rx_bytes,COALESCE(pt.month_tx,0)::bigint AS traffic_30d_tx_bytes`

const probeNodeJoins = ` LEFT JOIN LATERAL (SELECT true AS ready FROM node_traffic_counters WHERE node_id=n.id LIMIT 1) pc ON true
 LEFT JOIN LATERAL (SELECT
 sum(rx_bytes) FILTER(WHERE day=(now() AT TIME ZONE 'Asia/Shanghai')::date) AS today_rx,
 sum(tx_bytes) FILTER(WHERE day=(now() AT TIME ZONE 'Asia/Shanghai')::date) AS today_tx,
 sum(rx_bytes) AS month_rx,sum(tx_bytes) AS month_tx
 FROM node_probe_traffic_daily WHERE node_id=n.id AND day BETWEEN (now() AT TIME ZONE 'Asia/Shanghai')::date-29 AND (now() AT TIME ZONE 'Asia/Shanghai')::date) pt ON true `

type probeCounter struct {
	RX int64 `json:"rx"`
	TX int64 `json:"tx"`
}
type probeTrafficDay struct {
	Day    time.Time
	RX, TX int64
}

// Split samples spanning midnight proportionally while preserving exact totals.
// Ordinary intervals are seconds; a disconnected controller can span days.
func splitProbeTraffic(start, end time.Time, rx, tx int64) []probeTrafficDay {
	if !end.After(start) {
		start = end.Add(-time.Nanosecond)
	}
	total := end.Sub(start)
	first := start.In(probeLocation)
	day := time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, probeLocation)
	last := end.In(probeLocation)
	cutoff := time.Date(last.Year(), last.Month(), last.Day(), 0, 0, 0, 0, probeLocation).AddDate(0, 0, -29)
	if day.Before(cutoff) {
		day = cutoff
	}
	result := []probeTrafficDay{}
	proportion := func(n int64, d time.Duration) int64 {
		if d <= 0 {
			return 0
		}
		if d >= total {
			return n
		}
		hi, lo := bits.Mul64(uint64(n), uint64(d))
		value, _ := bits.Div64(hi, lo, uint64(total))
		return int64(value)
	}
	for day.Before(end) {
		next := day.AddDate(0, 0, 1)
		left, right := maxTime(day, start), minTime(next, end)
		if right.After(left) {
			// Subtract cumulative allocations so no rounding remainder is lost.
			r := proportion(rx, right.Sub(start)) - proportion(rx, left.Sub(start))
			w := proportion(tx, right.Sub(start)) - proportion(tx, left.Sub(start))
			result = append(result, probeTrafficDay{day, r, w})
		}
		day = next
	}
	return result
}
func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func probeFreshness(interval int) time.Duration {
	return time.Duration(max(20, 2*interval)) * time.Second
}

func acceptProbe(ctx context.Context, tx pgx.Tx, node int64, p *pb.Probe, now time.Time) error {
	// PostgreSQL timestamps retain microseconds. Use that same precision on
	// both ends of the durable interval so repeated samples cannot add drift.
	now = now.Truncate(time.Microsecond)
	var previous []byte
	var owner int64
	var interval int
	if err := tx.QueryRow(ctx, "SELECT probe,COALESCE(parent_node_id,id),probe_interval_seconds FROM nodes WHERE id=$1 FOR UPDATE", node).Scan(&previous, &owner, &interval); err != nil {
		return err
	}
	p = proto.Clone(p).(*pb.Probe)
	cleanProbeForwarding(p)
	var old pb.Probe
	_ = json.Unmarshal(previous, &old)
	// Every report repeats the latest sample until the next one is taken. A
	// sample is new when it was taken later, or later in the same counting
	// session (forwarded_seconds is measured on a monotonic clock, so this
	// holds when the Agent's wall clock steps back), or by another session
	// even with its clock behind, as after an Agent restarts.
	sameSession := p.ForwardedReady && old.ForwardedReady && p.ForwardedEpoch == old.ForwardedEpoch
	if p.SampledAt <= old.SampledAt && (!p.ForwardedReady || sameSession && p.ForwardedSeconds <= old.ForwardedSeconds) {
		return nil
	}
	if p.ForwardedReady {
		if err := countForwarded(ctx, tx, node, owner, p, now, probeFreshness(interval)); err != nil {
			return err
		}
	}
	public := proto.Clone(p).(*pb.Probe)
	public.BootId = ""
	public.NetworkCounters = nil
	public.NetworkCountersReady = false
	// The session and its age stay to recognise the session's next sample.
	public.ForwardedUploadBytes, public.ForwardedDownloadBytes = 0, 0
	cleanProbeSystem(public)
	data, err := json.Marshal(public)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "UPDATE nodes SET probe=$2,probe_received_at=$3 WHERE id=$1", node, data, now); err != nil {
		return err
	}
	var cpu, memory, disk, diskRead, diskWrite *float64
	if p.CpuReady {
		v := p.CpuPercent
		cpu = &v
	}
	if p.MemoryReady && p.MemoryTotal > 0 {
		v := 100 * float64(p.MemoryUsed) / float64(p.MemoryTotal)
		memory = &v
	}
	if p.DiskReady && p.DiskTotal > 0 {
		v := 100 * float64(p.DiskUsed) / float64(p.DiskTotal)
		disk = &v
	}
	if p.DiskIoReady {
		diskRead, diskWrite = &p.DiskReadBytesPerSecond, &p.DiskWriteBytesPerSecond
	}
	if _, err = tx.Exec(ctx, "INSERT INTO node_probe_history(node_id,reported_at,cpu_percent,memory_percent,disk_percent,disk_read_bytes_per_second,disk_write_bytes_per_second) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING", node, now, cpu, memory, disk, diskRead, diskWrite); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM node_probe_history WHERE node_id=$1 AND (reported_at<$2 OR reported_at<(SELECT reported_at FROM node_probe_history WHERE node_id=$1 ORDER BY reported_at DESC OFFSET 119 LIMIT 1))`, node, now.Add(-10*time.Minute)); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "DELETE FROM node_probe_traffic_daily WHERE node_id=$1 AND day<$2::date", node, now.In(probeLocation).AddDate(0, 0, -29).Format("2006-01-02"))
	if err != nil {
		return err
	}
	for _, resolution := range [...]trafficResolution{hourlyTraffic, minuteTraffic} {
		if _, err = tx.Exec(ctx, "DELETE FROM "+resolution.table+" WHERE node_id=$1 AND bucket_at<$2", node, resolution.oldest(now)); err != nil {
			return err
		}
	}
	return nil
}

// forwardedSessions is how many counting sessions of a server keep their
// last counters. A report from a session no longer kept would count all its
// traffic again, so this covers Agents that restart often, or two Agents
// wrongly sharing one server's credential, with room to spare.
const forwardedSessions = 8

// countForwarded adds the traffic a server forwarded since its counting
// session last reported to the server's traffic history and lifetime total.
// Upload is stored as tx_bytes and download as rx_bytes: the columns keep the
// direction the pages show as ↑ and ↓.
func countForwarded(ctx context.Context, tx pgx.Tx, node, owner int64, p *pb.Probe, now time.Time, maxMinuteGap time.Duration) error {
	var upload, download int64
	var start time.Time
	err := tx.QueryRow(ctx, "SELECT upload_bytes,download_bytes,received_at FROM node_traffic_counters WHERE node_id=$1 AND epoch=$2", node, p.ForwardedEpoch).Scan(&upload, &download, &start)
	fresh := errors.Is(err, pgx.ErrNoRows)
	switch {
	case fresh:
		// A new session counted from zero, starting when it says it did.
		upload, download = 0, 0
		start = now.Add(-time.Duration(min(p.ForwardedSeconds, int64(31*86400))) * time.Second)
	case err != nil:
		return err
	case p.ForwardedUploadBytes < upload || p.ForwardedDownloadBytes < download:
		// A session's counters never decrease: this report is older than
		// one already counted.
		return nil
	}
	up, down := p.ForwardedUploadBytes-upload, p.ForwardedDownloadBytes-download
	// The server's latest counted report, from any session. The time before
	// it is already observed, so a second Agent wrongly sharing the server's
	// credential adds its bytes to those hours but not their duration again.
	var seen *time.Time
	if err = tx.QueryRow(ctx, "SELECT max(received_at) FROM node_traffic_counters WHERE node_id=$1", node).Scan(&seen); err != nil {
		return err
	}
	observedFrom := start
	if seen != nil && seen.After(observedFrom) {
		observedFrom = *seen
	}
	_, err = tx.Exec(ctx, `INSERT INTO node_traffic_counters(node_id,epoch,upload_bytes,download_bytes,received_at) VALUES($1,$2,$3,$4,$5)
 ON CONFLICT(node_id,epoch) DO UPDATE SET upload_bytes=excluded.upload_bytes,download_bytes=excluded.download_bytes,received_at=excluded.received_at`, node, p.ForwardedEpoch, p.ForwardedUploadBytes, p.ForwardedDownloadBytes, now)
	if err != nil {
		return err
	}
	if fresh {
		// Keep this session, even if the panel's clock stepped back, and the
		// latest others.
		_, err = tx.Exec(ctx, `DELETE FROM node_traffic_counters WHERE node_id=$1 AND epoch<>$2 AND epoch NOT IN
 (SELECT epoch FROM node_traffic_counters WHERE node_id=$1 AND epoch<>$2 ORDER BY received_at DESC,epoch LIMIT $3)`, node, p.ForwardedEpoch, forwardedSessions-1)
		if err != nil {
			return err
		}
	}
	// A server's first session also creates its zero total.
	if fresh || up != 0 || down != 0 {
		_, err = tx.Exec(ctx, `INSERT INTO node_probe_traffic_totals(owner_id,server_id,total_bytes)
 VALUES($1,$2,$3::bigint::numeric + $4::bigint)
 ON CONFLICT(owner_id,server_id) DO UPDATE
 SET total_bytes=node_probe_traffic_totals.total_bytes+excluded.total_bytes`, owner, node, up, down)
		if err != nil {
			return err
		}
	}
	for _, day := range splitProbeTraffic(start, now, down, up) {
		_, err = tx.Exec(ctx, `INSERT INTO node_probe_traffic_daily(node_id,day,rx_bytes,tx_bytes) VALUES($1,$2::date,$3,$4)
 ON CONFLICT(node_id,day) DO UPDATE SET rx_bytes=LEAST(9223372036854775807::numeric,node_probe_traffic_daily.rx_bytes::numeric+excluded.rx_bytes)::bigint,tx_bytes=LEAST(9223372036854775807::numeric,node_probe_traffic_daily.tx_bytes::numeric+excluded.tx_bytes)::bigint`, node, day.Day.Format("2006-01-02"), day.RX, day.TX)
		if err != nil {
			return err
		}
	}
	var batch pgx.Batch
	for _, resolution := range [...]trafficResolution{hourlyTraffic, minuteTraffic} {
		// A cumulative counter spanning a reporting outage has no reliable
		// minute-level rate. The next timely delta resumes minute observations.
		if resolution.width == time.Minute && now.Sub(start) > maxMinuteGap {
			continue
		}
		for _, bucket := range resolution.split(start, now, down, up) {
			// A new bucket takes the whole interval. An existing one gains
			// only the time after the last report from any session.
			left, right := maxTime(start, bucket.At), minTime(now, bucket.At.Add(resolution.width))
			unseen := max(0, right.Sub(maxTime(left, observedFrom)))
			batch.Queue(`INSERT INTO `+resolution.table+` AS t(node_id,bucket_at,rx_bytes,tx_bytes,observed_ns) VALUES($1,$2,$3,$4,$5)
 ON CONFLICT(node_id,bucket_at) DO UPDATE SET rx_bytes=LEAST(9223372036854775807::numeric,t.rx_bytes::numeric+excluded.rx_bytes)::bigint,
 tx_bytes=LEAST(9223372036854775807::numeric,t.tx_bytes::numeric+excluded.tx_bytes)::bigint,observed_ns=LEAST($6::bigint,t.observed_ns+$7)`,
				node, bucket.At, bucket.RX, bucket.TX, bucket.ObservedNS, int64(resolution.width), int64(unseen))
		}
	}
	if batch.Len() == 0 {
		return nil
	}
	return tx.SendBatch(ctx, &batch).Close()
}

type probeHistoryPoint struct {
	At        int64    `json:"at"`
	CPU       *float64 `json:"cpu"`
	Memory    *float64 `json:"memory"`
	Disk      *float64 `json:"disk"`
	DiskRead  *float64 `json:"disk_read"`
	DiskWrite *float64 `json:"disk_write"`
}

func (s *Server) nodeProbeHistory(w http.ResponseWriter, r *http.Request) {
	id, ok := resourceID(w, r)
	if !ok {
		return
	}
	var allowed bool
	err := s.Pool.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM user_entitlements u JOIN plans p ON p.id=u.plan_id AND p.enabled
 JOIN user_node_groups ug ON ug.user_id=u.id JOIN node_groups g ON g.id=ug.group_id AND g.enabled JOIN node_group_members m ON m.group_id=g.id
 JOIN nodes server ON server.id=$2 AND coalesce(server.parent_node_id,server.id)=m.node_id
 WHERE u.id=$1 AND u.enabled AND (u.expires_at IS NULL OR u.expires_at>now()))`, current(r).ID, id).Scan(&allowed)
	if err != nil {
		s.dbError(w, err)
		return
	}
	if !allowed {
		fail(w, 404, "节点不存在或无权查看")
		return
	}
	rows, err := s.Pool.Query(r.Context(), "SELECT reported_at,cpu_percent,memory_percent,disk_percent,disk_read_bytes_per_second,disk_write_bytes_per_second FROM (SELECT * FROM node_probe_history WHERE node_id=$1 ORDER BY reported_at DESC LIMIT 120) h ORDER BY reported_at", id)
	if err != nil {
		s.dbError(w, err)
		return
	}
	defer rows.Close()
	points := []probeHistoryPoint{}
	for rows.Next() {
		var at time.Time
		var p probeHistoryPoint
		if err = rows.Scan(&at, &p.CPU, &p.Memory, &p.Disk, &p.DiskRead, &p.DiskWrite); err != nil {
			s.dbError(w, err)
			return
		}
		p.At = at.Unix()
		points = append(points, p)
	}
	if err = rows.Err(); err != nil {
		s.dbError(w, err)
		return
	}
	writeJSON(w, 200, points)
}
