package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"
)

type Metrics struct {
	httpRequestsTotal       *prometheus.CounterVec
	httpRequestDuration     *prometheus.HistogramVec
	cacheHitsTotal          prometheus.Counter
	cacheMissesTotal        prometheus.Counter
	rateLimitDeniedTotal    prometheus.Counter
	ordersCreatedTotal      prometheus.Counter
	idempotencyReplaysTotal prometheus.Counter
	authFailuresTotal       prometheus.Counter
}

func New() *Metrics {
	m := &Metrics{
		httpRequestsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "orders_http_requests_total",
			Help: "Total HTTP requests.",
		}, []string{"method", "route", "status"}),
		httpRequestDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "orders_http_request_duration_seconds",
			Help:    "HTTP request latency in seconds.",
			Buckets: prometheus.DefBuckets,
		}, []string{"method", "route", "status"}),
		cacheHitsTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "orders_cache_hits_total",
			Help: "Order cache hits.",
		}),
		cacheMissesTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "orders_cache_misses_total",
			Help: "Order cache misses.",
		}),
		rateLimitDeniedTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "orders_rate_limit_denied_total",
			Help: "Requests denied by rate limiting.",
		}),
		ordersCreatedTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "orders_created_total",
			Help: "Newly created orders.",
		}),
		idempotencyReplaysTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "orders_idempotency_replays_total",
			Help: "Replayed idempotent order create requests.",
		}),
		authFailuresTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "orders_auth_failures_total",
			Help: "Failed auth attempts.",
		}),
	}

	prometheus.MustRegister(
		m.httpRequestsTotal,
		m.httpRequestDuration,
		m.cacheHitsTotal,
		m.cacheMissesTotal,
		m.rateLimitDeniedTotal,
		m.ordersCreatedTotal,
		m.idempotencyReplaysTotal,
		m.authFailuresTotal,
	)

	return m
}

func (m *Metrics) HTTPMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder := newStatusRecorder(w)
		start := time.Now()
		next.ServeHTTP(recorder, r)
		duration := time.Since(start).Seconds()

		route := "unknown"
		if rc := chi.RouteContext(r.Context()); rc != nil {
			if pattern := rc.RoutePattern(); pattern != "" {
				route = pattern
			}
		}

		status := strconv.Itoa(recorder.Status())
		m.httpRequestsTotal.WithLabelValues(r.Method, route, status).Inc()
		m.httpRequestDuration.WithLabelValues(r.Method, route, status).Observe(duration)
	})
}

func (m *Metrics) CacheHit() {
	m.cacheHitsTotal.Inc()
}

func (m *Metrics) CacheMiss() {
	m.cacheMissesTotal.Inc()
}

func (m *Metrics) RateLimitDenied() {
	m.rateLimitDeniedTotal.Inc()
}

func (m *Metrics) OrderCreated() {
	m.ordersCreatedTotal.Inc()
}

func (m *Metrics) IdempotencyReplay() {
	m.idempotencyReplaysTotal.Inc()
}

func (m *Metrics) AuthFailure() {
	m.authFailuresTotal.Inc()
}

type statusRecorder struct {
	http.ResponseWriter
	statusCode int
}

func newStatusRecorder(w http.ResponseWriter) *statusRecorder {
	return &statusRecorder{ResponseWriter: w, statusCode: http.StatusOK}
}

func (r *statusRecorder) WriteHeader(code int) {
	r.statusCode = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Status() int {
	return r.statusCode
}
