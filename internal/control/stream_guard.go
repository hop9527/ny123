package control

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// streamConnConfig derives the configuration of a node's dedicated stream
// connection. That connection holds the node's advisory lock, so a statement
// waiting on a row lock gives up before the Agent's 8 s watchdog does, and a
// cancelled stream cancels its running query instead of letting it finish
// while every reconnect is refused as a duplicate.
func streamConnConfig(base *pgx.ConnConfig) *pgx.ConnConfig {
	config := base.Copy()
	if config.RuntimeParams == nil {
		config.RuntimeParams = map[string]string{}
	}
	config.RuntimeParams["lock_timeout"] = "3s"
	config.RuntimeParams["statement_timeout"] = "6s"
	config.BuildContextWatcherHandler = func(conn *pgconn.PgConn) ctxwatch.Handler {
		return &pgconn.CancelRequestContextWatcherHandler{Conn: conn, DeadlineDelay: time.Second}
	}
	return config
}

// transientExchangeError reports failures that say nothing about the report
// itself: the database is unavailable, or the exchange lost a lock race or
// timed out. The Agent retries these without the node being flagged.
func transientExchangeError(err error) bool {
	if databaseUnavailable(err) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var sqlError *pgconn.PgError
	if errors.As(err, &sqlError) {
		switch sqlError.Code {
		case "40001", "40P01", "55P03": // serialization failure, deadlock, lock timeout
			return true
		}
	}
	return false
}

// rejectReport refuses a node's report. The exchange transaction was rolled
// back, so without this the node would only look offline: the reason is
// logged and stored as the node's sync error, which its next accepted report
// replaces.
func (s *StreamServer) rejectReport(ctx context.Context, conn *pgx.Conn, nodeID int64, code codes.Code, reason string, cause error) error {
	s.rejections.record(nodeID, reason, cause)
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if _, err := conn.Exec(recordCtx, "UPDATE nodes SET sync_error=$2 WHERE id=$1 AND sync_error IS DISTINCT FROM $2", nodeID, truncate("主控拒绝同步："+reason, 4000)); err != nil {
		slog.Debug("record node rejection", "node_id", nodeID, "error", err)
	}
	return status.Error(code, reason)
}

// rejectionLog keeps a node the panel keeps refusing from logging on every
// attempt: a reason is logged when it first appears, then at most once per
// interval with the number of repeats withheld.
type rejectionLog struct {
	mu    sync.Mutex
	nodes map[int64]*loggedRejection
}

type loggedRejection struct {
	reason     string
	logged     time.Time
	suppressed int
}

const rejectionLogInterval = time.Minute

func (l *rejectionLog) record(nodeID int64, reason string, cause error) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.nodes == nil {
		l.nodes = map[int64]*loggedRejection{}
	}
	previous := l.nodes[nodeID]
	if previous != nil && previous.reason == reason && now.Sub(previous.logged) < rejectionLogInterval {
		previous.suppressed++
		return
	}
	attrs := []any{"node_id", nodeID, "reason", reason}
	if cause != nil && cause.Error() != reason {
		attrs = append(attrs, "error", cause)
	}
	if previous != nil && previous.suppressed > 0 {
		attrs = append(attrs, "suppressed", previous.suppressed)
	}
	slog.Warn("node report rejected", attrs...)
	l.nodes[nodeID] = &loggedRejection{reason: reason, logged: now}
}

// clear forgets a node's rejection after an accepted report, so a new
// failure is logged at once.
func (l *rejectionLog) clear(nodeID int64) {
	l.mu.Lock()
	if l.nodes[nodeID] != nil {
		delete(l.nodes, nodeID)
	}
	l.mu.Unlock()
}

// Variables so tests can shorten them.
var (
	// Agents report about once a second. A stream that sends nothing for
	// this long has lost its Agent; ending it releases the node.
	streamIdleTimeout = 30 * time.Second
	// A new stream of a node replaces the current one when that one has
	// waited this long for a report: the Agent gave up on it and reconnected,
	// which a proxy in between can hide from the panel.
	streamTakeoverAfter = 5 * time.Second
)

// nodeStream is the stream serving one node in this process.
type nodeStream struct {
	takeover     chan struct{} // closed to make the stream end
	takeoverOnce sync.Once
	done         chan struct{} // closed once the stream released the node
	// waitingSince is when the stream started waiting for the Agent's next
	// report, as monotonic time since streamClock plus one; 0 while it
	// handles one. The wall clock may step.
	waitingSince atomic.Int64
}

var streamClock = time.Now()

func (n *nodeStream) waiting(on bool) {
	if on {
		n.waitingSince.Store(int64(time.Since(streamClock)) + 1)
	} else {
		n.waitingSince.Store(0)
	}
}

func (n *nodeStream) stale() bool {
	since := n.waitingSince.Load()
	return since != 0 && time.Since(streamClock)-time.Duration(since-1) >= streamTakeoverAfter
}

// claimNode registers a stream for nodeID. It returns nil when another live
// stream serves the node, and replaced when it ended a stale one first.
func (s *StreamServer) claimNode(ctx context.Context, nodeID int64) (mine *nodeStream, replaced bool, err error) {
	mine = &nodeStream{takeover: make(chan struct{}), done: make(chan struct{})}
	for {
		existing, loaded := s.connected.LoadOrStore(nodeID, mine)
		if !loaded {
			return mine, replaced, nil
		}
		old := existing.(*nodeStream)
		if !old.stale() {
			return nil, false, nil
		}
		old.takeoverOnce.Do(func() { close(old.takeover) })
		select {
		case <-old.done:
			replaced = true
		case <-time.After(5 * time.Second):
			return nil, false, nil
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
}

func (s *StreamServer) releaseNode(nodeID int64, mine *nodeStream) {
	s.connected.CompareAndDelete(nodeID, mine)
	close(mine.done)
}
