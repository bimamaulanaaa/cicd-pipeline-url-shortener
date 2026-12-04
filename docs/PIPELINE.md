# CI/CD Pipeline

Trunk-based development + SemVer-driven promotion through three environments,
with a self-hosted SonarQube quality gate and an S3-backed artifact store.

```
   ┌──────┐   ┌──────┐   ┌───────┐
PR │ lint │ → │ test │ → │ sonar │
   └──────┘   └──────┘   └───────┘

push main  ─── lint ── test ── sonar ── build ── upload-s3 ──► dev ──► staging   (auto, sequential)
tag v*.*.* ─── promote-s3 (sha7 → vX.Y.Z) ─────────────────► prod ─► mark-stable (manual gate)
```

The tag pipeline does **not** rebuild — it server-side-copies the artifact already produced by `main` for the same commit, so a tag-and-release takes ~30s instead of ~5min.

---

## 1. Trunk-based development

- **One long-lived branch: `main`**. Always green, always releasable.
- Short-lived branches (`feature/*`, `bugfix/*`, `hotfix/*`) live for hours-to-days and merge into `main` via PR.
- **No `develop` or `staging` branches.** Every push to `main` flows to dev *and* staging automatically; prod is reached by **tagging** the same `main` commit with a `vX.Y.Z` semver tag, never by merging into a side branch.

### Promotion model

| Trigger        | Example       | Environment(s)     | Deploy gate |
|----------------|---------------|--------------------|-------------|
| Push to `main` | merge commit  | `dev` → `staging`  | Auto (sequential — staging only deploys if dev succeeded) |
| Tag `vX.Y.Z`   | `v1.4.0`      | `prod`             | **Manual**  |

Every commit on `main` lands on dev and then staging in the same pipeline run; the two envs always carry the same software but serve different audiences (devs vs QA / integration). Production is gated behind a semver tag *and* a manual click.

### Cutting a release

```bash
# After merging the release-ready PR into main (which has already been
# soak-tested on staging by virtue of auto-deploy):
git checkout main && git pull
git tag -a v1.4.0 -m "Release 1.4.0"
git push origin v1.4.0     # → builds, uploads, then waits for manual
                           #   approval to deploy prod
```

---

## 2. Stage reference

### Stage 1 — Lint (`golangci-lint`)
Installs `golangci-lint v1.64.8` (built from source against the container Go version) and runs the config in `.golangci.yml`. **Hard fail** on any finding.

### Stage 2 — Unit tests + coverage gate
- `go test -race -covermode=atomic -coverprofile=coverage-unit.out ./...` (no build tag = unit tests only; integration tests excluded via build tags)
- PRs run this step only. `main` pushes additionally run the integration-test step (2b) which spins up Testcontainers and produces `coverage.out` with the 75% gate.
- Artifacts: `coverage-unit.out` (PR), `coverage.out` (main).

### Stage 3 — SonarQube scan + quality gate
- Installs `sonar-scanner` 7.1.0.4889 (sha256-verified before unzip).
- Uses `sonar-project.properties`; consumes the coverage profile for the coverage widget.
- Auth: `SONAR_HOST_URL` + `SONAR_TOKEN` (Secured).
- `sonar.qualitygate.wait=true` blocks until SonarQube returns a gate verdict; a failing gate (coverage, duplications, hotspots, bugs, smells) **fails the pipeline before any deploy**.
- `sonar.projectVersion` is set to the tag (or short commit SHA for untagged main builds) so each Sonar run is uniquely identified.

### Stage 4 — Build
- Cross-compiles a static `linux/amd64` binary stamped with version, commit, and build number:
  ```
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w \
      -X main.version=$VERSION \
      -X main.commit=$BITBUCKET_COMMIT \
      -X main.buildNumber=$BITBUCKET_BUILD_NUMBER" \
      -o dist/url_shortener ./cmd/server
  ```
- `VERSION` = the git tag if present, else the short commit SHA (`${BITBUCKET_COMMIT:0:7}`).
- Produces `dist/url_shortener`, `dist/url_shortener.sha256`, `dist/VERSION`.

### Stage 5 — Upload to S3
- Switches to the `amazon/aws-cli` image.
- Pushes three objects per build:
  ```
  s3://$ARTIFACT_BUCKET/url-shortener/<VERSION>/url_shortener
  s3://$ARTIFACT_BUCKET/url-shortener/<VERSION>/url_shortener.sha256
  s3://$ARTIFACT_BUCKET/url-shortener/<VERSION>/VERSION
  ```
- `main` builds **also** update a `latest-main/` pointer for quick reference. Tag builds never overwrite a pre-existing version directory.
- S3 is the **single source of truth** for binaries — the runner does not scp.

### Stage 5b — Promote (tag pipelines only)
Tag pipelines (`v*.*.*`) skip stages 1–5 entirely. Instead, a single `amazon/aws-cli` step server-side-copies the existing `<sha7>/` objects into a new `<tag>/` prefix:

```
s3://$ARTIFACT_BUCKET/url-shortener/<sha7>/url_shortener         ──cp──►
s3://$ARTIFACT_BUCKET/url-shortener/<tag>/url_shortener
```

Same bytes, new name. The step fails fast (with a clear error) if no `<sha7>/url_shortener` exists in S3 — i.e. if you tagged a commit that was never built on `main`. In a healthy trunk-based workflow this never happens.

**Caveat — embedded version.** Because we don't rebuild, the binary's `-X main.version` still reads the SHA, not the tag. Everything *outside* the binary (S3 path, host `CURRENT_VERSION`, Bitbucket deployment record, systemd journal, logs) shows the tag correctly. If you ever need the embedded version to match the tag (e.g. for a `/version` HTTP endpoint), re-add `*lint *test *sonar *build *upload-s3` to the tag pipeline and drop `*promote-artifact`.

After a successful **prod** deploy, Stage 7 (`mark-stable`) additionally updates `s3://$ARTIFACT_BUCKET/url-shortener/stable/` to point at the released artifact. So at any time the S3 layout looks like:
```
url-shortener/<sha7>/         ← per-main-push immutable
url-shortener/vX.Y.Z/         ← per-release immutable
url-shortener/latest-main/    ← always = newest main push
url-shortener/stable/         ← always = current prod release
```
`stable/` is updated *only* on a successful tag deploy. Rollbacks do **not** touch `stable/` — see Stage 7 / Rollback for the rationale.

### Stage 6 — Deploy
- Mapped to a Bitbucket **Deployment** (`dev`, `staging`, `prod`) for release history per env.
- The env name comes from `$BITBUCKET_DEPLOYMENT_ENVIRONMENT` and drives the Secrets Manager name: `urlshortener-secretsmanager-${env}`.
- `scripts/ci/deploy.sh` SSHes to the target host and runs:
  1. **Ensure runtime user exists** — idempotent `groupadd`/`useradd` for the `url-shortener` system user
  2. **Install/update the systemd unit** — `deploy/systemd/url-shortener.service` is rendered with `${AWS_REGION}` and `${SM_SECRET_NAME}` substituted, then written to `/etc/systemd/system/url-shortener.service` only if its content changed (any pre-existing differing unit is backed up to `*.bak.<ts>`). `daemon-reload` + `enable` only fire on change.
  3. `aws s3 cp` the versioned binary + `url_shortener.sha256` from S3
  4. `sha256sum -c` verifies the artifact integrity
  5. Stages it at `${DEPLOY_PATH}/releases/<VERSION>/`
  6. Flips the `${DEPLOY_PATH}/url_shortener` symlink atomically
  7. `systemctl restart ${DEPLOY_SERVICE}` + `is-active` assertion
  8. Writes `${DEPLOY_PATH}/CURRENT_VERSION`
  9. Prunes everything but the last 5 releases
  10. (Optional) polls `${HEALTH_URL}` up to 20× / 3 s

Production deploy is **manual-trigger** — the build, sonar gate, and S3 upload all complete automatically, then the prod deploy step waits in the UI for a human to click *Deploy*.

### Stage 7 — Mark stable
After a successful prod deploy, an `amazon/aws-cli` step copies the released artifact to `s3://$ARTIFACT_BUCKET/url-shortener/stable/`. This makes the "current prod" binary trivially fetchable without needing to know the tag (`aws s3 cp s3://$ARTIFACT_BUCKET/url-shortener/stable/url_shortener .`).

Rollbacks intentionally do **not** update `stable/` — the pointer reflects "the highest tagged release that successfully reached prod", not "what's currently running". If a rollback persists, manually update `stable/` to the rollback target so future references resolve to a tested artifact.

---

## 3. Required variables

### Repository / workspace variables
| Variable                | Type     | Purpose                                             |
|-------------------------|----------|-----------------------------------------------------|
| `SONAR_HOST_URL`        | plain    | Self-hosted SonarQube URL                           |
| `SONAR_TOKEN`           | Secured  | SonarQube analysis token                            |
| `ARTIFACT_BUCKET`       | plain    | S3 bucket for binaries                              |
| `AWS_REGION`            | plain    | S3 region (e.g. `ap-southeast-3`)                   |
| `AWS_ACCESS_KEY_ID`     | plain    | IAM user with `s3:PutObject` on `$ARTIFACT_BUCKET`  |
| `AWS_SECRET_ACCESS_KEY` | Secured  | matching secret                                     |

### Per Deployment environment (`dev`, `staging`, `prod`)
| Variable          | Type     | Purpose                                              |
|-------------------|----------|------------------------------------------------------|
| `DEPLOY_HOST`     | plain    | EC2 hostname / public IP                             |
| `DEPLOY_USER`     | plain    | SSH user (typically `ubuntu`)                        |
| `SSH_PRIVATE_KEY` | Secured  | Deploy key PEM (matches authorized_keys on the host) |
| `DEPLOY_PATH`     | plain    | Install root (default `/opt/url-shortener`)          |
| `DEPLOY_SERVICE`  | plain    | systemd unit name (default `url-shortener`)          |
| `SSH_PORT`        | plain    | Optional, default `22`                               |
| `HEALTH_URL`      | plain    | Optional, e.g. `https://dev.example.com/health`   |

`SM_SECRET_NAME` is **not** a deployment variable — `deploy.sh` derives it from `$BITBUCKET_DEPLOYMENT_ENVIRONMENT` as `urlshortener-secretsmanager-${env}` and bakes it into the rendered systemd unit. Use `DEPLOY_ENV` locally to mimic this.

### Host-side requirements
Each EC2 host needs:
- `aws` CLI installed
- An IAM role with:
  - `s3:GetObject` on `arn:aws:s3:::$ARTIFACT_BUCKET/url-shortener/*` (CI artifact)
  - `secretsmanager:GetSecretValue` on `urlshortener-secretsmanager-${env}` (runtime config)
- `sudo` rights for `$DEPLOY_USER`

The systemd unit is **installed/updated by `deploy.sh` itself** — no separate bootstrap step is required for it.

---

## 4. Quality gates

| Gate                       | Where enforced                  | Pipeline effect                        |
|----------------------------|---------------------------------|----------------------------------------|
| Lint (golangci-lint)       | Stage 1                         | Hard fail                              |
| Race-detector unit tests   | Stage 2                         | Hard fail                              |
| Coverage ≥ `COVERAGE_MIN`  | Stage 2 (`coverage-gate.sh`)    | Hard fail                              |
| SonarQube Quality Gate     | Stage 3 (`qualitygate.wait`)    | Hard fail                              |
| sha256 verify on host      | Stage 6 (`deploy.sh`)           | Hard fail (binary mismatch)            |
| Health check after deploy  | Stage 6 (optional)              | Hard fail → triggers rollback          |
| Human approval             | Stage 6 prod only               | Pipeline waits                         |

---

## 5. Rollback

| Env       | Rollback supported? | How                                                     |
|-----------|---------------------|---------------------------------------------------------|
| `dev`     | ❌ No                | Fix-forward — push the fix to `main`; auto-redeploys     |
| `staging` | ✅ Custom pipeline   | `Run pipeline → Custom → rollback-staging`              |
| `prod`    | ✅ Custom pipeline   | `Run pipeline → Custom → rollback-prod`                 |

Dev is intentionally no-rollback: the env exists to surface bad commits, and adding a rollback there just multiplies ceremony when a follow-up push fixes it in seconds.

### Primary path — Bitbucket custom pipeline (recommended)

1. Bitbucket → **Pipelines** → **Run pipeline**
2. **Branch:** `main`. **Pipeline type:** *Custom*. Choose `rollback-staging` or `rollback-prod`.
3. Enter `ROLLBACK_VERSION`:
   - **prod** uses semver tag keys, e.g. `v1.3.7`
   - **staging** uses short commit SHA keys (because staging is fed by `main` pushes, not tags), e.g. `abc1234`. Find prior values from `aws s3 ls s3://$ARTIFACT_BUCKET/url-shortener/` or by reading `CURRENT_VERSION` on the host before rollback.
4. The step runs `deploy.sh` with `DEPLOY_VERSION=$ROLLBACK_VERSION`:
   - SSHes to the env host
   - `aws s3 cp` the requested version from `s3://$ARTIFACT_BUCKET/url-shortener/$ROLLBACK_VERSION/`
   - sha256-verifies, flips the symlink, restarts the service
   - Asserts `systemctl is-active`
5. The Deployment shows up in Bitbucket's deployment history with the rollback version.

No rebuild — every prior version is already in S3 and the host already has it (or fetches it). Typical TTR: under 60s.

> **Caveat — unit file is re-rendered.** A rollback runs `deploy.sh`, which re-installs the systemd unit from the *current* `main`. The binary is the old version; the unit is the newest. Almost always desired (security hardening, log changes), but if the bug being rolled back lives in the unit file itself, the rollback won't undo it — revert the unit change in `main` first, then roll back.

### Fallback A — re-run a previous green deploy

If the custom pipeline is unavailable, re-run the deploy step of the previous green pipeline from the Bitbucket Pipelines UI. Same effect, but limited to versions that have a corresponding pipeline run still in history.

### Fallback B — manual host rollback (last 5 releases kept on disk)

```bash
ssh ubuntu@<host>
ls /opt/url-shortener/releases/                # last 5 versions
sudo ln -sfn /opt/url-shortener/releases/<prev>/url_shortener \
             /opt/url-shortener/url_shortener
sudo systemctl restart url-shortener
cat /opt/url-shortener/CURRENT_VERSION         # (update this if you want)
```

### Fallback C — pull any historical version directly from S3

Use this when the version you want is older than the 5 retained on disk.

```bash
ssh ubuntu@<host>
V=v1.3.7
sudo mkdir -p /opt/url-shortener/releases/$V
sudo aws s3 cp s3://$ARTIFACT_BUCKET/url-shortener/$V/url_shortener \
               /opt/url-shortener/releases/$V/url_shortener \
               --region $AWS_REGION
sudo aws s3 cp s3://$ARTIFACT_BUCKET/url-shortener/$V/url_shortener.sha256 \
               /opt/url-shortener/releases/$V/url_shortener.sha256 \
               --region $AWS_REGION
cd /opt/url-shortener/releases/$V && sudo sha256sum -c url_shortener.sha256
sudo chmod +x /opt/url-shortener/releases/$V/url_shortener
sudo ln -sfn /opt/url-shortener/releases/$V/url_shortener \
             /opt/url-shortener/url_shortener
sudo systemctl restart url-shortener
```

### Post-rollback follow-up

A rollback should always be paired with:
1. A bug write-up + reproducer (jira/issue)
2. A revert PR or fix-forward PR into `main`
3. A new tag for the next release (`v1.3.8` after rolling prod back to `v1.3.7`)

---

## 6. Local pre-push parity

```bash
golangci-lint run --timeout 5m ./...
go test -race -coverprofile=coverage-unit.out -covermode=atomic ./...
./scripts/ci/coverage-gate.sh coverage-unit.out 75
# For full integration coverage (requires Docker):
go test -tags=integration -race -timeout=15m -coverprofile=coverage.out -covermode=atomic ./internal/...
./scripts/ci/coverage-gate.sh coverage.out 75
```

This mirrors stages 1–2 exactly, so what you see locally is what CI sees.
