#!/usr/bin/env bash
set -euo pipefail

source /home/ubuntu/provision/.env.generated

echo "==> Installing Certbot..."
apt-get -o DPkg::Lock::Timeout=120 install -y -qq certbot python3-certbot-nginx

echo "==> Obtaining SSL certificate for ${DOMAIN}..."
certbot --nginx -d "${DOMAIN}" --non-interactive --agree-tos --register-unsafely-without-email --redirect --keep-until-expiring

systemctl enable certbot.timer

echo "==> SSL ready"
