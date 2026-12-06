package control

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type fakePool struct{ acquired, idle, total, max int32 }

func (p fakePool) AcquiredConns() int32 { return p.acquired }
func (p fakePool) IdleConns() int32     { return p.idle }
func (p fakePool) TotalConns() int32    { return p.total }
func (p fakePool) MaxConns() int32      { return p.max }

func TestStatusClassGroupsCodes(t *testing.T) {
	cases := map[int]int{200: 2, 201: 2, 404: 4, 500: 5, 0: 0, 999: 0, -1: 0}
	for status, want := range cases {
		if got := statusClass(status); got != want {
			t.Fatalf("statusClass(%d) = %d, want %d", status, got, want)
		}
	}
}

func TestMethodIndexFallsBackToOther(t *testing.T) {
	if got := methodIndex("PATCH"); got != len(metricMethods)-1 {
		t.Fatalf("PATCH index = %d, want the other bucket", got)
	}
	if got := methodIndex("GET"); metricMethods[got] != "GET" {
		t.Fatalf("GET index = %d", got)
	}
}

func TestLatencyIndexUsesUpperBound(t *testing.T) {
	if got := latencyIndex(0.004); got != 0 {
		t.Fatalf("fast request index = %d, want 0", got)
	}
	if got := latencyIndex(60); got != len(latencyBounds) {
		t.Fatalf("slow request index = %d, want the overflow bucket", got)
	}
}

func TestRenderMetricsCountsRequests(t *testing.T) {
	metrics := newRequestMetrics()
	metrics.inFlight.Add(1)
	metrics.observe("GET", 200, 3*time.Millisecond)
	metrics.inFlight.Add(1)
	metrics.observe("POST", 503, 2*time.Second)

	var output strings.Builder
	if err := renderMetrics(&output, "test-commit", fakePool{acquired: 2, idle: 1, total: 3, max: 8}, metrics); err != nil {
		t.Fatalf("render: %v", err)
	}
	text := output.String()
	for _, want := range []string{
		`nekopass_build_info{version="test-commit"} 1`,
		`nekopass_db_pool_conns{state="acquired"} 2`,
		`nekopass_db_pool_conns{state="max"} 8`,
		`nekopass_http_requests_total{method="GET",status_class="2xx"} 1`,
		`nekopass_http_requests_total{method="POST",status_class="5xx"} 1`,
		`nekopass_http_request_duration_seconds_count 2`,
		`nekopass_http_requests_in_flight 0`,
		`nekopass_http_request_duration_seconds_bucket{le="+Inf"} 2`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in output:\n%s", want, text)
		}
	}
	// Histogram buckets must be cumulative so Prometheus can compute quantiles.
	fast := bucketValue(t, text, "0.005")
	slow := bucketValue(t, text, "+Inf")
	if fast != "1" || slow != "2" {
		t.Fatalf("buckets not cumulative: 0.005=%s +Inf=%s", fast, slow)
	}
}

func bucketValue(t *testing.T, text, label string) string {
	t.Helper()
	needle := `nekopass_http_request_duration_seconds_bucket{le="` + label + `"} `
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, needle) {
			return strings.TrimSpace(strings.TrimPrefix(line, needle))
		}
	}
	t.Fatalf("bucket %q not found", label)
	return ""
}

func TestMetricsHandlerDisabledWithoutToken(t *testing.T) {
	t.Setenv(metricsTokenVariable, "")
	server := &Server{}
	recorder := httptest.NewRecorder()
	server.metricsHandler(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 when no token is configured", recorder.Code)
	}
}

func TestMetricsHandlerRejectsWrongToken(t *testing.T) {
	t.Setenv(metricsTokenVariable, "correct-token")
	server := &Server{}
	request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	request.Header.Set("Authorization", "Bearer wrong-token")
	recorder := httptest.NewRecorder()
	server.metricsHandler(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", recorder.Code)
	}
}
