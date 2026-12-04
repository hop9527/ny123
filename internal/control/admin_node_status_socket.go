package control

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nekopass/nekopass/internal/wsconn"
)

// The status page pulls the node inventory over one WebSocket instead of
// polling: the browser sends the text message "pull" whenever it wants fresh
// data, and the panel answers with the JSON of GET /api/v1/admin/node-status,
// or {"error": "..."} when it cannot read it.
const (
	statusPullInterval = 500 * time.Millisecond // at most one answer per interval
	statusQueryTimeout = 10 * time.Second
	statusWriteTimeout = 15 * time.Second
)

// Variables so tests can shorten them.
var (
	statusIdleTimeout  = 120 * time.Second // closed after this long without a pull
	statusAuthInterval = 30 * time.Second  // the viewer's credentials are checked again
	// statusPushInterval paces the sample push. Zero disables it, which the
	// tests of the pull protocol use to keep their timing exact.
	statusPushInterval = time.Second
)

func (s *Server) adminNodeStatusSocket(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	viewer := s.statusViewer(r)
	wsconn.Accept(w, r, wsconn.AcceptOptions{SameOrigin: true, MaxMessage: 64}, func(ws *wsconn.Conn) {
		checked, every := time.Now(), statusAuthInterval
		// A new sample wakes the socket, so the page shows it as soon as the
		// Agent reports instead of at its next pull.
		wake, unwatch := s.statusLive.watch()
		defer unwatch()
		serveStatusSocketPush(ws, func(ctx context.Context) (string, bool) {
			return s.statusAnswer(ctx, viewer, &checked, every)
		}, wake, func() string { return s.statusLive.metricsFrame(time.Now()) })
	})
}

// statusViewer re-checks the credentials a status socket was opened with, as
// the API authentication does, so that a logout, a disabled or demoted
// account or a rotated API key stops the updates. A check that could not
// reach the database returns its error.
func (s *Server) statusViewer(r *http.Request) func(context.Context) (bool, error) {
	session := ""
	if c, err := r.Cookie(s.sessionCookieName(r)); err == nil {
		session = Hash(c.Value)
	}
	keyed := r.Header.Get("Authorization") != ""
	request := r.Clone(context.Background())
	return func(ctx context.Context) (bool, error) {
		if session != "" {
			found, err := s.query.FindSession(ctx, session)
			if err == nil && found.User.Enabled && found.User.IsAdmin {
				return true, nil
			}
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return false, err
			}
		}
		if keyed {
			_, err := s.apiKeyUser(request.WithContext(ctx))
			if errors.Is(err, errCredentialCheckUnavailable) {
				return false, err
			}
			return err == nil, nil
		}
		return false, nil
	}
}

// serveStatusSocket answers pulls until the browser leaves, stays silent for
// statusIdleTimeout or loses access (answer returns false after its last
// message). Pulls that arrive faster than statusPullInterval share one answer.
func serveStatusSocket(ws *wsconn.Conn, answer func(context.Context) (message string, allowed bool)) {
	serveStatusSocketWake(ws, answer, nil)
}

// serveStatusSocketWake is serveStatusSocket with a wake channel: an arriving
// sample is answered like a pull, so a viewer sees it without asking. Answers
// keep the same minimum pace, so a burst of samples yields one answer.
func serveStatusSocketWake(ws *wsconn.Conn, answer func(context.Context) (message string, allowed bool), wake <-chan struct{}) {
	serveStatusSocketPush(ws, answer, wake, nil)
}

// serveStatusSocketPush adds the paced sample push: metrics is asked for a
// message every statusPushInterval, and its answer is sent as it is. A nil
// metrics, or a zero interval, keeps the socket answering pulls and samples
// only. The push never queries the database.
func serveStatusSocketPush(ws *wsconn.Conn, answer func(context.Context) (message string, allowed bool), wake <-chan struct{}, metrics func() string) {
	pulls := make(chan struct{}, 1)
	gone := make(chan struct{})
	var lastPull atomic.Int64
	lastPull.Store(time.Now().UnixNano())
	go func() {
		defer close(gone)
		for {
			data, text, err := wsconn.Receive(ws)
			if err != nil {
				return
			}
			if !text {
				continue
			}
			// Any text keeps the socket; the page sends "ping" between pulls
			// when its refresh interval is longer than the idle timeout.
			lastPull.Store(time.Now().UnixNano())
			if string(data) != "pull" {
				continue
			}
			select {
			case pulls <- struct{}{}:
			default: // one is pending; its answer serves both
			}
		}
	}()
	defer func() {
		// Say goodbye with a close frame, without waiting on a stalled peer.
		_ = ws.SetWriteDeadline(time.Now().Add(time.Second))
		_ = ws.Close()
	}()
	idleTimeout := statusIdleTimeout
	idle := time.NewTimer(idleTimeout)
	defer idle.Stop()
	var push <-chan time.Time
	if metrics != nil && statusPushInterval > 0 {
		ticker := time.NewTicker(statusPushInterval)
		defer ticker.Stop()
		push = ticker.C
	}
	var answered time.Time
	for {
		select {
		case <-gone:
			return
		case <-idle.C:
			if rest := idleTimeout - time.Since(time.Unix(0, lastPull.Load())); rest > 0 {
				idle.Reset(rest)
				continue
			}
			return
		case <-pulls:
		case <-wake:
		case <-push:
			// The samples of every server, straight from memory: no query,
			// and no effect on the pull pace used for whole answers.
			if message := metrics(); message != "" {
				_ = ws.SetWriteDeadline(time.Now().Add(statusWriteTimeout))
				if wsconn.SendText(ws, message) != nil {
					return
				}
			}
			continue
		}
		if wait := statusPullInterval - time.Since(answered); wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-gone:
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		select { // a pull that arrived meanwhile gets this answer too
		case <-pulls:
		default:
		}
		ctx, cancel := context.WithTimeout(context.Background(), statusQueryTimeout)
		message, allowed := answer(ctx)
		cancel()
		answered = time.Now()
		_ = ws.SetWriteDeadline(answered.Add(statusWriteTimeout))
		if wsconn.SendText(ws, message) != nil || !allowed {
			return
		}
	}
}

// statusAnswer is the reply to one pull. The viewer's access is checked again
// once every interval; allowed is false when it ended, and the reply says so.
func (s *Server) statusAnswer(ctx context.Context, viewer func(context.Context) (bool, error), checked *time.Time, every time.Duration) (message string, allowed bool) {
	if time.Since(*checked) >= every {
		ok, err := viewer(ctx)
		if err == nil {
			*checked = time.Now()
			if !ok {
				return statusError("登录已失效，请重新登录"), false
			}
		}
		// An unanswered check is repeated on the next pull; the inventory
		// query below reports the outage.
	}
	nodes, err := s.loadNodeStatus(ctx)
	if err != nil {
		s.logDatabaseError("node status", err)
		if databaseUnavailable(err) {
			return statusError("数据库暂时不可用（连接中断、恢复中或磁盘/连接资源不足），请稍后重试"), true
		}
		return statusError("读取节点状态失败，请稍后重试"), true
	}
	data, err := json.Marshal(nodes)
	if err != nil {
		return statusError("读取节点状态失败，请稍后重试"), true
	}
	return string(data), true
}

func statusError(message string) string {
	data, _ := json.Marshal(map[string]string{"error": message})
	return string(data)
}
