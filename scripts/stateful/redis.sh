#!/usr/bin/env bash
set -euo pipefail

source /home/ubuntu/provision/.env.generated

echo "==> Installing Redis..."
apt-get -o DPkg::Lock::Timeout=120 install -y -qq redis-server

REDIS_CONF="/etc/redis/redis.conf"

sed -i "s/^bind 127\.0\.0\.1.*/bind 127.0.0.1 ${STATEFUL_PRIVATE_IP}/" "$REDIS_CONF"
sed -i "s/^# requirepass foobared/requirepass ${REDIS_PASSWORD}/" "$REDIS_CONF"
sed -i "s/^requirepass .*/requirepass ${REDIS_PASSWORD}/" "$REDIS_CONF"

systemctl restart redis-server
systemctl enable redis-server

REDISCLI_AUTH="${REDIS_PASSWORD}" redis-cli -h 127.0.0.1 ping

echo "==> Redis ready"
