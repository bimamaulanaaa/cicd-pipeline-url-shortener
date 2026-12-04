#!/usr/bin/env bash
set -euo pipefail

source /home/ubuntu/provision/.env.generated

echo "==> Stateful setup for [$ENV] environment"

apt-get -o DPkg::Lock::Timeout=120 update -qq || true

/home/ubuntu/provision/stateful/postgresql.sh
/home/ubuntu/provision/stateful/redis.sh
/home/ubuntu/provision/stateful/rabbitmq.sh

echo "==> Stateful setup complete"
