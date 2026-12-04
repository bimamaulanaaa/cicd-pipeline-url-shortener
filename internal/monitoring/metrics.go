// Package monitoring exposes Prometheus metrics for the URL shortener.
//
// The metric set is intentionally small and shaped for Grafana Mimir scrape
// via Grafana Alloy. Three series form the RED triplet:
//
//	http_requests_total          — throughput, labeled by path/method/status.
//	http_request_duration_seconds — latency, histogram (aggregable across pods).
//	http_request_errors_total    — error count, labeled by path/method.
//
// A DB pool saturation collector is also registered when RegisterDBStats is
// called (from main.go after the DB connection is established). It exposes:
//
//	db_pool_open_connections     — gauge: current open connections.
//	db_pool_in_use_connections   — gauge: connections executing a query.
//	db_pool_wait_count_total     — counter: cumulative blocked connection requests.
//
// Path labels use the Gin matched route (c.FullPath()) to keep cardinality
// bounded; raw URLs are never used as labels.
package monitoring

import (
	"database/sql"
	"strconv"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	// HTTPRequestsTotal — throughput counter. Sum/rate this for RPS.
	HTTPRequestsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "http_requests_total",
		Help: "Total HTTP requests served, labeled by route, method, and status code.",
	}, []string{"path", "method", "status_code"})

	// HTTPRequestDurationSeconds — latency histogram. Use histogram_quantile()
	// in PromQL to derive p50/p90/p99 across instances.
	HTTPRequestDurationSeconds = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "http_request_duration_seconds",
		Help:    "HTTP request latency in seconds, labeled by route and method.",
		Buckets: prometheus.DefBuckets, // 5ms ... 10s
	}, []string{"path", "method"})

	// HTTPRequestErrorsTotal — error counter (status >= 400). Convenience for
	// dashboards; equivalent to a rate() over the >=400 slice of the total.
	HTTPRequestErrorsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "http_request_errors_total",
		Help: "Total HTTP responses with status >= 400, labeled by route and method.",
	}, []string{"path", "method"})

	// URLClicksTotal — monotonic counter of successful short-link redirects.
	// Label-less to keep cardinality flat (no per-short_code series). Derive
	// "clicks in a window" with sum(increase(url_clicks_total[$__range])); never
	// read the raw value for a period and never reset it — increase() is
	// reset-aware across deploys. Denominator for the cost-per-click panel.
	URLClicksTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "url_clicks_total",
		Help: "Total successful short-link redirects (clicks).",
	})
)

// RecordClick increments the clicks counter. Call on each successful redirect.
func RecordClick() { URLClicksTotal.Inc() }

// RecordRequest updates the RED triplet after a request finishes.
func RecordRequest(path, method string, statusCode int, duration float64) {
	HTTPRequestsTotal.WithLabelValues(path, method, strconv.Itoa(statusCode)).Inc()
	HTTPRequestDurationSeconds.WithLabelValues(path, method).Observe(duration)

	if statusCode >= 400 {
		HTTPRequestErrorsTotal.WithLabelValues(path, method).Inc()
	}
}

// ── DB pool saturation metrics ────────────────────────────────────────────────

// dbStatsCollector implements prometheus.Collector for sql.DBStats. It is
// registered once via RegisterDBStats and polled at every Prometheus scrape.
type dbStatsCollector struct {
	db             *sql.DB
	openConns      *prometheus.Desc
	inUseConns     *prometheus.Desc
	waitCountTotal *prometheus.Desc
}

// RegisterDBStats registers a Prometheus collector that exposes sql.DB pool
// saturation metrics. Call once after the database connection is established.
// Safe to call multiple times (second call is a no-op — registration error is
// silently swallowed because promauto panics but this collector is registered
// manually to allow idempotent calls in tests).
func RegisterDBStats(db *sql.DB) {
	c := &dbStatsCollector{
		db: db,
		openConns: prometheus.NewDesc(
			"db_pool_open_connections",
			"Current number of open connections in the Postgres pool (idle + in-use).",
			nil, nil,
		),
		inUseConns: prometheus.NewDesc(
			"db_pool_in_use_connections",
			"Number of connections currently executing a query.",
			nil, nil,
		),
		waitCountTotal: prometheus.NewDesc(
			"db_pool_wait_count_total",
			"Cumulative number of times a goroutine blocked waiting for a free connection.",
			nil, nil,
		),
	}
	// Ignore already-registered error so this is safe to call in tests that
	// share the default registry.
	_ = prometheus.DefaultRegisterer.Register(c)
}

func (c *dbStatsCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.openConns
	ch <- c.inUseConns
	ch <- c.waitCountTotal
}

func (c *dbStatsCollector) Collect(ch chan<- prometheus.Metric) {
	s := c.db.Stats()
	ch <- prometheus.MustNewConstMetric(c.openConns, prometheus.GaugeValue, float64(s.OpenConnections))
	ch <- prometheus.MustNewConstMetric(c.inUseConns, prometheus.GaugeValue, float64(s.InUse))
	ch <- prometheus.MustNewConstMetric(c.waitCountTotal, prometheus.CounterValue, float64(s.WaitCount))
}
