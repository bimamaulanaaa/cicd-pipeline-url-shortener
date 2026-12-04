#!/usr/bin/env bash
set -euo pipefail

source /home/ubuntu/provision/.env.generated

echo "==> Stateless setup for [$ENV] environment"

apt-get -o DPkg::Lock::Timeout=120 update -qq || true

/home/ubuntu/provision/stateless/secrets-manager.sh
/home/ubuntu/provision/stateless/app.sh
/home/ubuntu/provision/stateless/nginx.sh
/home/ubuntu/provision/stateless/certbot.sh

echo "==> Stateless setup complete"
