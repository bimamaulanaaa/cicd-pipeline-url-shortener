# Contracts — Shared decisions across CI/CD workstreams

This is the **single source of truth** for cross-workstream decisions
(P1 ↔ P2 ↔ P3). Each row is a thing one teammate sets and others depend
on. If you change a value here, also update the system it points to —
and notify the other workstream owners in the PR.

**Owner:** P1 (Pipeline + Validation) maintains this doc. P2 and P3
update via PR.

**Convention:** Any value below in `< angle brackets >` is a placeholder
that hasn't been decided yet. Fill it in via PR before the first sync
point.

---

## 1. Team deploy target (Day-0 decision)

Each teammate has their own dev/staging/prod EC2s, but the team CI/CD
pipeline deploys to **one** designated set per env.

| Env | Public DNS | Public IP | Private (stateful) IP | Owner teammate |
|---|---|---|---|---|
| `dev` | `<url7-dev.example.com>` | `<x.x.x.x>` | `<10.x.x.x>` | `<teammate>` |
| `staging` | `<url7-staging.example.com>` | `<x.x.x.x>` | `<10.x.x.x>` | `<teammate>` |
| `prod` | `url7-prod.example.com` | `<PROD_PUBLIC_IP>` | `<PROD_PRIVATE_IP>` | Bima |

Personal sandboxes (NOT deploy targets — for local experimentation only):
| Teammate | Notes |
|---|---|
| Bima | Currently also the prod owner |
| Teammate A | `<their dev/staging/prod IPs — for their own use, not pipeline targets>` |
| Teammate B | `<their dev/staging/prod IPs — for their own use, not pipeline targets>` |

---

## 2. EC2 host layout (P3 sets, everyone reads)

Standard layout for any **stateless** host that the pipeline deploys to:

| Path / fact | Value |
|---|---|
| OS | Ubuntu 24.04 LTS |
| SSH login user | `ubuntu` |
| App binary path | `/opt/url_shortener/url_shortener` |
| App working directory | `/opt/url_shortener/` |
| App release archive dir | `/opt/url_shortener/releases/<sha>/` |
| App systemd unit | `url-shortener.service` |
| App listening port | `:8080` (behind nginx :80/:443) |
| App run-as user | `url_shortener` (system user, no shell) |
| Health endpoint | `http://127.0.0.1:8080/health` |
| Bitbucket SSH key public half | Stored in `~ubuntu/.ssh/authorized_keys` on every stateless host (Bitbucket repo SSH key) |

Standard layout for any **stateful** host:

| Service | Port | Listening on |
|---|---|---|
| PostgreSQL 16 | 5432 | 0.0.0.0 (firewalled to env's stateless SG) |
| Redis 7 | 6379 | 0.0.0.0 (firewalled, password-auth) |
| RabbitMQ 3.12 | 5672 | 0.0.0.0 (firewalled, vhost `url_shortener`) |

---

## 3. S3 artifact layout (P3 sets, P2 reads for Sonar correlation, P1 reads in docs)

Single bucket, one prefix per artifact type:

| Key | Purpose | Who writes | Who reads |
|---|---|---|---|
| `s3://example-urlshortener-artifacts/releases/<sha>/url_shortener.tar.gz` | Built binary, tar+gzip | Build stage (P3) | Deploy stage (P3) |
| `s3://example-urlshortener-artifacts/releases/<sha>/url_shortener.tar.gz.sha256` | Checksum | Build stage (P3) | Deploy stage (P3) |
| `s3://example-urlshortener-artifacts/qr/<short-code>.png` | Generated QR codes (existing) | App at runtime | App at runtime |

Bucket region: `ap-southeast-3`.

Retention policy: artifacts older than 30 days → S3 lifecycle rule → Glacier (TBD by P3).

---

## 4. AWS Secrets Manager (existing, set by Bima)

| Secret name | Used by | Contents |
|---|---|---|
| `urlshortener-secretsmanager-prod` | App on prod EC2 | DB/Redis/RMQ creds, BASE_URL, S3 bucket, AWS region, CW config |
| `<urlshortener-secretsmanager-staging>` | App on staging EC2 (TBD) | Same shape, staging values |
| `<urlshortener-secretsmanager-dev>` | App on dev EC2 (TBD) | Same shape, dev values |

App reads via env vars set in `/etc/systemd/system/url-shortener.service`:
```
Environment=AWS_REGION=ap-southeast-3
Environment=SM_SECRET_NAME=<env-specific name>
```

---

## 5. Route 53 records (existing + TBD)

Public zone `example.com`:
| Record | Type | Value |
|---|---|---|
| `url7-prod` | A | `<PROD_PUBLIC_IP>` |
| `<url7-staging>` | A | `<TBD>` |
| `<url7-dev>` | A | `<TBD>` |

Private zone `private.example.com`:
| Record | Type | Value |
|---|---|---|
| `url7-prod-postgre` | A | `<PROD_PRIVATE_IP>` |
| `url7-prod-redis` | A | `<PROD_PRIVATE_IP>` |
| `url7-prod-rabbitmq` | A | `<PROD_PRIVATE_IP>` |
| `<url7-staging-postgre/redis/rabbitmq>` | A | `<TBD>` |
| `<url7-dev-postgre/redis/rabbitmq>` | A | `<TBD>` |

---

## 6. Bitbucket Repository Variables (P1 + P3 own; populated jointly)

**Repository → Repository settings → Repository variables.**

| Variable | Owner | Used by | Secured? |
|---|---|---|---|
| `AWS_ACCESS_KEY_ID` | P3 | Build stage (S3 upload) | Yes |
| `AWS_SECRET_ACCESS_KEY` | P3 | Build stage (S3 upload) | Yes |
| `AWS_DEFAULT_REGION` | P3 | All AWS calls — value `ap-southeast-3` | No |
| `ARTIFACT_BUCKET` | P3 | Build stage — value `example-urlshortener-artifacts` | No |
| `SONAR_HOST_URL` | P2 | Sonar stage — value `https://sonar.<team-domain>` | No |
| `SONAR_TOKEN` | P2 | Sonar stage (CI service-account token) | Yes |
| `AI_BUDGET_USD` | (stretch only) | AI scripts — monthly Claude API budget | No |
| `ANTHROPIC_API_KEY` | (stretch only) | AI scripts | Yes |

---

## 7. Bitbucket Deployments (P3 owns; configured once)

**Repository → Deployments.** Each environment has its own scoped variables.

| Deployment | Type | Scoped variables |
|---|---|---|
| `dev` | Test | `EC2_HOST=<dev public IP>`, `SSH_USER=ubuntu` |
| `staging` | Staging | `EC2_HOST=<staging public IP>`, `SSH_USER=ubuntu` |
| `production` | Production | `EC2_HOST=<PROD_PUBLIC_IP>`, `SSH_USER=ubuntu` |

The pipeline references these via `deployment: dev` / `deployment: staging` / `deployment: production` on each deploy step. Bitbucket auto-injects the scoped variables.

---

## 8. Bitbucket SSH keys (P3 owns)

**Repository → Repository settings → SSH keys.**

| Field | Value |
|---|---|
| Key generated by | Bitbucket (use built-in feature, not user's key) |
| Public half installed on | `~ubuntu/.ssh/authorized_keys` of every stateless host (dev / staging / prod) |
| Private half | Held only by Bitbucket — never copied anywhere |
| Fingerprint | `<filled in after key is generated>` |

Used by the `atlassian/ssh-run` pipe in stage 5 (deploy).

---

## 9. SonarQube (P2 owns)

| Fact | Value |
|---|---|
| Tools EC2 | `<sonar-host>` (t3.medium, public IP TBD) |
| Public URL | `https://<sonar.team-domain>` |
| TLS cert | Let's Encrypt, auto-renew via certbot sidecar |
| Project key (in Sonar) | `url-shortener` |
| Quality Gate | `url-shortener-gate` (custom, per proposal §5.8.3) |
| CI service account | `bitbucket-ci` |
| `SONAR_TOKEN` | Bitbucket repo variable (P2 generates, P1+P3 reference) |

---

## 10. Env label convention (everyone uses)

Single env label everywhere. Three valid values:
```
env=dev | staging | prod
```

Used in:
- `deploy.sh <env> <sha>` first arg (P3)
- Sonar project tags (P2)
- Future: log labels, metric labels, alert routing (if observability is added later)
- Any place that needs to differentiate environments

**NOT** used: `development`, `prd`, `production` (use `prod`), `stg`, `qa`. One word, exactly as spelled.

---

## 11. Commit / branch naming (everyone follows)

| What | Rule |
|---|---|
| Branch prefix | `feature/`, `fix/`, `chore/`, `revert/` |
| Branch lifetime | < 24 h, deleted on merge |
| Commit (PR title) format | `<type>(<scope>): <subject>` per [commitlint.config.js](../commitlint.config.js) |
| Merge mode | Squash only — PR title becomes the commit on main |
| Direct push to main | Blocked at branch-protection level |

---

## Maintenance

- **Open a PR for any change.** Don't edit in place — others use this doc as ground truth.
- **Mark `<placeholders>` filled** in the same PR that fills them in code.
- **At every Friday standup**, scan for stale rows (e.g. a teammate's personal sandbox IP that no longer exists).
