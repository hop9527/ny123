package control

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	pb "github.com/nekopass/nekopass/internal/protocol"
)

const ruleTrafficPruneLimit = 10000

// The exchange already holds the node lock. Counters are cumulative: only
// the largest value for each ID can advance its baseline, even if the report
// contains repeats in arbitrary order. Keep all IDs for the Agent's forget list.
func recordRuleTraffic(ctx context.Context, tx pgx.Tx, node int64, usage []*pb.RuleUsage) ([]int64, error) {
	if len(usage) == 0 {
		return nil, nil
	}
	ids, totals := make([]int64, len(usage)), make([]int64, len(usage))
	for i, u := range usage {
		if u == nil {
			return nil, errors.New("missing rule usage")
		}
		if u.Traffic < 0 {
			return nil, errors.New("negative rule usage")
		}
		ids[i], totals[i] = u.RuleId, u.Traffic
	}
	// Match the stored ledger, not the current rules: a deleted or moved
	// rule can still have a final delta. Replays do not lock or rewrite rows.
	// The locked row's ctid is stable for this statement. It lets Postgres
	// find that row directly even before a new node has table statistics.
	_, err := tx.Exec(ctx, `WITH reported AS (
 SELECT rule_id,max(traffic) AS total
 FROM unnest($2::bigint[],$3::bigint[]) AS report(rule_id,traffic)
 GROUP BY rule_id
), growth AS (
 SELECT u.node_id,u.ctid,r.total,r.total-u.traffic AS delta
 FROM rule_usage u JOIN reported r ON r.rule_id=u.rule_id
 WHERE u.node_id=$1 AND r.total>u.traffic FOR UPDATE OF u
), changed AS (
 UPDATE rule_usage u SET traffic=g.total FROM growth g
 WHERE u.node_id=g.node_id AND u.ctid=g.ctid
 RETURNING u.rule_id,u.user_id,g.delta
)
INSERT INTO rule_traffic_minute(bucket_at,node_id,rule_id,user_id,traffic_bytes)
 SELECT date_trunc('minute',now(),'UTC'),$1,rule_id,user_id,delta FROM changed
 ON CONFLICT(bucket_at,node_id,rule_id) DO UPDATE
 SET traffic_bytes=rule_traffic_minute.traffic_bytes+excluded.traffic_bytes`, node, ids, totals)
	return ids, err
}

func (s *Server) RunRuleTrafficMaintenance(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		batch, cancel := context.WithTimeout(ctx, 5*time.Second)
		deleted, err := s.pruneRuleTraffic(batch)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Warn("rule traffic retention", "error", err)
		}

		batch, cancel = context.WithTimeout(ctx, 5*time.Second)
		retired, err := s.retireLegacyRuleTraffic(batch)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Warn("legacy rule traffic cleanup will retry", "error", err)
		} else if retired {
			slog.Info("legacy rule traffic storage reclaimed")
		}

		delay := time.Minute
		if deleted == ruleTrafficPruneLimit {
			delay = time.Second
		}
		timer.Reset(delay)
	}
}

func (s *Server) pruneRuleTraffic(ctx context.Context) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `WITH expired AS (
 SELECT bucket_at,node_id,rule_id FROM rule_traffic_minute
 WHERE bucket_at<now()-interval '48 hours' ORDER BY bucket_at,node_id,rule_id
 LIMIT $1 FOR UPDATE SKIP LOCKED
 ) DELETE FROM rule_traffic_minute t USING expired
 WHERE (t.bucket_at,t.node_id,t.rule_id)=(expired.bucket_at,expired.node_id,expired.rule_id)`, ruleTrafficPruneLimit)
	return tag.RowsAffected(), err
}

func (s *Server) retireLegacyRuleTraffic(ctx context.Context) (bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SET LOCAL lock_timeout = '500ms'"); err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, "DELETE FROM rule_traffic_retirement WHERE id AND drop_after<=now()")
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	// Switch readers and drop the old heap and indexes in the same transaction.
	// A lock timeout rolls back the cutoff marker so the worker can retry.
	if _, err = tx.Exec(ctx, `CREATE OR REPLACE VIEW rule_traffic_chart AS
 SELECT bucket_at AS observed_at,rule_id,user_id,traffic_bytes FROM rule_traffic_minute;
 DROP TABLE rule_events_legacy;`); err != nil {
		return false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}
