#!/usr/bin/env bash
# rollback.sh — roll back the url-shortener service to a previous release.
#
# Reads the last 5 release directories from the target host, displays them,
# and re-invokes deploy.sh with the selected (or explicitly specified) version.
# All deploy.sh environment variables are required (same as a normal deploy).
#
# Usage:
#   bash scripts/ci/rollback.sh                   # interactive: lists releases, prompts
#   ROLLBACK_TO=abc1234 bash scripts/ci/rollback.sh  # non-interactive: skip prompt
#
# Required variables (same as deploy.sh):
#   DEPLOY_HOST, DEPLOY_USER, SSH_PRIVATE_KEY
#   ARTIFACT_BUCKET, AWS_REGION
#   DEPLOY_ENV or BITBUCKET_DEPLOYMENT_ENVIRONMENT   (dev|staging|prod)
#
# Optional:
#   ROLLBACK_TO      target version (SHA7 or tag); skips the interactive prompt.
#   DEPLOY_PATH      remote install path (default: /opt/url-shortener)
#   SSH_PORT         ssh port (default: 22)
#   HEALTH_URL       post-deploy health check URL (passed through to deploy.sh)

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
DEPLOY_SH="${SCRIPT_DIR}/deploy.sh"

if [[ ! -f "$DEPLOY_SH" ]]; then
  echo "ERROR: deploy.sh not found at ${DEPLOY_SH}" >&2
  exit 2
fi

: "${DEPLOY_HOST:?DEPLOY_HOST is required}"
: "${DEPLOY_USER:?DEPLOY_USER is required}"
: "${SSH_PRIVATE_KEY:?SSH_PRIVATE_KEY is required}"

DEPLOY_PATH="${DEPLOY_PATH:-/opt/url-shortener}"
SSH_PORT="${SSH_PORT:-22}"

# ── Prepare SSH (same logic as deploy.sh) ────────────────────────────────────
KEY_FILE="$(mktemp)"
trap 'rm -f "$KEY_FILE"' EXIT

if [[ "$SSH_PRIVATE_KEY" == -----BEGIN* ]]; then
  printf '%s\n' "$SSH_PRIVATE_KEY" > "$KEY_FILE"
else
  printf '%s' "$SSH_PRIVATE_KEY" | tr -d '[:space:]' | base64 -d > "$KEY_FILE" 2>/dev/null \
    || { echo "ERROR: SSH_PRIVATE_KEY is neither raw PEM nor valid base64" >&2; exit 2; }
fi
chmod 600 "$KEY_FILE"

SSH_OPTS=(
  -i "$KEY_FILE"
  -p "$SSH_PORT"
  -o StrictHostKeyChecking=accept-new
  -o UserKnownHostsFile=/dev/null
  -o ConnectTimeout=15
)

REMOTE="${DEPLOY_USER}@${DEPLOY_HOST}"

# ── Fetch current version and available releases from the host ────────────────
echo "→ Connecting to ${REMOTE} to list available releases…"

HOST_INFO=$(ssh "${SSH_OPTS[@]}" "$REMOTE" \
  DEPLOY_PATH="$DEPLOY_PATH" bash -s <<'EOF'
set -euo pipefail
echo "CURRENT=$(cat "${DEPLOY_PATH}/CURRENT_VERSION" 2>/dev/null || echo 'unknown')"
echo "RELEASES=$(ls -1dt "${DEPLOY_PATH}/releases"/*/ 2>/dev/null | xargs -I{} basename {} | head -5 | tr '\n' ' ')"
EOF
)

CURRENT_VERSION=""
AVAILABLE_RELEASES=""
while IFS='=' read -r key value; do
  case "$key" in
    CURRENT)   CURRENT_VERSION="$value" ;;
    RELEASES)  AVAILABLE_RELEASES="$value" ;;
  esac
done <<< "$HOST_INFO"

echo ""
echo "  Current version : ${CURRENT_VERSION}"
echo "  Available (last 5):"
for rel in $AVAILABLE_RELEASES; do
  marker=""
  [[ "$rel" == "$CURRENT_VERSION" ]] && marker=" ← current"
  echo "    ${rel}${marker}"
done
echo ""

# ── Resolve target version ────────────────────────────────────────────────────
if [[ -n "${ROLLBACK_TO:-}" ]]; then
  TARGET="$ROLLBACK_TO"
  echo "→ ROLLBACK_TO set: rolling back to ${TARGET}"
else
  # Interactive prompt
  read -r -p "Enter the version to roll back to (or Ctrl-C to abort): " TARGET
fi

if [[ -z "$TARGET" ]]; then
  echo "ERROR: no target version specified." >&2
  exit 2
fi

if [[ "$TARGET" == "$CURRENT_VERSION" ]]; then
  echo "WARNING: target ${TARGET} is already the current version — redeploying anyway."
fi

# ── Delegate to deploy.sh ─────────────────────────────────────────────────────
echo "→ Rolling back to ${TARGET}…"
exec env DEPLOY_VERSION="$TARGET" bash "$DEPLOY_SH"
