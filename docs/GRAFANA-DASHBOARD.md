# Grafana Dashboard — URL Shortener

This doc is the build sheet for the project's Grafana dashboard. It lists
every panel we want on the board, the panel type, the datasource, the
exact query, and the visualization options to set. Follow it top to
bottom and you end up with a four-row dashboard that covers the RED
triplet for the app, USE for the hosts, log volume + level breakdown,
trace search, and Alloy self-health.

It assumes the three deploy/alloy pipelines from `deploy/alloy/` are
shipping data and that the standard label set is in place:

| Label     | Where it lives                            | Values                                   |
|-----------|-------------------------------------------|------------------------------------------|
| team      | metrics + logs + traces                   | `urlshortener` (constant — isolates from 9 other groups on the shared tenant) |
| service   | metrics + logs + traces                   | `url-shortener` (constant — 3-4 other groups share this value, so `team` must also be present on every query) |
| env       | metrics + logs + traces                   | `dev` \| `staging` \| `prod` (set from `ENV` host env var via `sys.env("ENV")` in Alloy; selected per-view via the `$env` dashboard variable) |
| role      | metrics + logs + traces                   | `stateless` (app server) \| `stateful` (DB/cache/queue host) |
| component | logs (stateful only)                      | `postgres` \| `redis` \| `rabbitmq`      |
| level     | logs (extracted by `loki.process`)        | `ERR`/`WRN`/`INF`/... (app), `info`/`warning`/... (rabbitmq), `LOG`/`ERROR`/... (postgres), `debug`/`notice`/... (redis) |
| instance  | metrics (scrape default — `<addr>:<port>`) | `127.0.0.1:9091` / `127.0.0.1:9100` / etc. Not human-friendly; filter on `role` instead. |

---

## 1. Setup

### 1.1 Datasources

Add three Grafana Cloud datasources (Connections -> Data sources). The
basic-auth username/password come from the same Grafana Cloud access
policy keys Alloy uses.

| Datasource UID | Type       | URL                                     |
|----------------|------------|-----------------------------------------|
| `prom`         | Prometheus | `${GC_PROM_URL}` (drop `/api/prom/push` suffix) |
| `loki`         | Loki       | `${GC_LOKI_URL}` (drop `/loki/api/v1/push` suffix) |
| `tempo`        | Tempo      | `${GC_TEMPO_URL}` (drop `/v1/traces` suffix) |

UIDs are referenced verbatim in every query below — match these or
search-and-replace the JSON when you import.

### 1.2 Dashboard-level variables

One dashboard covers all three environments via a template variable. Two
variables, in this order:

| Name   | Type      | Used as     | Default     | Refresh           | Hide       |
|--------|-----------|-------------|-------------|-------------------|------------|
| `team` | Constant  | `"$team"`   | `urlshortener`    | n/a (constant)    | Variable   |
| `env`  | Query     | `"$env"`    | `staging`   | On Dashboard Load | (none)     |

`team` is **hidden** (type `Variable` in "Show on dashboard") so it never
renders in the dashboard header — nobody can fat-finger it. `$team` resolves
to `urlshortener` in every query, giving us one place to change the identifier if
the team name ever changes. `env` is **visible** so you can flip between
`dev` / `staging` / `prod` from the dashboard header.

#### How to create `$team`

**Settings → Variables → New variable.**

| Field             | Value                                                        |
|-------------------|--------------------------------------------------------------|
| Variable type     | `Constant`                                                   |
| Name              | `team`                                                       |
| Label             | (leave blank)                                                |
| Value             | `urlshortener`                                                     |
| Show on dashboard | `Variable` (hides both the name and the value picker)        |

Click **Apply**. `$team` resolves to `urlshortener` in every query.

#### How to create `$env`

**Settings → Variables → New variable.**

| Field             | Value                                                        |
|-------------------|--------------------------------------------------------------|
| Variable type     | `Query`                                                      |
| Name              | `env`                                                        |
| Label             | `env`                                                        |
| Data source       | Your Prometheus DS (`prom`)                                  |
| Query type        | `Label values`                                               |
| Label             | `env`                                                        |
| Metric            | `up`                                                         |
| Label filters     | `team = $team`                                               |
| Sort              | `Alphabetical (asc)`                                         |
| Multi-value       | Off                                                          |
| Include All option| Off                                                          |
| Refresh           | `On Dashboard Load`                                          |
| Show on dashboard | `Label and value`                                            |
| Default           | `staging`                                                    |

Code-mode equivalent:

```promql
label_values(up{team="$team"}, env)
```

Anchor on `up` (not `http_requests_total`) so the dropdown populates the
moment Alloy starts shipping, even before the app serves a request.

**Don't bake `env="prod"` into alert seeds.** Leave alert expressions
un-scoped on env so one rule fires for every env; Alertmanager routes by
`env` label. Keep `team="urlshortener"` literal in alert expressions (alerts
don't resolve dashboard variables — they have to be self-contained).

**Verify the label exists before building the dashboard:**

```promql
count by (team) (up)                              // Prom — should show team="urlshortener"
```
```logql
sum by (team) (count_over_time({}[5m]))           // Loki — same check
```

If `team="urlshortener"` is missing, Alloy is not shipping with the
`external_labels` block applied. Stop and fix that before continuing.

---

## 2. Row layout

Four rows, top to bottom, collapsible:

1. **App metrics** — throughput (RPS), error rate, latency p50 / p95 / p99.
2. **App logs (Loki)** — recent application log stream, filterable.
3. **App traces (Tempo)** — trace search scoped to this service.
4. **Machine metrics** — CPU / memory (usage + total) / disk (usage,
   total, IO) / network IO, both `stateless` and `stateful` hosts.

Use one tag per row: `app`, `logs`, `traces`, `host`. Lets you collapse
everything except the row you care about.

Everything else from earlier drafts (uptime stat, status code mix, per-
route table, stateful service logs, Alloy self-mon, cross-env compare)
is intentionally **not** in this dashboard. Keep it lean — extra panels
slow the page load and don't get watched.

---

## 3. Row 1 — App metrics

### 3.1 Throughput (requests per second)

| Field           | Value |
|-----------------|-------|
| Type            | **Time series** |
| Datasource      | `prom` |
| Query A         | `sum(rate(http_requests_total{team="$team", env="$env"}[$__rate_interval]))` |
| Legend          | `total RPS` |
| Unit            | `reqps` |
| Min Y           | `0` |
| Stacking        | Off |
| Why time series | The trend matters more than the instantaneous number; a 5-minute climb beats a single stat. |

### 3.2 Error rate %

| Field         | Value |
|---------------|-------|
| Type          | **Stat** |
| Datasource    | `prom` |
| Query A       | `100 * sum(rate(http_request_errors_total{team="$team", env="$env"}[$__rate_interval])) / sum(rate(http_requests_total{team="$team", env="$env"}[$__rate_interval]))` |
| Unit          | `percent (0-100)` |
| Decimals      | `2` |
| Color mode    | Thresholds (background) |
| Thresholds    | green `0`, yellow `1`, red `5` |
| Why stat      | One number, big colour band — first thing your eye should hit on the page. |

### 3.3 Latency p50 / p95 / p99

| Field          | Value |
|----------------|-------|
| Type           | **Time series** (3 queries) |
| Datasource     | `prom` |
| Query A        | `histogram_quantile(0.50, sum by (le) (rate(http_request_duration_seconds_bucket{team="$team", env="$env"}[$__rate_interval])))` |
| Query B        | `histogram_quantile(0.95, sum by (le) (rate(http_request_duration_seconds_bucket{team="$team", env="$env"}[$__rate_interval])))` |
| Query C        | `histogram_quantile(0.99, sum by (le) (rate(http_request_duration_seconds_bucket{team="$team", env="$env"}[$__rate_interval])))` |
| Legends        | `p50`, `p95`, `p99` |
| Unit           | `seconds (s)` |
| Why time series| Three quantiles overlaid show whether the long tail is moving independently of the median — the textbook signal for a regression. |
| Caveat         | `prometheus.DefBuckets` tops out at 10s; any quantile that crosses the top bucket clamps to `+Inf`. If p99 starts riding the ceiling, widen the histogram bucket set in `internal/monitoring/metrics.go` rather than chasing it on the dashboard. |

### 3.4 DB pool saturation

| Field         | Value |
|---------------|-------|
| Type          | **Time series** |
| Datasource    | `prom` |
| Query A       | `db_pool_in_use_connections{team="$team", env="$env"} / db_pool_open_connections{team="$team", env="$env"} * 100` |
| Legend        | `pool used %` |
| Unit          | `percent (0-100)` |
| Max Y         | `100` |
| Min Y         | `0` |
| Thresholds    | yellow `70`, red `85` |
| Why           | DB pool exhaustion starves the redirect path. `db_pool_in_use_connections` and `db_pool_open_connections` are emitted by the `RegisterDBStats` collector in `internal/monitoring/metrics.go`. A ratio above 85% triggers the alert in §10.5. |

### 3.5 Goroutine count

| Field         | Value |
|---------------|-------|
| Type          | **Time series** |
| Datasource    | `prom` |
| Query A       | `go_goroutines{team="$team", env="$env", job="url-shortener"}` |
| Legend        | `goroutines` |
| Unit          | `short` |
| Min Y         | `0` |
| Why           | A steady climb in goroutine count indicates a leak (e.g. blocked channel send, runaway consumer). Baseline is typically 20-50 at idle. The §10.5 alert fires above 500. |

### 3.6 GC pause p99

| Field         | Value |
|---------------|-------|
| Type          | **Stat** |
| Datasource    | `prom` |
| Query A       | `histogram_quantile(0.99, sum by (le) (rate(go_gc_duration_seconds_bucket{team="$team", env="$env", job="url-shortener"}[$__rate_interval])))` |
| Legend        | `GC p99` |
| Unit          | `seconds (s)` |
| Decimals      | `3` |
| Thresholds    | green `0`, yellow `0.01`, red `0.05` |
| Why stat      | GC pauses above ~10 ms are visible in p99 latency. Exposed by the Go runtime's built-in collector — no extra instrumentation needed. |

---

## 4. Row 2 — App logs (Loki)

### 4.1 Recent app logs

| Field           | Value |
|-----------------|-------|
| Type            | **Logs** |
| Datasource      | `loki` |
| Query           | `{team="$team", service="url-shortener", env="$env", role="stateless"}` |
| Wrap            | Yes |
| Show time       | Yes |
| Show labels     | No (default columns are fine) |
| Sort order      | Descending (newest first) |
| Why logs panel  | Tail of every line the app emits in the selected env. Filter by label first — e.g. add `, level=~"ERR\|WRN"` inside the stream selector — then narrow with substring line filters like `\|= "panic"`. Avoid `\|~` line regex; label matchers hit the index, line regex scans every chunk. |

**Filter helpers** (drop into the query box during triage; no panel edit needed):

| Want to see... | Add to query |
|----------------|--------------|
| Only errors / warnings | `, level=~"ERR\|WRN"` |
| Errors mentioning a keyword | `, level="ERR"} \|= "redis"` or `, level="ERR"} \|= "timeout"` (label match + substring filter beats line regex) |
| Only a specific path | `\|= "GET /api/links"` |
| Drop noisy access logs | `!= "200 OK"` |

### 4.2 Stateful service logs

| Field           | Value |
|-----------------|-------|
| Type            | **Logs** |
| Datasource      | `loki` |
| Query           | `{team="$team", service="url-shortener", env="$env", role="stateful"}` |
| Wrap            | Yes |
| Show time       | Yes |
| Show labels     | No |
| Sort order      | Descending |
| Why logs panel  | Single stream covering postgres, redis, and rabbitmq on the stateful host. Narrow by component: add `, component="postgres"` (or `redis` / `rabbitmq`) and optionally filter by level. |

**Stateful filter helpers:**

| Want to see... | Add to query |
|----------------|--------------|
| Postgres only | `, component="postgres"` |
| Redis only | `, component="redis"` |
| RabbitMQ only | `, component="rabbitmq"` |
| Postgres errors/fatals | `, component="postgres", level=~"ERROR\|FATAL\|PANIC"` |
| RabbitMQ errors | `, component="rabbitmq", level=~"error\|critical"` |

### 4.3 Nginx access / error logs

| Field           | Value |
|-----------------|-------|
| Type            | **Logs** |
| Datasource      | `loki` |
| Query           | `{team="$team", service="url-shortener", env="$env", role="stateless", component="nginx"}` |
| Wrap            | Yes |
| Show time       | Yes |
| Show labels     | No |
| Sort order      | Descending |
| Why logs panel  | Nginx access and error logs from the stateless host. The `component="nginx"` label is set by the `loki.source.journal "nginx"` component in `deploy/alloy/stateless.alloy`. Filter with substring matchers: `\|= "error"` for error lines, `\|= " 5"` for 5xx responses in access logs. Prefer `\|=` (substring, indexed) over `\|~` (regex, scans every line). |

---

## 5. Row 3 — App traces (Tempo)

### 5.1 Trace search

| Field        | Value |
|--------------|-------|
| Type         | **Traces** (search panel) |
| Datasource   | `tempo` |
| Query type   | `Search` |
| Service name | `url-shortener` |
| Tags         | `team=urlshortener`, `env=dev` (literal — substitute `staging`/`prod` on those dashboards). Add `http.status_code=5xx` for an error filter when triaging. |
| Limit        | `20` (latest 20 traces matching the filter) |
| Why          | One click takes you from a latency spike on §3.3 into the slowest actual span. If TraceQL metrics-generator is enabled on your Tempo, you can also click "Service Graph" in the Tempo Explore view for the dependency map. |

**Data-link from §3.3 latency → Tempo (optional but worth it):**

In the latency panel (§3.3) → **Field overrides → Data links** → Add:

```text
Title: Open in Tempo
URL:   /explore?orgId=1&left=%7B"datasource":"tempo","queries":%5B%7B"queryType":"search","serviceName":"url-shortener","tags":"team=urlshortener,env=dev"%7D%5D%7D
```

Now clicking a p99 spike opens the matching trace search in Explore.

---

## 6. Row 4 — Machine metrics

All queries return one series per `role` (`stateless` and `stateful`).
Set legends to `{{role}}` so you see the host kind, not address:port.

### 6.1 CPU usage %

| Field         | Value |
|---------------|-------|
| Type          | **Time series** |
| Datasource    | `prom` |
| Query A       | `100 * (1 - avg by (role) (rate(node_cpu_seconds_total{team="$team", mode="idle", env="$env"}[$__rate_interval])))` |
| Legend        | `{{role}}` |
| Unit          | `percent (0-100)` |
| Max Y         | `100` |
| Min Y         | `0` |

### 6.2 Memory usage %

| Field        | Value |
|--------------|-------|
| Type         | **Time series** |
| Datasource   | `prom` |
| Query A      | `100 * (1 - (node_memory_MemAvailable_bytes{team="$team", env="$env"} / node_memory_MemTotal_bytes{team="$team", env="$env"}))` |
| Legend       | `{{role}}` |
| Unit         | `percent (0-100)` |
| Max Y        | `100` |
| Min Y        | `0` |

### 6.3 Memory total

| Field        | Value |
|--------------|-------|
| Type         | **Stat** |
| Datasource   | `prom` |
| Query A      | `node_memory_MemTotal_bytes{team="$team", env="$env"}` |
| Legend       | `{{role}}` |
| Unit         | `bytes(IEC)` |
| Reduce       | `Last *` |
| Why stat     | One tile per host showing total RAM. Doesn't move — useful as a sanity check that you provisioned what you think you provisioned. |

### 6.4 Disk usage % (root filesystem)

| Field         | Value |
|---------------|-------|
| Type          | **Bar gauge** |
| Datasource    | `prom` |
| Query A       | `100 * (1 - (node_filesystem_avail_bytes{team="$team", env="$env", mountpoint="/"} / node_filesystem_size_bytes{team="$team", env="$env", mountpoint="/"}))` |
| Legend        | `{{role}}` |
| Unit          | `percent (0-100)` |
| Thresholds    | green `0`, yellow `70`, red `85` |
| Why bar gauge | One bar per host with a threshold-driven colour band — the shape a bar gauge renders cleanly. |
| Note          | Alloy is configured (`deploy/alloy/*.alloy`, `filesystem { mount_points_exclude = "^/.+$" }`) to ship only `/` filesystem samples. The `mountpoint="/"` filter is defensive — if you later widen the Alloy filter, this panel still only shows `/`. |

### 6.5 Disk total (root filesystem)

| Field        | Value |
|--------------|-------|
| Type         | **Stat** |
| Datasource   | `prom` |
| Query A      | `node_filesystem_size_bytes{team="$team", env="$env", mountpoint="/"}` |
| Legend       | `{{role}}` |
| Unit         | `bytes(IEC)` |
| Reduce       | `Last *` |
| Why stat     | One tile per host showing root-disk size. Pair with §6.4 for absolute headroom in GB. |

### 6.6 Disk I/O (read + write)

| Field        | Value |
|--------------|-------|
| Type         | **Time series** |
| Datasource   | `prom` |
| Query A      | `sum by (role) (rate(node_disk_read_bytes_total{team="$team", env="$env"}[$__rate_interval]))` |
| Query B      | `sum by (role) (rate(node_disk_written_bytes_total{team="$team", env="$env"}[$__rate_interval]))` |
| Legend       | `{{role}} read`, `{{role}} write` |
| Unit         | `bytes/sec(IEC)` |
| Min Y        | `0` |
| Why          | Disk read/write bandwidth per host. Spikes during deploys, batch jobs, or DB compactions. `diskstats` collector is enabled in `prometheus.exporter.unix`. |

### 6.7 Network I/O (rx + tx)

| Field        | Value |
|--------------|-------|
| Type         | **Time series** |
| Datasource   | `prom` |
| Query A      | `sum by (role) (rate(node_network_receive_bytes_total{team="$team", env="$env", device!~"lo\|docker.*\|veth.*"}[$__rate_interval]))` |
| Query B      | `sum by (role) (rate(node_network_transmit_bytes_total{team="$team", env="$env", device!~"lo\|docker.*\|veth.*"}[$__rate_interval]))` |
| Legend       | `{{role}} rx`, `{{role}} tx` |
| Unit         | `bytes/sec(IEC)` |
| Min Y        | `0` |
| Why          | Excludes loopback, docker bridges, and veth pairs so you only see the public NIC. |

### 6.8 CPU core count

| Field        | Value |
|--------------|-------|
| Type         | **Stat** |
| Datasource   | `prom` |
| Query A      | `count by (role) (node_cpu_seconds_total{team="$team", env="$env", mode="idle"})` |
| Legend       | `{{role}}` |
| Unit         | `short` |
| Reduce       | `Last *` |
| Why stat     | One tile per host showing total logical CPU count. Stable number — sanity check on instance sizing. |

### 6.9 Uptime (days)

| Field        | Value |
|--------------|-------|
| Type         | **Stat** |
| Datasource   | `prom` |
| Query A      | `(time() - node_boot_time_seconds{team="$team", env="$env"}) / 86400` |
| Legend       | `{{role}}` |
| Unit         | `d` |
| Reduce       | `Last *` |
| Decimals     | `1` |
| Why stat     | Shows how long each host has been up since its last boot. Sudden drop to near-zero signals an unexpected reboot. Requires the `time` collector enabled in `prometheus.exporter.unix`. |

### 6.10 Swap usage %

| Field        | Value |
|--------------|-------|
| Type         | **Time series** |
| Datasource   | `prom` |
| Query A      | `100 * (1 - node_memory_SwapFree_bytes{team="$team", env="$env"} / node_memory_SwapTotal_bytes{team="$team", env="$env"})` |
| Legend       | `{{role}}` |
| Unit         | `percent (0-100)` |
| Max Y        | `100` |
| Min Y        | `0` |
| Why          | Swap pressure is an early signal of memory exhaustion before OOM kills. If swap is 0 bytes total the query returns NaN — harmless, just means no swap is configured on that host. |

### 6.11 Swap total bytes

| Field        | Value |
|--------------|-------|
| Type         | **Stat** |
| Datasource   | `prom` |
| Query A      | `node_memory_SwapTotal_bytes{team="$team", env="$env"}` |
| Legend       | `{{role}}` |
| Unit         | `bytes(IEC)` |
| Reduce       | `Last *` |
| Why stat     | Pair with §6.10. If swap total is 0 it means the host has no swap configured, which makes §6.10 uninformative. |

---

## 7. Panel-type cheat sheet

| What you're showing                       | Use                  | Don't use            |
|-------------------------------------------|----------------------|----------------------|
| Trend of one or more series over time     | Time series          | Stat                 |
| One number with a colour band             | Stat                 | Gauge (steals space) |
| One number that has a clear ceiling       | Gauge                | Stat                 |
| Distribution across histogram buckets     | Heatmap              | Time series w/ many quantile lines |
| Ranked list, sortable                     | Table                | Bar chart            |
| Ordinal categories, few values            | Bar chart            | Pie chart            |
| Per-instance scalar with thresholds       | Bar gauge            | Multiple stats       |
| Free-text search over log lines           | Logs                 | Time series of regex matches |
| Trace exploration                         | Traces (Tempo)       | Logs                 |
| Service map / dependency graph            | Node graph (Tempo)   | Table                |

---

## 8. Alert seeds

Wire these from a separate **Alerting → Alert rules** screen — don't
bury them inside panels (panel-bound alerts only fire while the
dashboard is open in legacy installs).

Alerts use literal `team="urlshortener"` because Grafana Alerting doesn't
resolve dashboard variables — each rule must be self-contained.

All prom expressions assume an `env` label is pinned to the deployment
target in the alert rule's datasource query (use `env="prod"` for the
production-only ruleset; substitute `dev`/`staging` for lower environments,
or omit the env matcher entirely for a single rule covering all environments
with Alertmanager routing by `env` label).

### 10.1 Availability and uptime

| Name | Datasource | Expression | For | Severity |
|------|------------|------------|-----|----------|
| App down | prom | `up{job="url-shortener", env="prod"} == 0` | 1m | page |
| Health endpoint degraded | prom | `sum(rate(http_requests_total{path="/health", status_code!="200", env="prod"}[5m])) > 0` | 2m | page |

The `Health endpoint degraded` alert catches the case where the process is up
(Alloy can scrape `/metrics`) but one or more backing dependencies (Postgres,
Redis, RabbitMQ) are failing the `/health` probe. It is complementary to
`App down` — together they cover both "process missing" and "process broken".

### 10.2 SLO burn-rate alerts (redirect path — primary SLO)

These are multi-window burn-rate alerts as defined in `docs/sre/SLO.md §4`.
Both the long-window AND short-window conditions must be true simultaneously
(configure as a single alert with two expressions joined by AND in Grafana
Alerting, or use a recording rule).

Error ratio constant for 99.9% SLO: `0.001`.

**Fast burn — page immediately (consumes ~2% of monthly budget in 1 hour)**

```
# Long window (1h at 14.4x burn)
sum(rate(http_requests_total{path="/:code", status_code=~"5..", env="prod"}[1h]))
/ sum(rate(http_requests_total{path="/:code", env="prod"}[1h]))
> (14.4 * 0.001)

AND

# Short window (5m at 14.4x burn — confirms it is not a stale series)
sum(rate(http_requests_total{path="/:code", status_code=~"5..", env="prod"}[5m]))
/ sum(rate(http_requests_total{path="/:code", env="prod"}[5m]))
> (14.4 * 0.001)
```

| Name | For | Severity |
|------|-----|----------|
| Redirect SLO fast burn | 2m | page |

**Slow burn — ticket (consumes ~10% of budget in ~3 days)**

```
# Long window (6h at 3x burn)
sum(rate(http_requests_total{path="/:code", status_code=~"5..", env="prod"}[6h]))
/ sum(rate(http_requests_total{path="/:code", env="prod"}[6h]))
> (3 * 0.001)

AND

# Short window (30m at 1x burn)
sum(rate(http_requests_total{path="/:code", status_code=~"5..", env="prod"}[30m]))
/ sum(rate(http_requests_total{path="/:code", env="prod"}[30m]))
> (1 * 0.001)
```

| Name | For | Severity |
|------|-----|----------|
| Redirect SLO slow burn | 15m | ticket |

### 10.3 Latency

| Name | Datasource | Expression | For | Severity |
|------|------------|------------|-----|----------|
| Latency p99 regression | prom | `histogram_quantile(0.99, sum by (le) (rate(http_request_duration_seconds_bucket{env="prod"}[5m]))) > 1.0` | 10m | ticket |
| Redirect latency p99 > SLO | prom | `histogram_quantile(0.99, sum by (le) (rate(http_request_duration_seconds_bucket{path="/:code", env="prod"}[5m]))) > 0.5` | 5m | ticket |

The second alert is path-scoped to the redirect SLO latency target (500 ms).
The broader `Latency p99 regression` at 1.0 s catches non-SLO-path regressions
(shorten, stats, etc.).

### 10.4 Error rate

| Name | Datasource | Expression | For | Severity |
|------|------------|------------|-----|----------|
| 5xx surge (all paths) | prom | `sum(rate(http_request_errors_total{env="prod"}[5m])) / sum(rate(http_requests_total{env="prod"}[5m])) > 0.05` | 5m | page |

Note: `http_request_errors_total` counts status >= 400; the ratio against total
requests gives the overall error fraction. The redirect SLO burn-rate alerts
above are more precise for the primary user journey.

### 10.5 Saturation

| Name | Datasource | Expression | For | Severity |
|------|------------|------------|-----|----------|
| Disk near full | prom | `(node_filesystem_avail_bytes{env="prod"} / node_filesystem_size_bytes{env="prod"}) < 0.15` | 10m | page |
| DB pool near exhaustion | prom | `db_pool_in_use_connections{env="prod"} / db_pool_open_connections{env="prod"} > 0.85` | 5m | ticket |
| Goroutine leak | prom | `go_goroutines{job="url-shortener", env="prod"} > 500` | 10m | ticket |

`db_pool_in_use_connections` and `db_pool_open_connections` are exposed by the
`RegisterDBStats` collector added in `internal/monitoring/metrics.go`. The
goroutine threshold of 500 is conservative for this workload; tune after
observing the normal baseline under load.

### 10.6 Infrastructure

| Name | Datasource | Expression | For | Severity |
|------|------------|------------|-----|----------|
| Remote-write drops | prom | `increase(prometheus_remote_storage_samples_failed_total{env="prod"}[5m]) > 0` | 5m | ticket |
| Postgres FATAL spike | loki | `sum(rate({service="url-shortener", env="prod", component="postgres", level=~"FATAL\|PANIC"}[5m])) > 0` | 2m | page |
| RabbitMQ error spike | loki | `sum(rate({service="url-shortener", env="prod", component="rabbitmq", level=~"error\|critical"}[5m])) > 0` | 5m | ticket |

### 10.7 Runbook links

Every alert rule should include a `runbook_url` annotation pointing to the
relevant section of `docs/sre/RUNBOOK.md`. Grafana Alerting supports this as
a label/annotation in the rule definition. Example annotation:

```
runbook_url = "https://bitbucket.org/<workspace>/<repo>/src/main/docs/sre/RUNBOOK.md#rb-1-app-down--health-check-failing"
```

Map of alert → runbook section:

| Alert | Runbook |
|-------|---------|
| App down, Health endpoint degraded | RB-1 |
| Redirect SLO fast/slow burn, 5xx surge, Latency p99 | RB-2, RB-3 |
| DB pool near exhaustion, Postgres FATAL | RB-4 |
| Disk near full | RB-8 |
| Remote-write drops | RB-9 |
| RabbitMQ error spike | RB-6 |

| Name                       | Datasource | Expression                                                                                                                                          | For   | Severity |
|----------------------------|------------|-----------------------------------------------------------------------------------------------------------------------------------------------------|-------|----------|
| App down                   | prom       | `up{team="urlshortener", job="url-shortener"} == 0`                                                                                                       | 1m    | page     |
| 5xx surge                  | prom       | `sum(rate(http_requests_total{team="urlshortener", status_code=~"5.."}[5m])) / sum(rate(http_requests_total{team="urlshortener"}[5m])) > 0.05`                  | 5m    | page     |
| Latency p99 regression     | prom       | `histogram_quantile(0.99, sum by (le) (rate(http_request_duration_seconds_bucket{team="urlshortener"}[5m]))) > 1.0`                                        | 10m   | ticket   |
| Disk near full             | prom       | `(node_filesystem_avail_bytes{team="urlshortener", mountpoint="/"} / node_filesystem_size_bytes{team="urlshortener", mountpoint="/"}) < 0.15`                   | 10m   | page     |

Alerts stay env-unscoped — route by `env` label in Alertmanager so one
rule covers all three environments.

---

## 9. Building the dashboard

One dashboard covers all three environments. The header carries an `$env`
dropdown so you flip between `dev` / `staging` / `prod` without switching
dashboards. `deploy/grafana/dashboard.json` is the source of truth.

Grafana Cloud's UI defaults to the v2 (Scenes) schema, which rejects v1
dashboard JSON on import. Build by hand from this doc — the markdown is the
authoritative spec — or import `deploy/grafana/dashboard.json` if your Grafana
instance accepts the v2 Scenes format it uses.

1. **Dashboards → New → New dashboard.**
   Title: `URL Shortener`. Folder: `URL Shortener` (or `Services` if
   no per-group folder exists). Tags: `url-shortener`, `urlshortener`, `observability`.
2. **Settings → Variables.** Add `team` (Constant, hidden, value `urlshortener`)
   and `env` (Query, default `staging`) per §1.2.
3. For each row (§3 → §6):
   - **Add → Row**, title from the row name, tag from §2 (`app`, `logs`,
     `traces`, `host`).
   - For each panel: **Add → Visualization**, pick the visualization type,
     paste the query into Code mode (queries in this doc use `$team` and
     `$env` template variables — they resolve at render time).
4. **Save dashboard.**

### Keeping the JSON in sync

After any structural panel change (new panel, removed panel, layout shift),
re-export the dashboard JSON via **Dashboard settings → JSON Model → Copy
to clipboard** and overwrite `deploy/grafana/dashboard.json`. The markdown
in this doc and the JSON are the two sources of truth — keep them aligned.
