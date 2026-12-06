package control

import (
	"bufio"
	"crypto/subtle"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nekopass/nekopass/internal/release"
)

// The panel exposes no metrics until an operator opts in: the endpoint answers
// only with a bearer token, so a public reverse proxy cannot leak traffic shape.
const metricsTokenVariable = "NEKOPASS_METRICS_TOKEN"

// latencyBounds are the histogram edges in seconds. They cover a fast JSON
// handler through a slow dashboard query, so a p99 regression stays visible.
var latencyBounds = [...]float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 10}

var metricMethods = [...]string{"GET", "HEAD", "POST", "PUT", "DELETE", "other"}

// requestMetrics keeps fixed-size counters only. Method and status are mapped
// to indices instead of used as labels, so no request can grow memory.
type requestMetrics struct {
	mu         sync.Mutex
	counts     [len(metricMethods)][6]uint64
	latency    [len(latencyBounds) + 1]uint64
	latencySum float64
	inFlight   atomic.Int64
}

func newRequestMetrics() *requestMetrics { return &requestMetrics{} }

func methodIndex(method string) int {
	for i, name := range metricMethods {
		if name == method {
			return i
		}
	}
	return len(metricMethods) - 1
}

// statusClass groups 200 and 201 together: the panel answers with a handful of
// codes and a per-code series would be noise.
func statusClass(status int) int {
	if status < 100 || status >= 600 {
		return 0
	}
	return status / 100
}

func latencyIndex(seconds float64) int {
	for i, bound := range latencyBounds {
		if seconds <= bound {
			return i
		}
	}
	return len(latencyBounds)
}

func (m *requestMetrics) observe(method string, status int, elapsed time.Duration) {
	m.inFlight.Add(-1)
	seconds := elapsed.Seconds()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.counts[methodIndex(method)][statusClass(status)]++
	m.latency[latencyIndex(seconds)]++
	m.latencySum += seconds
}

// statusRecorder remembers the status a handler wrote, so the histogram can
// label it without the handler returning anything.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(status int) {
	if !r.wroteHeader {
		r.status, r.wroteHeader = status, true
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if !r.wroteHeader {
		r.status, r.wroteHeader = http.StatusOK, true
	}
	return r.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the underlying writer, which the
// terminal, WebSocket and download handlers rely on for deadlines.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// Hijack keeps protocol upgrades working: embedding http.ResponseWriter does
// not promote Hijack, and every WebSocket handshake fails when the assertion
// is missing.
func (r *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("%T does not support hijacking", r.ResponseWriter)
	}
	r.status, r.wroteHeader = http.StatusSwitchingProtocols, true
	return hijacker.Hijack()
}

// Flush forwards streaming responses (SSE and the status socket) instead of
// buffering them in the wrapper.
func (r *statusRecorder) Flush() {
	if flusher, ok := r.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// ReadFrom keeps the kernel sendfile path for static assets; without it every
// file would be copied through user space.
func (r *statusRecorder) ReadFrom(src io.Reader) (int64, error) {
	if !r.wroteHeader {
		r.status, r.wroteHeader = http.StatusOK, true
	}
	if reader, ok := r.ResponseWriter.(io.ReaderFrom); ok {
		return reader.ReadFrom(src)
	}
	return io.Copy(r.ResponseWriter, src)
}

// metricsHandler serves the Prometheus text format. A missing token disables
// the endpoint entirely (404) instead of exposing it to whoever reaches it.
func (s *Server) metricsHandler(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(os.Getenv(metricsTokenVariable))
	if token == "" {
		http.NotFound(w, r)
		return
	}
	provided := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(provided), []byte(token)) != 1 {
		fail(w, 401, "需要监控令牌")
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = writeMetrics(w, s)
}

// poolStat is the part of *pgxpool.Stat the exporter reads, so the rendering
// can be tested without a database.
type poolStat interface {
	AcquiredConns() int32
	IdleConns() int32
	TotalConns() int32
	MaxConns() int32
}

func writeMetrics(w io.Writer, s *Server) error {
	return renderMetrics(w, release.Version, s.Pool.Stat(), s.metrics)
}

func renderMetrics(w io.Writer, version string, pool poolStat, metrics *requestMetrics) error {
	var b strings.Builder
	b.WriteString("# HELP nekopass_build_info Build commit of this panel binary.\n")
	b.WriteString("# TYPE nekopass_build_info gauge\n")
	fmt.Fprintf(&b, "nekopass_build_info{version=%q} 1\n", version)
	b.WriteString("# HELP nekopass_db_pool_conns Connections in each pool state.\n")
	b.WriteString("# TYPE nekopass_db_pool_conns gauge\n")
	fmt.Fprintf(&b, "nekopass_db_pool_conns{state=\"acquired\"} %d\n", pool.AcquiredConns())
	fmt.Fprintf(&b, "nekopass_db_pool_conns{state=\"idle\"} %d\n", pool.IdleConns())
	fmt.Fprintf(&b, "nekopass_db_pool_conns{state=\"total\"} %d\n", pool.TotalConns())
	fmt.Fprintf(&b, "nekopass_db_pool_conns{state=\"max\"} %d\n", pool.MaxConns())

	metrics.mu.Lock()
	counts, latency, latencySum := metrics.counts, metrics.latency, metrics.latencySum
	metrics.mu.Unlock()

	b.WriteString("# HELP nekopass_http_requests_total Requests handled, by method and status class.\n")
	b.WriteString("# TYPE nekopass_http_requests_total counter\n")
	for i, method := range metricMethods {
		for class := 1; class <= 5; class++ {
			if counts[i][class] == 0 {
				continue
			}
			fmt.Fprintf(&b, "nekopass_http_requests_total{method=%q,status_class=\"%dxx\"} %d\n", method, class, counts[i][class])
		}
	}

	var total uint64
	for _, value := range latency {
		total += value
	}
	b.WriteString("# HELP nekopass_http_request_duration_seconds Request duration histogram.\n")
	b.WriteString("# TYPE nekopass_http_request_duration_seconds histogram\n")
	var cumulative uint64
	for i, bound := range latencyBounds {
		cumulative += latency[i]
		fmt.Fprintf(&b, "nekopass_http_request_duration_seconds_bucket{le=%q} %d\n",
			strconv.FormatFloat(bound, 'g', -1, 64), cumulative)
	}
	cumulative += latency[len(latencyBounds)]
	fmt.Fprintf(&b, "nekopass_http_request_duration_seconds_bucket{le=\"+Inf\"} %d\n", cumulative)
	fmt.Fprintf(&b, "nekopass_http_request_duration_seconds_sum %s\n", strconv.FormatFloat(latencySum, 'g', -1, 64))
	fmt.Fprintf(&b, "nekopass_http_request_duration_seconds_count %d\n", total)

	b.WriteString("# HELP nekopass_http_requests_in_flight Requests currently being handled.\n")
	b.WriteString("# TYPE nekopass_http_requests_in_flight gauge\n")
	fmt.Fprintf(&b, "nekopass_http_requests_in_flight %d\n", metrics.inFlight.Load())

	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	b.WriteString("# HELP nekopass_goroutines Goroutines in the panel process.\n")
	b.WriteString("# TYPE nekopass_goroutines gauge\n")
	fmt.Fprintf(&b, "nekopass_goroutines %d\n", runtime.NumGoroutine())
	b.WriteString("# HELP nekopass_memory_bytes Process memory by area.\n")
	b.WriteString("# TYPE nekopass_memory_bytes gauge\n")
	fmt.Fprintf(&b, "nekopass_memory_bytes{area=\"heap_alloc\"} %d\n", memory.HeapAlloc)
	fmt.Fprintf(&b, "nekopass_memory_bytes{area=\"heap_inuse\"} %d\n", memory.HeapInuse)
	fmt.Fprintf(&b, "nekopass_memory_bytes{area=\"sys\"} %d\n", memory.Sys)
	b.WriteString("# HELP nekopass_gc_cycles_total Completed garbage collection cycles.\n")
	b.WriteString("# TYPE nekopass_gc_cycles_total counter\n")
	fmt.Fprintf(&b, "nekopass_gc_cycles_total %d\n", memory.NumGC)

	_, err := io.WriteString(w, b.String())
	return err
}
