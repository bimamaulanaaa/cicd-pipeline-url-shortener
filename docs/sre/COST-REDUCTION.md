# Grafana Cloud Cost Reduction

> Living doc. Context: 2026-05-15 cost spike. Postmortem: [`docs/postmortems/2026-05-15-grafana-cloud-cost-spike.md`](../postmortems/2026-05-15-grafana-cloud-cost-spike.md).

## What happened

Bot path-enum scan on mentor-aform. Raw URL paths went into `path` label on `http_request_duration_seconds_bucket`. ~15k unique paths = millions of new series. Shared Grafana Cloud tenant = whole cohort paid.

---

## The Problem

- Uncontrollable metrics go to Grafana Cloud — no filter at Alloy.
- High cardinality from app metrics — under attack, sends too many series.
- No budget warning or auto-stop — bill spiked silently.
- EC2 security group weak — bot reached app freely.
- No rate limiting on the instance.
- App code emits high-cardinality labels (raw path).

---

## The Solution

### Filter scraping data at Alloy

**Already done** (`deploy/alloy/stateless.alloy:102-116`):
```alloy
prometheus.relabel "app" {
  rule {
    source_labels = ["path"]
    regex         = "^(|/|/shorten|/:code|/qr/:code|/api/stats/:code|/stats/:code)$"
    action        = "keep"
  }
  rule {
    source_labels = ["__name__", "quantile"]
    separator     = ";"
    regex         = "go_gc_duration_seconds;.+"
    action        = "drop"
  }
}
```
Plus drops on stateful side: `pg_replication_*` (`stateful.alloy:110-117`), `redis_cluster_*|replication_*|sentinel_*` (`stateful.alloy:141-148`), `erlang_vm_*` (`stateful.alloy:169-176`).

**To add** — extend `prometheus.relabel "app"`:
```alloy
// Collapse status codes 100-599 → 1xx-5xx.
rule {
  source_labels = ["status_code"]
  regex         = "([1-5])[0-9][0-9]"
  target_label  = "status_code"
  replacement   = "${1}xx"
  action        = "replace"
}

// Force team="urlshortener" even if app emits its own.
rule {
  target_label = "team"
  replacement  = "urlshortener"
  action       = "replace"
}
```

### Audit app cardinality

**Already done** (`internal/monitoring/middleware.go:25-31`):
```go
path := c.FullPath()
if _, skip := pathsSkippedFromMetrics[path]; skip {
  return
}
if path == "" {
  path = "unknown"
}
```
`c.FullPath()` returns matched route template (low cardinality). Bot 404s collapse into `path="unknown"`.

**To add** — explicit known-routes set so unknown paths route through one bucket regardless of upstream changes:
```go
var knownRoutes = map[string]struct{}{
  "/": {}, "/shorten": {}, "/:code": {},
  "/qr/:code": {}, "/api/stats/:code": {}, "/stats/:code": {},
}

if _, ok := knownRoutes[path]; !ok {
  path = "other"
}
```

### Budget warning + alerts

**Already done:** none.

**To add:**
- Grafana Cloud billing alerts (UI: Billing → Usage → Alerts).
- PromQL self-alert:
  ```promql
  sum(scrape_samples_post_metric_relabeling{team="urlshortener"}) > 100000
  ```

### Security checklist

**Already done:** GC API token rotated post-spike. Nothing else.

**To add** (Nginx is the edge, no ALB/WAF):
```nginx
limit_req_zone $binary_remote_addr zone=general:10m rate=10r/s;
limit_req_zone $binary_remote_addr zone=write:10m rate=10r/m;

server {
  limit_req zone=general burst=20 nodelay;
  limit_req_status 429;

  location = /shorten { limit_req zone=write burst=5 nodelay; proxy_pass http://127.0.0.1:8080; }
  location ~ ^/(wp-login|wp-admin|\.env|\.git) { return 444; }
}
```
Plus: SSH bastion/SSM only, UFW default deny, fail2ban on Nginx logs, IAM least-privilege.

### Reduce DPM (scrape interval)

**Already done:**
- Stateful all jobs (host, pg, redis, rabbitmq) = 30s (`stateful.alloy`).
- Stateless host = 30s, app = 15s (`stateless.alloy:71, 81`).

**To add** — per-env scrape interval for stateless app only. Render in `scripts/monitoring/alloy-stateless.sh`:
```bash
SCRAPE_INTERVAL=$([[ "$ENV" == "prod" ]] && echo "15s" || echo "60s")
```

### Logs cost (bonus)

**Already done** (`stateless.alloy:199-202`):
```alloy
stage.drop {
  expression          = "\"(GET|HEAD) /(health|metrics)(\\?[^\"]*)? HTTP/[0-9.]+\""
  drop_counter_reason = "nginx_health_probe"
}
```
Plus `level` shipped as `structured_metadata` (not stream label) on all services — prevents stream multiplication.

**To add** — same pattern for honeypot probe lines:
```alloy
stage.drop {
  expression          = "\"(GET|POST|HEAD) /(\\.env|\\.git|wp-login|wp-admin|phpmyadmin)"
  drop_counter_reason = "nginx_honeypot_probe"
}
```

---

## Action Items

- Extend `prometheus.relabel "app"` with status_code + team rules.
- Add `knownRoutes` map to `PrometheusMiddleware`.
- Turn on Grafana Cloud billing alerts.
- Add `limit_req_zone` + honeypot blocks to Nginx; install fail2ban.
- Template `scrape_interval` per env in `alloy-stateless.sh`.
- Add honeypot `stage.drop` to nginx Loki pipeline.
- POC self-hosted VictoriaMetrics suite, compare vs managed bill.
- Ask mentor about per-group Grafana Cloud free tier.

---

## Alternatives surveyed

| Option                   | Effort | Saving | Notes                                      |
|--------------------------|--------|--------|--------------------------------------------|
| Cardinality fix          | Low    | 50-90% | Already started. Cheapest, biggest impact. |
| Grafana Adaptive Metrics | Low    | 20-50% | UI toggle on Grafana Cloud Pro.            |
| OTel tail sampling       | Med    | 60-95% | Trace volume only.                         |
| Per-group free tier      | Low    | 100%   | Mentor policy ask, not engineering.        |
| VictoriaMetrics self-host| High   | varies | Single-binary, 4-5x less RAM than Prom.    |
| SigNoz / ClickStack      | High   | ~45%   | Full stack swap, unified ClickHouse.       |
| Datadog / New Relic      | High   | none   | More expensive. Skip.                      |

---

## Decision Log

- 2026-05-19 — Doc started. Root cause = bot scan on mentor-aform, shared-tenant bill spike.
- 2026-05-19 — Each solution now shows "Already done" (with code refs + line numbers) vs "To add" (snippet) — makes gap explicit.
- 2026-05-19 — Formal postmortem filed at [`docs/postmortems/2026-05-15-grafana-cloud-cost-spike.md`](../postmortems/2026-05-15-grafana-cloud-cost-spike.md). Merged investigator's incident-details writeup (SG `0.0.0.0/0` entry vector, $6.69K overage, 930k peak series) with this doc's cardinality root cause. Scoped cohort-wide (10 groups, shared Grafana Cloud tenant) rather than urlshortener-only. Corrected investigator's draft references to "load balancer" and "WAF" — cohort baseline has neither; edge is Nginx-on-instance.

---

## Sources

- [Grafana Alternatives 2026 — SigNoz](https://signoz.io/blog/grafana-alternatives/)
- [Prometheus vs VictoriaMetrics vs Mimir 2026 — PkgPulse](https://www.pkgpulse.com/guides/prometheus-vs-victoriametrics-vs-grafana-mimir-metrics-2026)
- [OTel Cost Reduction 60-95% — OpenObserve](https://openobserve.ai/blog/opentelemetry-cost-reduction/)
- [Grafana Adaptive Metrics](https://grafana.com/products/cloud/metrics/prometheus-cardinality-optimization/)
- [High Cardinality Prometheus — Last9](https://last9.io/blog/how-to-manage-high-cardinality-metrics-in-prometheus/)
