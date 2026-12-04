# Postmortem: Grafana Cloud Cost Spike (Bot-Driven Cardinality Explosion)

**Incident ID**: 20260515
**Date**: 2026-05-14 – 2026-05-16
**Severity**: SEV3 (financial impact only; no user-facing outage)
**Duration**: ~48h from spike start (2026-05-15 ~08:00 UTC) to mitigation (2026-05-18)
**Author(s)**: Adam Daris Ryadhi, Bima Maulana, M Chalvin Wiradhika Zulfiarnitho (writing on behalf of the cohort)
**Scope**: Apple Developer Institute cohort — all 10 groups sharing the Grafana Cloud tenant
**Status**: Final
**Related**: [`docs/sre/COST-REDUCTION.md`](../sre/COST-REDUCTION.md) — living remediation playbook

---

## Impact

- **User-visible**: None across the cohort. Redirect paths, application surfaces, and stats endpoints stayed healthy throughout.
- **Financial**: Total overage **$6.69K** for the billing window — billed against the **shared cohort Grafana Cloud organization**, not a single group. Of that, **$6.42K** was metrics overage. Logs and traces were minor contributors.
- **Telemetry ingested during window**: ~930,000 total billable active series (peak, cohort-wide), 883 MB logs, 37.7 MB traces.
- **SLO impact**: None directly. Cost incident, not availability incident.
- **Tenant scope**: One shared Grafana Cloud org across all 10 cohort groups. Several groups deploy `service="url-shortener"`; the spike originated from at least one cohort instance with an open Security Group, but the bill landed on the whole cohort.

---

## Timeline

All times UTC.

| Time | Event |
|------|-------|
| 2026-05-13 17:00 | Start of captured billing window. Baseline series count normal across cohort. |
| 2026-05-14 00:00 | Gradual abnormal increase in log ingestion begins. Minor billing overage starts accumulating. |
| 2026-05-15 ~08:00 | Sharp vertical spike in metric series ingestion. Cohort billing overage rockets past $6,000 within hours. |
| 2026-05-16 16:59 | End of Grafana EDA report data range. High billing levels still sustained. Cohort discovers spike via Grafana Cloud portal. |
| 2026-05-18 | Investigation begins. EC2 Security Group(s) identified as entry vector. Affected SGs locked down across cohort instances. Grafana Cloud API tokens rotated. Bot traffic stops; ingestion returns to baseline. |
| 2026-05-19 | Postmortem drafted on behalf of the cohort. COST-REDUCTION.md living doc created. |

---

## Root Cause

Two-layer failure shared across the cohort: **open security boundaries let bots in, and unbounded label dimensions let their traffic translate into millions of new billable series.**

1. **Infrastructure misconfiguration.** At least one cohort EC2 instance had a Security Group with `0.0.0.0/0` inbound on all ports. Automated scanners discovered the open ports within hours and flooded the apps with path-enumeration probes (`/wp-login`, `/.env`, `/.git`, `/phpmyadmin`, ~15,000 unique probe paths). This pattern is reproducible against any cohort group with similar SG posture.
2. **High-cardinality metric label.** Application HTTP middleware emitted `http_request_duration_seconds_bucket{path="<raw URL path>"}`. Each bot probe was a distinct unmatched path, so every probe minted a new label value. Cardinality exploded into millions of series.
3. **No emission filter at Alloy.** `prometheus.remote_write` shipped every series to Grafana Cloud without an allowlist. With no `prometheus.relabel` keep-rule for known routes, unbounded `path` cardinality propagated directly to the shared cohort bill.
4. **Shared-tenant amplification.** The Grafana Cloud tenant is shared across 10 cohort groups under one billing relationship. Grafana Cloud bills by P95 of active series sustained over the window, so a spike from any single group elevates the P95 — and therefore the bill — for the whole cohort, even after the spike ends, until the window rolls.

**Per-layer impact:** without (1) bots can't reach any cohort app. Without (2) bot traffic produces O(1) new series, not O(N). Without (3) high cardinality is dropped at the edge before billing. Without (4) one group's mistake doesn't bill the cohort.

---

## Contributing Factors

- **No billing alerts on the shared Grafana Cloud org.** Spike was discovered visually via the portal, not via paging.
- **No standard edge filtering across cohort instances.** Nginx-on-instance is the typical edge pattern but `limit_req`, honeypot drops, and `fail2ban` are not baseline cohort policy.
- **No standard instance-level intrusion mitigation.** UFW default-deny and `fail2ban` are not enforced as cohort-wide baselines.
- **No PromQL self-alerts on local sample volume** (e.g., `sum(scrape_samples_post_metric_relabeling{team="<group>"}) > 100000`). Each group's app could have detected its own emission anomaly before billing did.
- **No cohort-wide cardinality safety contract.** Each group implements label hygiene independently. A single group emitting a raw `path` label is enough to bill the cohort.
- **No tenant isolation.** The shared org has no LBAC and no per-group read isolation — any user can query any group's data, and any group's emission hits the shared bill.

---

## What Went Well

- **No user-facing impact across the cohort.** All group applications stayed healthy. The incident was purely on the telemetry/billing axis.
- **Mandatory label set held where deployed.** Groups that pinned `team=<group>`, `service`, `env`, `role` via Alloy `external_labels` and OTel resource attrs made the spike attributable. The cohort could see which `team` label value the spike came from.
- **Mitigation was fast once identified.** SG lockdown + token rotation stopped the bleeding within the same workday.
- **Cross-group collaboration on investigation.** The investigators wrote up findings in a form usable by every group, not just their own.

---

## What Could Be Improved

- **Defense in depth is a straight line across cohort baselines.** A single SG misconfig translates directly into a 4-figure metrics bill. There are no shared intermediate filters (Nginx rate limit, Alloy relabel allowlist, billing alert) to break the chain at any layer.
- **No proactive billing observability at cohort level.** Cost is a first-class SLI for a managed observability vendor with P95 billing. Cohort tracks application latency but not cohort-wide series-emission rate.
- **Cardinality safety is implicit, not enforced.** Groups using Gin's `c.FullPath()` (low cardinality by design) rely on convention. Any group adding a `path` label with raw values would bypass that implicit safety and bill the cohort.
- **Edge filtering is not a cohort baseline.** Every group running Nginx on-instance should ship the same `limit_req_zone` template, honeypot blocks, and `fail2ban` install — currently these are per-group decisions.
- **Tenant model concentrates blast radius.** Cohort-wide billing on a shared tenant is a structural risk, not just an ops issue. Worth raising with the mentor / institute owners.

---

## Resolution

**Immediate actions taken (2026-05-18):**
- Affected EC2 Security Group(s) restricted to required ports only (80/443 from internet; SSH via bastion/SSM only). `0.0.0.0/0:*` rules removed.
- Grafana Cloud API tokens rotated.

**Bot traffic stopped immediately after SG lockdown. Telemetry ingestion returned to baseline within minutes.**

Note: the original draft mentioned "restrict to load balancer". Corrected — cohort infrastructure runs on EC2 with **Nginx on-instance** as the edge. There is no ALB and no AWS WAF in the cohort baseline. All edge filtering must happen at the SG layer or in Nginx config.

---

## Action Items

Cohort-wide remediation. Per-group implementation details tracked in each group's own [`docs/sre/COST-REDUCTION.md`](../sre/COST-REDUCTION.md) (this group's playbook is in the same repo).

| # | Item | Scope | Priority |
|---|------|-------|----------|
| 1 | Audit all cohort EC2 SGs for `0.0.0.0/0` on non-essential ports; enforce least privilege as a cohort baseline. | All groups | P1 |
| 2 | Enable Grafana Cloud billing alerts on the shared org (UI: Billing → Usage → Alerts). | Cohort admin | P1 |
| 3 | Add PromQL self-alert on per-group sample volume: `sum(scrape_samples_post_metric_relabeling{team="<group>"}) > 100000`. Each group owns its threshold. | All groups | P1 |
| 4 | Standardize Nginx `limit_req_zone` (general 10r/s, write 10r/m) + honeypot `return 444` for `/wp-login\|/wp-admin\|/.env\|/.git` across cohort instances. Install `fail2ban` on Nginx logs. (Replaces original "deploy WAF" action — cohort has no WAF.) | All groups | P1 |
| 5 | Add `prometheus.relabel` keep-rule on known routes in every group's Alloy stateless config. Bucket `status_code` to `Nxx`. Force-stamp each group's `team` label as the last rule. | All groups | P2 |
| 6 | Add explicit `knownRoutes` allowlist map to application HTTP middleware so unknown paths collapse to a single bucket regardless of upstream route registration. | All groups | P2 |
| 7 | Add honeypot `stage.drop` to Nginx Loki pipeline matching the same path set as the Nginx honeypot. | All groups | P2 |
| 8 | Template `scrape_interval` per env in Alloy provisioning scripts — prod 15s, dev/staging 60s. | All groups | P3 |
| 9 | Contact Grafana Support re: one-time forgiveness or reduction on the $6.69K cohort overage. | Mentor / cohort lead | P2 |
| 10 | Raise tenant isolation with mentor: per-group Grafana Cloud free tier, LBAC, or separate orgs. Eliminates shared-tenant blast radius. | Mentor / cohort lead | P2 |

---

## Lessons Learned

1. **The internet is hostile and fast.** Open ports are discovered by automated scanners within minutes. Cohort infrastructure must be secure by default — explicit allow, not implicit allow.
2. **Observability scales linearly with traffic, but cost scales with cardinality.** Bot floods don't just threaten uptime; they create an immediate financial vulnerability that telemetry pipelines amplify. Every unbounded label is a billing fault waiting to fire.
3. **Cost is an SLI.** The cohort needs the same alerting discipline for the shared bill as for p99 latency — billing thresholds, sample-rate self-alerts, and budget breach pages.
4. **Defense in depth means independent filters at every layer.** A single misconfig in one group shouldn't compose with a second issue (no relabel allowlist) into a cohort-wide bill. Each layer (SG → Nginx → Alloy → app) must be able to fail safely on its own.
5. **Shared-tenant blast radius is structural, not operational.** With 10 groups on one Grafana Cloud org, one group's mistake bills the cohort. Tenant isolation is a policy/architecture problem at the institute level, not a query-convention problem the groups can solve alone.
6. **Cohort baselines matter more than per-group polish.** A group with strong cardinality hygiene gets billed for the weakest group's emission. Baseline contracts (label allowlist, edge filtering, billing alerts) protect everyone or nobody.
