# SLO Definitions — URL Shortener

This document is the authoritative source for Service Level Indicators (SLIs),
Service Level Objectives (SLOs), and error budget policy for the url-shortener
service. Review quarterly or after any significant traffic change.

---

## 1. User-facing SLIs

### 1.1 Redirect availability

What the user experiences: clicking a short link returns the original URL
(HTTP 301 or 302) rather than an error.

```
SLI = (total redirect requests - redirect 5xx responses) / total redirect requests
```

PromQL (30-day window, production):
```promql
(
  sum(increase(http_requests_total{path="/:code", env="prod"}[30d]))
  -
  sum(increase(http_requests_total{path="/:code", status_code=~"5..", env="prod"}[30d]))
)
/
sum(increase(http_requests_total{path="/:code", env="prod"}[30d]))
```

### 1.2 Redirect latency

What the user experiences: the redirect responds within 500 ms at p99.

```
SLI = fraction of redirect requests that complete in < 500 ms
```

PromQL:
```promql
sum(rate(http_request_duration_seconds_bucket{path="/:code", le="0.5", env="prod"}[30d]))
/
sum(rate(http_request_duration_seconds_count{path="/:code", env="prod"}[30d]))
```

### 1.3 Shorten success rate

What the user experiences: POST /shorten returns a short code (201) rather
than an error. Excludes 400 Bad Request (client error, not service failure) and
429 Too Many Requests (intentional rate limiting).

```
SLI = (shorten requests - shorten 5xx responses) / (shorten requests - shorten 4xx responses)
```

PromQL:
```promql
(
  sum(increase(http_requests_total{path="/shorten", env="prod"}[30d]))
  -
  sum(increase(http_requests_total{path="/shorten", status_code=~"5..", env="prod"}[30d]))
)
/
(
  sum(increase(http_requests_total{path="/shorten", env="prod"}[30d]))
  -
  sum(increase(http_requests_total{path="/shorten", status_code=~"4..", env="prod"}[30d]))
)
```

### 1.4 QR code availability

What the user experiences: GET /qr/:code returns a redirect to a presigned S3
URL (302) rather than an error.

```
SLI = (qr requests - qr 5xx responses) / qr requests
```

PromQL:
```promql
(
  sum(increase(http_requests_total{path="/qr/:code", env="prod"}[30d]))
  -
  sum(increase(http_requests_total{path="/qr/:code", status_code=~"5..", env="prod"}[30d]))
)
/
sum(increase(http_requests_total{path="/qr/:code", env="prod"}[30d]))
```

---

## 2. SLO Targets

| SLI | prod target | staging target | dev target |
|-----|-------------|----------------|------------|
| Redirect availability | **99.9%** | 99.5% | 99% |
| Redirect latency p99 < 500 ms | **99.5%** | 99% | 98% |
| Shorten success rate | **99.5%** | 99% | 98% |
| QR availability | **99%** | 98% | 95% |

### Why these targets

- **Redirect** is the core user journey. 99.9% allows ~43 minutes of downtime
  per 30 days and is achievable with a single stateless host plus the Redis
  cache fallback path.
- **Shorten** is write-path only. Slightly lower target (99.5%) because it
  touches Postgres, Redis, RabbitMQ, and S3 in sequence — more failure modes.
- **QR** depends on S3 availability. 99% reflects that S3 presign failures are
  non-fatal and the core redirect still works when QR is unavailable.
- **Latency** target (500 ms p99) covers cache misses that fall back to
  Postgres. Normal cache-hit latency should be < 20 ms.

---

## 3. Error Budgets (production, 30-day rolling window)

| SLI | Target | Budget (minutes/30d) | Budget (requests at 10 RPS) |
|-----|--------|----------------------|-----------------------------|
| Redirect availability | 99.9% | 43.2 min | ~26,000 requests |
| Redirect latency | 99.5% | 216 min | ~130,000 requests |
| Shorten success rate | 99.5% | 216 min | (lower volume) |
| QR availability | 99% | 432 min | (lower volume) |

---

## 4. Burn Rate Thresholds and Alert Policy

### 4.1 Concept

A burn rate multiplier N means the error budget is being consumed N times
faster than the SLO window allows. At burn rate 1 you exactly hit your budget
at the end of 30 days. Multi-window alerting reduces both false positives
(short spikes) and detection latency.

### 4.2 Alert tiers (redirect availability, primary SLO)

| Alert name | Burn rate (1h window) | Also requires (5m window) | Response | Consumes budget in |
|---|---|---|---|---|
| Redirect SLO fast burn | > 14.4x | > 14.4x | Page on-call immediately | ~2 hours |
| Redirect SLO medium burn | > 6x | > 6x | Page on-call immediately | ~5 hours |
| Redirect SLO slow burn | > 3x over 6h | > 1x over 30m | Create ticket, fix within shift | ~5 days |
| Redirect SLO budget low | remaining budget < 10% | — | Team discussion, freeze risky changes | — |

PromQL for fast-burn alert expression (1h window at 14.4x, error ratio for 99.9% SLO):
```promql
sum(rate(http_requests_total{path="/:code", status_code=~"5..", env="prod"}[1h]))
/
sum(rate(http_requests_total{path="/:code", env="prod"}[1h]))
> (14.4 * 0.001)
```

And the 5-minute confirmation window:
```promql
sum(rate(http_requests_total{path="/:code", status_code=~"5..", env="prod"}[5m]))
/
sum(rate(http_requests_total{path="/:code", env="prod"}[5m]))
> (14.4 * 0.001)
```

Both expressions must be true simultaneously (use AND in Grafana alert conditions).

### 4.3 Error budget policy

| Budget remaining | Action |
|---|---|
| > 50% | Normal feature development pace |
| 25–50% | Review recent change risk; require rollback plan for deploys |
| 10–25% | Require SRE sign-off for production deploys |
| < 10% | **Feature freeze** on high-risk changes; SRE team meets to discuss remediation |
| 0% | Incident response mode; no feature deploys until budget restores above 10% |

### 4.4 Budget tracking cadence

- **Weekly**: engineering lead reviews current burn rate in Grafana (panel §3.2).
- **Monthly**: team reviews 30-day budget consumption, adjusts SLO targets if
  necessary, and reviews open action items from postmortems.

---

## 5. Measurement Notes

- Metrics source: `http_requests_total` counter with `path`, `status_code`, and
  `env` labels. Scraped by Grafana Alloy from `:9091/metrics` every 15 seconds.
- The `path` label uses `c.FullPath()` (Gin matched route), so `/:code` covers
  all short-code redirects without unbounded cardinality.
- 404 responses on `/:code` (unknown short code) are **excluded** from the error
  budget — they are expected client errors, not service failures. The SLI
  denominator includes them but 404 responses do not increment
  `http_request_errors_total` only for the 5xx filter queries above. Note:
  `http_request_errors_total` counts all status >= 400; use the raw
  `http_requests_total{status_code=~"5.."}` for SLO calculations.
- Latency SLI uses the histogram bucket at `le="0.5"`. Ensure the bucket set in
  `internal/monitoring/metrics.go` includes a 0.5-second bucket (default
  Prometheus buckets include 0.5).
