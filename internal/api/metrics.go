package api

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rdatabase/rdatabase/internal/version"
)

type requestKey struct {
	method string
	route  string
	status int
}

type httpMetrics struct {
	mu       sync.Mutex
	requests map[requestKey]uint64
	inflight atomic.Int64
}

func newHTTPMetrics() *httpMetrics {
	return &httpMetrics{requests: make(map[requestKey]uint64)}
}

func (m *httpMetrics) observe(method, route string, status int) {
	m.mu.Lock()
	m.requests[requestKey{method: method, route: route, status: status}]++
	m.mu.Unlock()
}

func (m *httpMetrics) rows() []struct {
	Key   requestKey
	Count uint64
} {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]struct {
		Key   requestKey
		Count uint64
	}, 0, len(m.requests))
	for k, v := range m.requests {
		out = append(out, struct {
			Key   requestKey
			Count uint64
		}{Key: k, Count: v})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].Key, out[j].Key
		if a.route != b.route {
			return a.route < b.route
		}
		if a.method != b.method {
			return a.method < b.method
		}
		return a.status < b.status
	})
	return out
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	var b strings.Builder
	b.WriteString("# HELP rdatabase_build_info Build metadata.\n")
	b.WriteString("# TYPE rdatabase_build_info gauge\n")
	fmt.Fprintf(&b, "rdatabase_build_info{version=%q,commit=%q} 1\n", version.Version, version.Commit)

	b.WriteString("# HELP rdatabase_http_requests_total HTTP requests by method, route and status.\n")
	b.WriteString("# TYPE rdatabase_http_requests_total counter\n")
	for _, row := range s.hm.rows() {
		fmt.Fprintf(&b, "rdatabase_http_requests_total{method=%q,route=%q,status=%q} %d\n",
			row.Key.method, row.Key.route, fmt.Sprintf("%d", row.Key.status), row.Count)
	}

	b.WriteString("# HELP rdatabase_http_inflight Current in-flight HTTP requests.\n")
	b.WriteString("# TYPE rdatabase_http_inflight gauge\n")
	fmt.Fprintf(&b, "rdatabase_http_inflight %d\n", s.hm.inflight.Load())

	bufferUp := 0
	if stats, err := s.svc.BufferStats(ctx); err == nil {
		bufferUp = 1
		b.WriteString("# HELP rdatabase_buffer_pending Events waiting to be flushed.\n")
		b.WriteString("# TYPE rdatabase_buffer_pending gauge\n")
		fmt.Fprintf(&b, "rdatabase_buffer_pending %d\n", stats.Pending)
		b.WriteString("# HELP rdatabase_buffer_hot Events currently retained in Redis.\n")
		b.WriteString("# TYPE rdatabase_buffer_hot gauge\n")
		fmt.Fprintf(&b, "rdatabase_buffer_hot %d\n", stats.Hot)
		if stats.Oldest != nil {
			b.WriteString("# HELP rdatabase_buffer_oldest_pending_timestamp_seconds Oldest dirty record.\n")
			b.WriteString("# TYPE rdatabase_buffer_oldest_pending_timestamp_seconds gauge\n")
			fmt.Fprintf(&b, "rdatabase_buffer_oldest_pending_timestamp_seconds %d\n", stats.Oldest.Unix())
		}
	}
	b.WriteString("# HELP rdatabase_buffer_up Whether Redis answered the stats query.\n")
	b.WriteString("# TYPE rdatabase_buffer_up gauge\n")
	fmt.Fprintf(&b, "rdatabase_buffer_up %d\n", bufferUp)

	fl := s.flusher.Snapshot()
	b.WriteString("# HELP rdatabase_flush_running Whether the background flusher loop is running.\n")
	b.WriteString("# TYPE rdatabase_flush_running gauge\n")
	fmt.Fprintf(&b, "rdatabase_flush_running %d\n", boolInt(fl.Running))
	b.WriteString("# HELP rdatabase_flushed_events_total Events accepted by the warehouse.\n")
	b.WriteString("# TYPE rdatabase_flushed_events_total counter\n")
	fmt.Fprintf(&b, "rdatabase_flushed_events_total %d\n", fl.FlushedTotal)
	b.WriteString("# HELP rdatabase_flush_batches_total Successful insert batches.\n")
	b.WriteString("# TYPE rdatabase_flush_batches_total counter\n")
	fmt.Fprintf(&b, "rdatabase_flush_batches_total %d\n", fl.BatchesTotal)
	b.WriteString("# HELP rdatabase_flush_errors_total Failed flush attempts.\n")
	b.WriteString("# TYPE rdatabase_flush_errors_total counter\n")
	fmt.Fprintf(&b, "rdatabase_flush_errors_total %d\n", fl.ErrorsTotal)
	b.WriteString("# HELP rdatabase_flush_consecutive_errors Consecutive failed flush attempts.\n")
	b.WriteString("# TYPE rdatabase_flush_consecutive_errors gauge\n")
	fmt.Fprintf(&b, "rdatabase_flush_consecutive_errors %d\n", fl.ConsecutiveErrors)
	if fl.LastSuccess != nil {
		b.WriteString("# HELP rdatabase_flush_last_success_timestamp_seconds Last successful batch.\n")
		b.WriteString("# TYPE rdatabase_flush_last_success_timestamp_seconds gauge\n")
		fmt.Fprintf(&b, "rdatabase_flush_last_success_timestamp_seconds %d\n", fl.LastSuccess.Unix())
	}
	if fl.LastError != nil {
		b.WriteString("# HELP rdatabase_flush_last_error_timestamp_seconds Last failed attempt.\n")
		b.WriteString("# TYPE rdatabase_flush_last_error_timestamp_seconds gauge\n")
		fmt.Fprintf(&b, "rdatabase_flush_last_error_timestamp_seconds %d\n", fl.LastError.Unix())
	}
	if fl.NextRetry != nil {
		b.WriteString("# HELP rdatabase_flush_next_retry_timestamp_seconds Scheduled retry after a failure.\n")
		b.WriteString("# TYPE rdatabase_flush_next_retry_timestamp_seconds gauge\n")
		fmt.Fprintf(&b, "rdatabase_flush_next_retry_timestamp_seconds %d\n", fl.NextRetry.Unix())
	}

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(b.String()))
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
