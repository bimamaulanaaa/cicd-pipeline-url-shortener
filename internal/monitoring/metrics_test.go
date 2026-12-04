package monitoring

import (
	"database/sql"
	"strings"
	"testing"

	_ "github.com/lib/pq"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestRecordRequest_IncrementsTotal(t *testing.T) {
	before := testutil.ToFloat64(HTTPRequestsTotal.WithLabelValues("/incr-total", "GET", "200"))
	RecordRequest("/incr-total", "GET", 200, 0.05)
	after := testutil.ToFloat64(HTTPRequestsTotal.WithLabelValues("/incr-total", "GET", "200"))
	if got := after - before; got != 1 {
		t.Fatalf("http_requests_total: expected +1, got %v", got)
	}
}

func TestRecordRequest_4xxIncrementsErrors(t *testing.T) {
	before := testutil.ToFloat64(HTTPRequestErrorsTotal.WithLabelValues("/incr-4xx", "POST"))
	RecordRequest("/incr-4xx", "POST", 400, 0.1)
	after := testutil.ToFloat64(HTTPRequestErrorsTotal.WithLabelValues("/incr-4xx", "POST"))
	if got := after - before; got != 1 {
		t.Fatalf("http_request_errors_total (4xx): expected +1, got %v", got)
	}
}

func TestRecordRequest_5xxIncrementsErrors(t *testing.T) {
	before := testutil.ToFloat64(HTTPRequestErrorsTotal.WithLabelValues("/incr-5xx", "POST"))
	RecordRequest("/incr-5xx", "POST", 500, 0.2)
	after := testutil.ToFloat64(HTTPRequestErrorsTotal.WithLabelValues("/incr-5xx", "POST"))
	if got := after - before; got != 1 {
		t.Fatalf("http_request_errors_total (5xx): expected +1, got %v", got)
	}
}

func TestRecordRequest_399NotAnError(t *testing.T) {
	before := testutil.ToFloat64(HTTPRequestErrorsTotal.WithLabelValues("/incr-399", "GET"))
	RecordRequest("/incr-399", "GET", 399, 0.01)
	after := testutil.ToFloat64(HTTPRequestErrorsTotal.WithLabelValues("/incr-399", "GET"))
	if got := after - before; got != 0 {
		t.Fatalf("http_request_errors_total (399): expected unchanged, got +%v", got)
	}
}

func TestDBStatsCollector_DescribeEmitsThreeDescs(t *testing.T) {
	db, err := sql.Open("postgres", "host=127.0.0.1 port=1 dbname=x sslmode=disable")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	c := &dbStatsCollector{
		db:             db,
		openConns:      prometheus.NewDesc("test_open_conns", "open", nil, nil),
		inUseConns:     prometheus.NewDesc("test_in_use_conns", "in use", nil, nil),
		waitCountTotal: prometheus.NewDesc("test_wait_count_total", "wait", nil, nil),
	}

	ch := make(chan *prometheus.Desc, 3)
	c.Describe(ch)
	close(ch)

	count := 0
	for range ch {
		count++
	}
	if count != 3 {
		t.Errorf("expected 3 descs, got %d", count)
	}
}

func TestDBStatsCollector_CollectExposesGaugesAndCounter(t *testing.T) {
	db, err := sql.Open("postgres", "host=127.0.0.1 port=1 dbname=x sslmode=disable")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	reg := prometheus.NewRegistry()
	c := &dbStatsCollector{
		db:             db,
		openConns:      prometheus.NewDesc("test2_open", "", nil, nil),
		inUseConns:     prometheus.NewDesc("test2_inuse", "", nil, nil),
		waitCountTotal: prometheus.NewDesc("test2_wait", "", nil, nil),
	}
	reg.MustRegister(c)

	got, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 metric families, got %d", len(got))
	}

	// Names should match the descs we registered.
	names := make([]string, 0, 3)
	for _, m := range got {
		names = append(names, m.GetName())
	}
	want := "test2_inuse,test2_open,test2_wait"
	joined := strings.Join(names, ",")
	if !strings.Contains(joined, "test2_open") ||
		!strings.Contains(joined, "test2_inuse") ||
		!strings.Contains(joined, "test2_wait") {
		t.Errorf("missing metric names in %s (want subset of %s)", joined, want)
	}
}

func TestRegisterDBStats_IdempotentOnRepeatCalls(t *testing.T) {
	db, err := sql.Open("postgres", "host=127.0.0.1 port=1 dbname=x sslmode=disable")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	// First call registers; second must silently swallow the duplicate.
	RegisterDBStats(db)
	RegisterDBStats(db)
}

func TestRecordRequest_HistogramObserves(t *testing.T) {
	before := testutil.CollectAndCount(HTTPRequestDurationSeconds, "http_request_duration_seconds")
	RecordRequest("/incr-hist", "GET", 200, 0.123)
	RecordRequest("/incr-hist", "GET", 200, 0.456)
	after := testutil.CollectAndCount(HTTPRequestDurationSeconds, "http_request_duration_seconds")
	if after <= before {
		t.Fatalf("histogram series count should grow, got before=%d after=%d", before, after)
	}
}
