#!/usr/bin/env bash
# deploy.sh — render the systemd unit for this environment, ship it to the
# target EC2 host, fetch the versioned binary from S3, swap the install
# symlink, and restart the url-shortener service.
#
# The runner does NOT scp the binary; S3 is the single source of truth.
# The systemd unit IS rendered+shipped by deploy.sh (template lives at
# deploy/systemd/url-shortener.service in this repo).
#
# Required Bitbucket Deployment variables (set per environment):
#   DEPLOY_HOST          ec2 hostname or IP
#   DEPLOY_USER          ssh user (typically "ubuntu")
#   SSH_PRIVATE_KEY      multi-line PEM private key (Secured variable)
#
# Required workspace/repo variables:
#   ARTIFACT_BUCKET      S3 bucket where the pipeline uploaded the binary
#   AWS_REGION           S3 region (e.g. ap-southeast-3)
#
# Required (auto-set by Bitbucket Pipelines when step has `deployment:` set):
#   BITBUCKET_DEPLOYMENT_ENVIRONMENT   one of: dev | staging | prod
#                                      → drives SM_SECRET_NAME
#
# Optional:
#   DEPLOY_ENV           override env name (when running outside Bitbucket)
#   DEPLOY_PATH          remote install path (default: /opt/url-shortener)
#   DEPLOY_SERVICE       systemd unit name (default: url-shortener)
#   SSH_PORT             ssh port (default: 22)
#   HEALTH_URL           http(s) URL to poll after deploy (default: skip)
#   DEPLOY_VERSION       version label (defaults to the BUILD step output)

set -euo pipefail

: "${DEPLOY_HOST:?DEPLOY_HOST is required}"
: "${DEPLOY_USER:?DEPLOY_USER is required}"
: "${SSH_PRIVATE_KEY:?SSH_PRIVATE_KEY is required}"
: "${ARTIFACT_BUCKET:?ARTIFACT_BUCKET is required}"
: "${AWS_REGION:?AWS_REGION is required}"

DEPLOY_PATH="${DEPLOY_PATH:-/opt/url-shortener}"
DEPLOY_SERVICE="${DEPLOY_SERVICE:-url-shortener}"
SSH_PORT="${SSH_PORT:-22}"
HEALTH_URL="${HEALTH_URL:-}"
DEPLOY_VERSION="${DEPLOY_VERSION:-${BITBUCKET_TAG:-${BITBUCKET_COMMIT:0:7}}}"

# Env name drives the Secrets Manager secret name (and could drive other
# per-env values later). Bitbucket sets BITBUCKET_DEPLOYMENT_ENVIRONMENT
# automatically; allow DEPLOY_ENV override for local/manual runs.
ENV_NAME="${DEPLOY_ENV:-${BITBUCKET_DEPLOYMENT_ENVIRONMENT:-}}"
: "${ENV_NAME:?DEPLOY_ENV or BITBUCKET_DEPLOYMENT_ENVIRONMENT is required (dev|staging|prod)}"

case "$ENV_NAME" in
  dev|staging|prod) ;;
  *) echo "ERROR: ENV_NAME must be one of: dev, staging, prod (got: $ENV_NAME)" >&2; exit 2 ;;
esac

SM_SECRET_NAME="urlshortener-secretsmanager-${ENV_NAME}"
S3_PREFIX="s3://${ARTIFACT_BUCKET}/url-shortener/${DEPLOY_VERSION}"
RELEASE_PATH="${DEPLOY_PATH}/releases/${DEPLOY_VERSION}"

UNIT_TEMPLATE="$(dirname "$0")/../../deploy/systemd/url-shortener.service"
if [[ ! -f "$UNIT_TEMPLATE" ]]; then
  echo "ERROR: systemd unit template not found at $UNIT_TEMPLATE" >&2
  exit 2
fi

# ── Render the unit template (replace ${SM_SECRET_NAME} and ${AWS_REGION}) ───
UNIT_RENDERED="$(
  sed -e "s|\${SM_SECRET_NAME}|${SM_SECRET_NAME}|g" \
      -e "s|\${AWS_REGION}|${AWS_REGION}|g" \
      "$UNIT_TEMPLATE"
)"
UNIT_B64="$(printf '%s\n' "$UNIT_RENDERED" | base64 | tr -d '\n')"

# ── Prepare SSH ──────────────────────────────────────────────────────────────
# Accept SSH_PRIVATE_KEY as either raw PEM or base64-encoded PEM. Base64 is
# strongly preferred — Bitbucket's variable storage can mangle PEM newlines,
# which surfaces as "error in libcrypto" / "Permission denied (publickey)".
KEY_FILE="$(mktemp)"
trap 'rm -f "$KEY_FILE"' EXIT

if [[ "$SSH_PRIVATE_KEY" == -----BEGIN* ]]; then
  printf '%s\n' "$SSH_PRIVATE_KEY" > "$KEY_FILE"
else
  printf '%s' "$SSH_PRIVATE_KEY" | tr -d '[:space:]' | base64 -d > "$KEY_FILE" 2>/dev/null \
    || { echo "ERROR: SSH_PRIVATE_KEY is neither raw PEM nor valid base64" >&2; exit 2; }
fi
chmod 600 "$KEY_FILE"

# Fail fast if the key is unusable, with an actionable hint.
if ! ssh-keygen -y -f "$KEY_FILE" >/dev/null 2>&1; then
  echo "ERROR: SSH_PRIVATE_KEY did not produce a usable private key." >&2
  echo "       Re-store it base64-encoded:" >&2
  echo "         cat ~/.ssh/deploy_key | base64 | tr -d '\\n'" >&2
  echo "       Paste the single-line output into the Bitbucket Secured variable." >&2
  exit 2
fi

SSH_OPTS=(
  -i "$KEY_FILE"
  -p "$SSH_PORT"
  # StrictHostKeyChecking=accept-new: trusts the host fingerprint on first
  # connection and rejects changes thereafter. Combined with UserKnownHostsFile
  # pointing to a per-run temp file, this means each pipeline run re-trusts the
  # host from scratch, giving no TOFU protection against a MITM on the *first*
  # connection of each run. Acceptable here because:
  #   (a) the host IP comes from trusted Bitbucket Deployment variables, and
  #   (b) the payload (binary) is sha256-verified independently on the host.
  # To harden further, pre-populate KNOWN_HOSTS as a Bitbucket Secured variable
  # and replace UserKnownHostsFile=/dev/null with a file seeded from it.
  -o StrictHostKeyChecking=accept-new
  -o UserKnownHostsFile=/dev/null
  -o ConnectTimeout=15
)

REMOTE="${DEPLOY_USER}@${DEPLOY_HOST}"

echo "→ Deploying ${DEPLOY_VERSION} to ${ENV_NAME} (${REMOTE}:${DEPLOY_PATH})"
echo "→ Secret: ${SM_SECRET_NAME}"
echo "→ S3:     ${S3_PREFIX}"

# Execute the install on the host. The host needs:
#   • aws CLI installed
#   • an IAM role (or static creds) with s3:GetObject on $ARTIFACT_BUCKET
#   • sudo rights for the deploy user
ssh "${SSH_OPTS[@]}" "$REMOTE" \
    DEPLOY_PATH="$DEPLOY_PATH" \
    DEPLOY_SERVICE="$DEPLOY_SERVICE" \
    RELEASE_PATH="$RELEASE_PATH" \
    DEPLOY_VERSION="$DEPLOY_VERSION" \
    S3_PREFIX="$S3_PREFIX" \
    AWS_REGION="$AWS_REGION" \
    UNIT_B64="$UNIT_B64" \
    bash -s <<'REMOTE_EOF'
set -euo pipefail

UNIT_PATH=/etc/systemd/system/url-shortener.service

# 0a) Ensure the runtime user/group referenced by the systemd unit exists.
#     Idempotent: a no-op after the first deploy.
if ! getent group url-shortener >/dev/null; then
  sudo groupadd --system url-shortener
fi
if ! id -u url-shortener >/dev/null 2>&1; then
  sudo useradd --system --no-create-home --shell /usr/sbin/nologin \
               --gid url-shortener url-shortener
fi

# 0b) Install/update the systemd unit. Writes only when content changed;
#     backs up any pre-existing unit that differs from the rendered one so
#     emergency hand-edits aren't silently lost.
NEW_TMP="$(mktemp)"
trap 'rm -f "$NEW_TMP"' EXIT
echo "$UNIT_B64" | base64 -d > "$NEW_TMP"

if [[ ! -f "$UNIT_PATH" ]] || ! cmp -s "$NEW_TMP" "$UNIT_PATH"; then
  if [[ -f "$UNIT_PATH" ]]; then
    BACKUP="${UNIT_PATH}.bak.$(date +%s)"
    echo "⚠️  unit file differs from rendered template; backing up to ${BACKUP}"
    sudo cp -p "$UNIT_PATH" "$BACKUP"
  fi
  sudo install -m 644 -o root -g root "$NEW_TMP" "$UNIT_PATH"
  sudo systemctl daemon-reload
  sudo systemctl enable url-shortener.service >/dev/null
  echo "✓ systemd unit installed/updated"
fi

# 1) Stage the release directory (writable by the deploy user; world-readable
#    so the url-shortener service user can read+execute the binary).
sudo mkdir -p "${RELEASE_PATH}"
sudo chown "$(id -un):$(id -gn)" "${RELEASE_PATH}"

# 2) Fetch the versioned binary + sha256 from S3
aws s3 cp "${S3_PREFIX}/url_shortener"        "${RELEASE_PATH}/url_shortener"        --region "${AWS_REGION}" --no-progress
aws s3 cp "${S3_PREFIX}/url_shortener.sha256" "${RELEASE_PATH}/url_shortener.sha256" --region "${AWS_REGION}" --no-progress

# 3) Verify checksum
cd "${RELEASE_PATH}"
sha256sum -c url_shortener.sha256
cd -

# 4) Atomic symlink flip + restart
sudo chmod 755 "${RELEASE_PATH}/url_shortener"
sudo ln -sfn "${RELEASE_PATH}/url_shortener" "${DEPLOY_PATH}/url_shortener"
sudo systemctl restart "${DEPLOY_SERVICE}"
sudo systemctl is-active --quiet "${DEPLOY_SERVICE}"

# 5) Record the active version + prune to last 5 releases
echo "${DEPLOY_VERSION}" | sudo tee "${DEPLOY_PATH}/CURRENT_VERSION" >/dev/null
ls -1dt "${DEPLOY_PATH}/releases"/*/ 2>/dev/null | tail -n +6 | xargs -r sudo rm -rf
REMOTE_EOF

echo "✅ ${DEPLOY_SERVICE} now running ${DEPLOY_VERSION} on ${DEPLOY_HOST} (${ENV_NAME})"

# ── Optional post-deploy health check ────────────────────────────────────────
if [[ -n "$HEALTH_URL" ]]; then
  echo "→ Probing ${HEALTH_URL}"
  for i in {1..20}; do
    if curl -fsS --max-time 5 "$HEALTH_URL" >/dev/null; then
      echo "✅ Health check passed (attempt $i)"
      exit 0
    fi
    sleep 3
  done
  echo "❌ Health check failed after 20 attempts" >&2
  exit 1
fi
