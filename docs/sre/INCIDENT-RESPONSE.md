# Incident Response — URL Shortener

This document defines severity classifications, response procedures, and the
postmortem template. It is the on-call engineer's companion to the operational
runbooks in `docs/sre/RUNBOOK.md`.

---

## 1. Severity Definitions

| Severity | Condition | Response time | Example |
|---|---|---|---|
| **SEV1** | Core redirect path unavailable (>10% error rate for >5m), or service completely down | Page immediately, respond within 15 min | `up==0`, 5xx surge >10% |
| **SEV2** | Redirect latency > 2x SLO (p99 > 1s) or error rate 1–10% for >10m | Page, respond within 30 min | Redis down (latency spike), slow burn rate alert |
| **SEV3** | Single non-critical component degraded with automatic fallback active; QR codes broken; analytics delayed | Ticket, fix within business hours | S3 down (QR broken, redirects ok), RabbitMQ consumer lag |
| **SEV4** | Informational — no user impact | No response required | Remote-write drops to Grafana Cloud |

---

## 2. Alert Response Checklist

When an alert fires:

1. **Acknowledge** the alert in Grafana Alerting (prevents duplicate pages).
2. **Assess severity** using the table above.
3. **Open the incident channel** (Slack `#incidents` or equivalent) with:
   ```
   INCIDENT: <one-line summary>
   SEV: <1-4>
   Starts: <time>
   On-call: <your name>
   Grafana: <dashboard URL>
   ```
4. **Triage** using the relevant runbook (`docs/sre/RUNBOOK.md`).
5. **Communicate** status every 15 minutes for SEV1, every 30 minutes for SEV2.
6. **Resolve** — confirm the alert is no longer firing and service is healthy.
7. **Close** the incident channel thread with:
   ```
   RESOLVED at <time>. Duration: <N min>. Impact: <description>.
   Postmortem: <link or "scheduled for <date>">
   ```

---

## 3. Escalation Path

| Step | Action |
|---|---|
| 0–15 min | On-call engineer triages alone |
| 15 min (SEV1/2 unresolved) | Escalate to team lead |
| 30 min (SEV1 unresolved) | Escalate to all team members |
| 60 min (SEV1 unresolved) | Consider degraded-mode announcement to users |

**Key contacts** (fill in before going on-call):

| Role | Name | Contact |
|---|---|---|
| On-call primary | | |
| On-call secondary | | |
| Team lead | | |
| AWS access | | |
| Grafana Cloud admin | | |

---

## 4. Useful Commands at a Glance

```bash
# Service health
curl -s http://$HOST_STATELESS:8080/health | jq .

# Live logs (follow mode)
ssh ubuntu@$HOST_STATELESS "sudo journalctl -u url-shortener -f"

# Current version
ssh ubuntu@$HOST_STATELESS "cat /opt/url-shortener/CURRENT_VERSION"

# Available rollback targets
ssh ubuntu@$HOST_STATELESS "ls -lt /opt/url-shortener/releases/"

# Roll back to previous version
DEPLOY_VERSION=<previous-sha7> bash scripts/ci/deploy.sh

# Restart service
ssh ubuntu@$HOST_STATELESS "sudo systemctl restart url-shortener"

# Check all systemd services (stateful)
ssh ubuntu@$HOST_STATEFUL \
  "sudo systemctl status postgresql redis-server rabbitmq-server --no-pager"

# Go runtime metrics (goroutines, GC)
curl -s http://$HOST_STATELESS:9091/metrics | grep -E 'go_goroutines|go_gc_duration'

# DB pool saturation
curl -s http://$HOST_STATELESS:9091/metrics | grep db_pool
```

---

## 5. Postmortem Template

File postmortems within 48 hours of incident resolution. Store in
`docs/postmortems/YYYY-MM-DD-<slug>.md`. Keep them blameless — focus on
systems and processes, not individuals.

---

```markdown
# Postmortem: <title>

**Date**: YYYY-MM-DD
**Severity**: SEV<N>
**Duration**: <start time> – <end time> (<N> minutes)
**Author(s)**: <names>
**Status**: Draft / In Review / Final

---

## Impact

- **User-visible**: <what did users experience?>
- **Error rate**: <peak error %, duration>
- **Latency**: <peak p99>
- **Affected SLO**: <which SLI, how much budget consumed>
- **Estimated affected requests**: <N>

---

## Timeline

All times UTC.

| Time | Event |
|------|-------|
| HH:MM | Alert fired |
| HH:MM | On-call acknowledged |
| HH:MM | Root cause identified |
| HH:MM | Mitigation applied |
| HH:MM | Service restored |
| HH:MM | Incident closed |

---

## Root Cause

<Describe the technical root cause in 2–4 sentences. Be specific.>

---

## Contributing Factors

- <Factor 1 — e.g., no automated rollback procedure>
- <Factor 2 — e.g., alert threshold too coarse to catch slow burns>
- <Factor 3>

---

## What Went Well

- <e.g., Redis fallback path worked correctly, preventing total outage>
- <e.g., Grafana traces identified the slow query within 5 minutes>

---

## What Could Be Improved

- <e.g., health check did not probe RabbitMQ, delaying detection>
- <e.g., no runbook for this failure mode>

---

## Action Items

| Item | Owner | Due | Priority |
|------|-------|-----|----------|
| <description> | <name> | YYYY-MM-DD | P1/P2/P3 |
| | | | |

---

## Lessons Learned

<One paragraph summarising the key insight for the team.>
```

---

## 6. On-Call Handoff Checklist

Complete at the start/end of each on-call rotation:

**Incoming**:
- [ ] Review open incidents and action items from the previous rotation.
- [ ] Confirm Grafana alert routing is pointing to your contact.
- [ ] Verify SSH key access to `$HOST_STATELESS` and `$HOST_STATEFUL`.
- [ ] Confirm you can reach `http://$HOST_STATELESS:8080/health`.
- [ ] Read any recent postmortems.
- [ ] Note current `CURRENT_VERSION` on each host.

**Outgoing**:
- [ ] Document any recurring alerts or anomalies in the handoff note.
- [ ] Link any open tickets created during the rotation.
- [ ] Update this doc if any runbook was inaccurate or missing.
