#!/usr/bin/env bash
# alloy-stateless.sh — install Grafana Alloy and deploy the canonical
# stateless config (deploy/alloy/stateless.alloy) on the stateless EC2 host.
#
# Required env vars (sourced from .env.generated, written to /etc/default/alloy):
#   ENV              deployment env tag: dev | staging | prod
#   GC_PROM_URL      Grafana Cloud Prometheus remote-write URL
#   GC_PROM_USER     Prometheus basic-auth username
#   GC_PROM_TOKEN    Prometheus basic-auth password
#   GC_LOKI_URL      Loki push URL
#   GC_LOKI_USER     Loki basic-auth username
#   GC_LOKI_TOKEN    Loki basic-auth password
#   GC_TEMPO_URL     Tempo OTLP/HTTP endpoint (no /v1/traces suffix)
#   GC_TEMPO_USER    Tempo basic-auth username
#   GC_TEMPO_TOKEN   Tempo basic-auth password
#
# The Alloy config is read from REPO_ROOT/deploy/alloy/stateless.alloy —
# this script must be called with that file present alongside it in:
#   ~/provision/monitoring/stateless.alloy
set -euo pipefail

source /home/ubuntu/provision/.env.generated

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
ALLOY_CONFIG_SRC="${SCRIPT_DIR}/stateless.alloy"

if [[ ! -f "$ALLOY_CONFIG_SRC" ]]; then
  echo "ERROR: canonical Alloy config not found at $ALLOY_CONFIG_SRC" >&2
  echo "       Copy deploy/alloy/stateless.alloy alongside this script before running." >&2
  exit 2
fi

echo "==> Installing Grafana Alloy on stateless..."

if ! command -v alloy &>/dev/null; then
  apt-get -o DPkg::Lock::Timeout=120 install -y -qq gpg
  wget -q -O - https://apt.grafana.com/gpg.key | gpg --batch --yes --dearmor -o /etc/apt/keyrings/grafana.gpg
  echo "deb [signed-by=/etc/apt/keyrings/grafana.gpg] https://apt.grafana.com stable main" > /etc/apt/sources.list.d/grafana.list
  apt-get -o DPkg::Lock::Timeout=120 update -qq || true
  apt-get -o DPkg::Lock::Timeout=120 install -y -qq alloy
fi

# Deploy the canonical config from the repo.
install -m 640 -o root -g root "$ALLOY_CONFIG_SRC" /etc/alloy/config.alloy

# Write Grafana Cloud credentials to /etc/default/alloy so Alloy picks them
# up as environment variables (sys.env(...) calls in the config).
# The file is owned by root:root and mode 640; Alloy runs as the alloy user
# which should be added to no extra group — credentials live only in the
# systemd environment drop-in, not in the config file itself.
cat > /etc/default/alloy <<ENVEOF
ENV=${ENV}
GC_PROM_URL=${GC_PROM_URL}
GC_PROM_USER=${GC_PROM_USER}
GC_PROM_TOKEN=${GC_PROM_TOKEN}
GC_LOKI_URL=${GC_LOKI_URL}
GC_LOKI_USER=${GC_LOKI_USER}
GC_LOKI_TOKEN=${GC_LOKI_TOKEN}
GC_TEMPO_URL=${GC_TEMPO_URL}
GC_TEMPO_USER=${GC_TEMPO_USER}
GC_TEMPO_TOKEN=${GC_TEMPO_TOKEN}
ENVEOF
chmod 640 /etc/default/alloy

systemctl daemon-reload
systemctl enable alloy
systemctl restart alloy

echo "==> Alloy ready on stateless"
