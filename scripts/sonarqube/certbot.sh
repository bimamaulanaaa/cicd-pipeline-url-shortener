#!/usr/bin/env bash
set -euo pipefail

source /home/ubuntu/provision/.env.sonarqube

apt-get -o DPkg::Lock::Timeout=120 install -y -qq certbot python3-certbot-nginx

certbot --nginx -d "${SONAR_DOMAIN}" --non-interactive --agree-tos --register-unsafely-without-email --redirect --keep-until-expiring

systemctl enable certbot.timer

echo "==> SSL ready"
