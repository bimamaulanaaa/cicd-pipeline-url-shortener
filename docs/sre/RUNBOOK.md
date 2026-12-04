# Operational Runbooks — URL Shortener

Each runbook follows: **Symptom → Likely causes → Triage → Mitigation → Escalation**.

All SSH commands assume you have the deploy key and know the host address.
Set `HOST_STATELESS` and `HOST_STATEFUL` as shell variables for convenience.

```bash
HOST_STATELESS=<stateless-ec2-ip>
HOST_STATEFUL=<stateful-ec2-ip>
```

---

## RB-1: App down / health check failing

**Alert**: `App down` (up{job="url-shortener"} == 0 for 1m) or deploy health
check curl failing.

### Likely causes

1. Systemd service crashed (OOM, panic, config error after deploy).
2. Port `:8080` not listening (another process, bind failure).
3. Alloy scrape target unreachable (Alloy misconfigured but app is fine).
4. EC2 instance unreachable (network/security group change).

### Triage

```bash
# 1. Check service status
ssh ubuntu@$HOST_STATELESS "sudo systemctl status url-shortener --no-pager"

# 2. Last 100 log lines
ssh ubuntu@$HOST_STATELESS "sudo journalctl -u url-shortener -n 100 --no-pager"

# 3. Current version
ssh ubuntu@$HOST_STATELESS "cat /opt/url-shortener/CURRENT_VERSION"

# 4. Direct health check (bypasses Alloy)
curl -sv http://$HOST_STATELESS:8080/health

# 5. Port listening?
ssh ubuntu@$HOST_STATELESS "sudo ss -tlnp | grep 8080"
```

### Mitigation

- **Crash loop**: check logs for panic/fatal. If a bad deploy, roll back:
  ```bash
  DEPLOY_VERSION=<previous-sha7> bash scripts/ci/deploy.sh
  ```
- **OOM**: increase EC2 instance type or add `MemoryMax=` to the systemd unit.
  Check `free -h` and `dmesg | grep -i oom` on the host.
- **Config error at startup**: fix the Secret Manager value or env var, then
  `sudo systemctl restart url-shortener`.

### Escalation

If the instance is unreachable (no SSH), escalate to the team member who owns
EC2 / VPC access. Check AWS console for instance health and security groups.

---

## RB-2: Redirect latency spike (p99 > 500 ms)

**Alert**: `Latency p99 regression` or `Redirect SLO slow/medium burn`.

### Likely causes

1. Redis is down → all requests fall through to Postgres (DB-latency-dominated).
2. Postgres query regression (missing index, table bloat, connection pool wait).
3. EC2 CPU saturation.
4. RabbitMQ `publishClickAsync` goroutines backing up (rare — bounded by publishTimeout).

### Triage

```bash
# 1. Check cache hit rate in Grafana → Row 1 (latency heatmap shows bimodal?)

# 2. Redis reachable?
ssh ubuntu@$HOST_STATELESS "redis-cli -h $HOST_STATEFUL ping"

# 3. Postgres connection pool (via /health endpoint)
curl -s http://$HOST_STATELESS:8080/health | jq .

# 4. DB pool wait count (Prometheus)
# Query in Grafana: increase(db_pool_wait_count_total[5m])

# 5. CPU on stateless host
ssh ubuntu@$HOST_STATELESS "top -bn1 | head -20"

# 6. Goroutine count (Go runtime metric, via /metrics)
curl -s http://$HOST_STATELESS:9091/metrics | grep go_goroutines
```

### Mitigation

- **Redis down**: see RB-5. The service degrades gracefully (DB fallback) but
  latency rises. Restore Redis to restore cache-hit performance.
- **DB pool exhaustion**: `db_pool_wait_count_total` rising fast. Consider
  temporarily increasing `SetMaxOpenConns` in `internal/database/postgres.go`
  and redeploying, or reducing concurrent traffic.
- **CPU saturation**: check for unexpected traffic spike in Grafana Row 1.
  Consider adding rate limiting or scaling the instance.

---

## RB-3: 5xx surge

**Alert**: `5xx surge` (error rate > 5% for 5m) or `Redirect SLO fast burn`.

### Likely causes

1. Postgres unreachable (all DB-backed endpoints fail).
2. RabbitMQ publisher returning errors on every Resolve call (silently logged,
   but if the analytics consumer is filling the queue, retry storms can slow the
   broker and cause back-pressure).
3. Bug introduced by recent deploy.
4. S3 unavailable (shorten requests fail at QR upload step; partial — QR failure
   is non-fatal, but service continues).

### Triage

```bash
# 1. Which path is erroring?
# Grafana Row 2 → "Error count by route" table panel — sort desc.

# 2. Check app logs for ERROR lines
ssh ubuntu@$HOST_STATELESS \
  "sudo journalctl -u url-shortener --since '5 minutes ago' --no-pager | grep ERR"

# 3. Health check
curl -s http://$HOST_STATELESS:8080/health | jq .

# 4. Was there a recent deploy?
ssh ubuntu@$HOST_STATELESS "cat /opt/url-shortener/CURRENT_VERSION"
# Cross-reference with Bitbucket pipeline runs.
```

### Mitigation

- **Bad deploy**: roll back immediately:
  ```bash
  # List available releases on host
  ssh ubuntu@$HOST_STATELESS "ls -lt /opt/url-shortener/releases/"
  # Roll back to the previous version
  DEPLOY_VERSION=<previous-version> bash scripts/ci/deploy.sh
  ```
- **Postgres unreachable**: see RB-4.
- **RabbitMQ**: see RB-6. Note that analytics failures are non-fatal for
  redirects; the 5xx will be from other causes.

---

## RB-4: Postgres unavailable

**Alert**: `health` endpoint returns `"db":"..." ` != "ok", or
`Postgres FATAL spike` Loki alert.

### Likely causes

1. Postgres service crashed on the stateful host.
2. Network connectivity between stateless and stateful hosts broken.
3. Postgres max_connections exhausted.
4. Disk full on stateful host (WAL or data directory).

### Triage

```bash
# 1. Postgres service status
ssh ubuntu@$HOST_STATEFUL "sudo systemctl status postgresql --no-pager"

# 2. Recent Postgres logs
ssh ubuntu@$HOST_STATEFUL \
  "sudo journalctl -u postgresql -n 50 --no-pager | grep -i 'error\|fatal\|panic'"

# 3. Disk space on stateful host
ssh ubuntu@$HOST_STATEFUL "df -h"

# 4. Connection count
ssh ubuntu@$HOST_STATEFUL \
  "sudo -u postgres psql -c 'SELECT count(*), state FROM pg_stat_activity GROUP BY state;'"

# 5. Can the stateless host reach Postgres?
ssh ubuntu@$HOST_STATELESS "nc -zv $HOST_STATEFUL 5432"
```

### Mitigation

- **Service crashed**: `sudo systemctl restart postgresql`.
- **Disk full**: identify large files (`du -sh /var/lib/postgresql/*/`),
  VACUUM FULL if WAL is bloated, extend EBS volume if needed.
- **Connection exhaustion**: kill idle connections:
  ```sql
  SELECT pg_terminate_backend(pid)
  FROM pg_stat_activity
  WHERE state = 'idle' AND query_start < NOW() - INTERVAL '10 minutes';
  ```

---

## RB-5: Redis down (cache degraded mode)

**Alert**: health endpoint returns `"redis":"..." != "ok"`.

### Impact assessment

Redis failure is **non-fatal**. The service falls back to Postgres for every
redirect (cache miss path). Latency increases significantly (expect p99 > 100 ms
vs < 20 ms on cache hit). Analytics publishing continues via RabbitMQ. No data
loss.

### Triage

```bash
# 1. Redis service on stateful host
ssh ubuntu@$HOST_STATEFUL "sudo systemctl status redis-server --no-pager"

# 2. Redis logs
ssh ubuntu@$HOST_STATEFUL "sudo journalctl -u redis-server -n 30 --no-pager"

# 3. Redis CLI from stateless
ssh ubuntu@$HOST_STATELESS "redis-cli -h $HOST_STATEFUL ping"

# 4. Memory on stateful host (Redis can OOM)
ssh ubuntu@$HOST_STATEFUL "free -h"
```

### Mitigation

- `sudo systemctl restart redis-server` on the stateful host.
- If OOM: check `maxmemory` in `/etc/redis/redis.conf`. The url-shortener
  sets 24h TTL on keys; if memory is full, Redis evicts keys based on policy.
  Ensure `maxmemory-policy allkeys-lru` is set.

---

## RB-6: RabbitMQ consumer stuck / queue growing

**Alert**: Queue depth growing (if `rabbitmq_queue_messages` metric is
available), or `"rabbitmq":"connection closed"` in health endpoint.

### Likely causes

1. RabbitMQ service down on the stateful host.
2. Consumer goroutine exited unexpectedly (AMQP channel closed without reconnect).
3. Analytics DB inserts failing (consumer nacking and requeuing poisoning the queue).
4. Network partition between stateless and stateful hosts.

### Triage

```bash
# 1. RabbitMQ service
ssh ubuntu@$HOST_STATEFUL "sudo systemctl status rabbitmq-server --no-pager"

# 2. Queue depth via management API
ssh ubuntu@$HOST_STATEFUL \
  "sudo rabbitmqctl list_queues name messages consumers --no-table-headers"

# 3. Health check from app
curl -s http://$HOST_STATELESS:8080/health | jq .checks.rabbitmq

# 4. App logs for consumer errors
ssh ubuntu@$HOST_STATELESS \
  "sudo journalctl -u url-shortener --since '10 minutes ago' --no-pager | grep -i 'analytics\|rabbitmq'"

# 5. Check for poison messages (consumer keeps nacking same message)
ssh ubuntu@$HOST_STATEFUL \
  "sudo rabbitmqctl list_queues name messages_unacknowledged --no-table-headers"
```

### Mitigation

- **RabbitMQ down**: `sudo systemctl restart rabbitmq-server` on stateful host.
  The url-shortener publisher will fail silently (analytics events lost during
  outage) but redirects continue working. The consumer will need a service
  restart to re-register after the broker recovers (known limitation — see
  `docs/sre/SLO.md` "Not done" section).
- **Poison messages**: if `messages_unacknowledged` is large, purge the queue
  as a last resort:
  ```bash
  sudo rabbitmqctl purge_queue url_analytics
  ```
  This permanently discards pending click events. Only do this if the queue
  depth is causing broker memory pressure.
- **Consumer not reconnecting**: restart the url-shortener service:
  ```bash
  ssh ubuntu@$HOST_STATELESS "sudo systemctl restart url-shortener"
  ```

---

## RB-7: S3 unavailable (QR codes broken)

**Alert**: POST /shorten succeeds but logs show `warning: failed to upload QR code`.
GET /qr/:code returns 5xx or presign errors.

### Impact assessment

S3 failure is **non-fatal for core functionality**. Short URL creation succeeds
(the QR S3 key is null on the record). Redirects (`/:code`) are unaffected.
Only `/qr/:code` returns errors.

### Triage

```bash
# 1. S3 connectivity from stateless host
ssh ubuntu@$HOST_STATELESS \
  "aws s3 ls s3://<S3_BUCKET>/ --region <AWS_REGION> 2>&1 | head -5"

# 2. App logs for S3 errors
ssh ubuntu@$HOST_STATELESS \
  "sudo journalctl -u url-shortener --since '10 minutes ago' --no-pager | grep -i 's3\|qr\|presign'"

# 3. IAM role / credentials still valid?
ssh ubuntu@$HOST_STATELESS \
  "aws sts get-caller-identity --region <AWS_REGION>"
```

### Mitigation

- S3 regional outage: wait for AWS to resolve. No action needed — core
  functionality continues.
- IAM role expired or misconfigured: check the EC2 instance profile in AWS
  console. The instance needs `s3:GetObject`, `s3:PutObject`, and
  `s3:HeadBucket` on the bucket.

---

## RB-8: Disk nearly full (stateful host)

**Alert**: `Disk near full` (< 15% free on any mount for 10m).

### Triage

```bash
ssh ubuntu@$HOST_STATEFUL "df -h"
ssh ubuntu@$HOST_STATEFUL "du -sh /var/lib/postgresql/* | sort -rh | head -10"
ssh ubuntu@$HOST_STATEFUL "du -sh /var/log/* | sort -rh | head -10"
```

### Mitigation

1. Clear old log files: `sudo journalctl --vacuum-size=500M`.
2. Postgres: run VACUUM to reclaim dead tuple space:
   ```bash
   ssh ubuntu@$HOST_STATEFUL "sudo -u postgres vacuumdb --all --analyze"
   ```
3. If disk is still dangerously full, extend the EBS volume in AWS console
   then: `sudo resize2fs /dev/xvda1` (or the appropriate device).
4. Archive or truncate `url_analytics` rows older than 90 days if the table
   is large:
   ```sql
   DELETE FROM url_analytics WHERE clicked_at < NOW() - INTERVAL '90 days';
   VACUUM url_analytics;
   ```

---

## RB-9: Alloy remote-write drops

**Alert**: `Remote-write drops` (increase in `prometheus_remote_storage_samples_failed_total`).

### Impact

Metrics are being dropped before reaching Grafana Cloud Mimir. Dashboards and
alerts sourced from those metrics become unreliable.

### Triage

```bash
# 1. Alloy service
ssh ubuntu@$HOST_STATELESS "sudo systemctl status alloy --no-pager"

# 2. Alloy logs
ssh ubuntu@$HOST_STATELESS "sudo journalctl -u alloy -n 50 --no-pager | grep -i 'err\|fail'"

# 3. Grafana Cloud endpoint reachable?
ssh ubuntu@$HOST_STATELESS \
  "curl -sv --max-time 5 -u '<GC_PROM_USER>:<GC_PROM_TOKEN>' '<GC_PROM_URL>' 2>&1 | tail -20"

# 4. WAL size (large WAL = Alloy is buffering because remote is slow)
ssh ubuntu@$HOST_STATELESS \
  "du -sh /var/lib/alloy/wal/ 2>/dev/null || du -sh /tmp/alloy-wal/ 2>/dev/null"
```

### Mitigation

- **Grafana Cloud outage**: wait. Alloy's WAL buffers up to the configured
  `max_wal_time` (default 4h). Metrics from during the outage will replay once
  connectivity restores.
- **Token expired**: update `GC_PROM_TOKEN` in `/etc/default/alloy` and
  restart: `sudo systemctl restart alloy`.
- **Alloy crashed**: `sudo systemctl restart alloy`.
