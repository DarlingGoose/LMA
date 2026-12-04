package apiserver

import (
	"bufio"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

// Metrics tracks low-cardinality operational counters exposed on /metrics.
type Metrics struct {
	startedAt           time.Time
	httpRequests        atomic.Int64
	httpClientErrors    atomic.Int64
	httpServerErrors    atomic.Int64
	authFailures        atomic.Int64
	deviceTokensIssued  atomic.Int64
	deviceTokensRevoked atomic.Int64
}

func NewMetrics() *Metrics {
	return &Metrics{startedAt: time.Now()}
}

func (m *Metrics) RecordAuthFailure() {
	if m != nil {
		m.authFailures.Add(1)
	}
}

func (m *Metrics) RecordDeviceTokenIssued() {
	if m != nil {
		m.deviceTokensIssued.Add(1)
	}
}

func (m *Metrics) RecordDeviceTokenRevoked() {
	if m != nil {
		m.deviceTokensRevoked.Add(1)
	}
}

func (m *Metrics) Handler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	uptime := int64(time.Since(m.startedAt).Seconds())
	fmt.Fprintf(w, "# TYPE lma_uptime_seconds gauge\nlma_uptime_seconds %d\n", uptime)
	fmt.Fprintf(w, "# TYPE lma_http_requests_total counter\nlma_http_requests_total %d\n", m.httpRequests.Load())
	fmt.Fprintf(w, "# TYPE lma_http_errors_total counter\nlma_http_errors_total{class=\"4xx\"} %d\nlma_http_errors_total{class=\"5xx\"} %d\n",
		m.httpClientErrors.Load(), m.httpServerErrors.Load())
	fmt.Fprintf(w, "# TYPE lma_auth_failures_total counter\nlma_auth_failures_total %d\n", m.authFailures.Load())
	fmt.Fprintf(w, "# TYPE lma_device_tokens_issued_total counter\nlma_device_tokens_issued_total %d\n", m.deviceTokensIssued.Load())
	fmt.Fprintf(w, "# TYPE lma_device_tokens_revoked_total counter\nlma_device_tokens_revoked_total %d\n", m.deviceTokensRevoked.Load())
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(p)
	r.bytes += n
	return n, err
}

func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	return h.Hijack()
}

// requestLogMiddleware emits structured request logs and updates low-cardinality
// metrics without ever logging Authorization headers, cookies, or query parameters.
func requestLogMiddleware(logger *slog.Logger, metrics *Metrics) func(http.Handler) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			reqID := r.Header.Get("X-Request-ID")
			if reqID == "" || len(reqID) > 64 {
				reqID = uuid.NewString()
			}
			w.Header().Set("X-Request-ID", reqID)
			rec := &statusRecorder{ResponseWriter: w}
			next.ServeHTTP(rec, r)
			status := rec.status
			if status == 0 {
				status = http.StatusOK
			}
			if metrics != nil {
				metrics.httpRequests.Add(1)
				if status >= 500 {
					metrics.httpServerErrors.Add(1)
				} else if status >= 400 {
					metrics.httpClientErrors.Add(1)
				}
			}
			// Avoid flooding logs with successful Kubernetes liveness/readiness probes;
			// still log them if they return an error status (>= 400).
			if (r.URL.Path == "/readyz" || r.URL.Path == "/healthz") && status < 400 {
				return
			}
			logger.Info("http_request",
				"request_id", reqID,
				"method", r.Method,
				"path", r.URL.Path,
				"status", status,
				"bytes", rec.bytes,
				"duration_ms", time.Since(start).Milliseconds(),
			)
		})
	}
}
