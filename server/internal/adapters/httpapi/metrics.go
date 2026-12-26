package httpapi

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Metrics is a small dependency-free Prometheus text exporter for the API process.
type Metrics struct {
	mu          sync.Mutex
	requests    map[string]int64
	accepted    atomic.Int64
	dropped     atomic.Int64
	otlp        atomic.Int64
	ingestCalls atomic.Int64
	started     time.Time
}

// NewMetrics creates an empty metrics registry.
func NewMetrics() *Metrics {
	return &Metrics{requests: make(map[string]int64), started: time.Now()}
}

// ObserveHTTP records one request outcome.
func (m *Metrics) ObserveHTTP(method string, status int) {
	if m == nil {
		return
	}
	key := fmt.Sprintf("%s|%d", method, status)
	m.mu.Lock()
	m.requests[key]++
	m.mu.Unlock()
}

// ObserveIngest records span ingestion results.
func (m *Metrics) ObserveIngest(accepted, dropped int, otlpRequest bool) {
	if m == nil {
		return
	}
	m.ingestCalls.Add(1)
	if accepted > 0 {
		m.accepted.Add(int64(accepted))
	}
	if dropped > 0 {
		m.dropped.Add(int64(dropped))
	}
	if otlpRequest {
		m.otlp.Add(1)
	}
}

// WriteTo renders the Prometheus exposition format.
func (m *Metrics) WriteTo(w http.ResponseWriter, version string) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	var b strings.Builder
	b.WriteString("# HELP traced_http_requests_total HTTP requests handled, by method and status.\n")
	b.WriteString("# TYPE traced_http_requests_total counter\n")
	m.mu.Lock()
	keys := make([]string, 0, len(m.requests))
	for key := range m.requests {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		method, status, _ := strings.Cut(key, "|")
		fmt.Fprintf(&b, "traced_http_requests_total{method=%q,status=%q} %d\n", method, status, m.requests[key])
	}
	m.mu.Unlock()
	b.WriteString("# HELP traced_ingest_calls_total Ingest requests processed.\n")
	b.WriteString("# TYPE traced_ingest_calls_total counter\n")
	fmt.Fprintf(&b, "traced_ingest_calls_total %d\n", m.ingestCalls.Load())
	b.WriteString("# HELP traced_ingest_spans_total Spans accepted or dropped by ingest.\n")
	b.WriteString("# TYPE traced_ingest_spans_total counter\n")
	fmt.Fprintf(&b, "traced_ingest_spans_total{result=\"accepted\"} %d\n", m.accepted.Load())
	fmt.Fprintf(&b, "traced_ingest_spans_total{result=\"dropped\"} %d\n", m.dropped.Load())
	b.WriteString("# HELP traced_otlp_requests_total OTLP/HTTP export requests processed.\n")
	b.WriteString("# TYPE traced_otlp_requests_total counter\n")
	fmt.Fprintf(&b, "traced_otlp_requests_total %d\n", m.otlp.Load())
	b.WriteString("# HELP traced_uptime_seconds Process uptime in seconds.\n")
	b.WriteString("# TYPE traced_uptime_seconds gauge\n")
	fmt.Fprintf(&b, "traced_uptime_seconds %.0f\n", time.Since(m.started).Seconds())
	b.WriteString("# HELP traced_build_info Build information.\n")
	b.WriteString("# TYPE traced_build_info gauge\n")
	fmt.Fprintf(&b, "traced_build_info{version=%q} 1\n", version)
	_, _ = w.Write([]byte(b.String()))
}
