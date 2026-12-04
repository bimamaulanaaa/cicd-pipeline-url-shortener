#!/usr/bin/env bash
set -euo pipefail

source /home/ubuntu/provision/.env.generated

echo "==> Installing PostgreSQL..."
apt-get -o DPkg::Lock::Timeout=120 install -y -qq postgresql postgresql-contrib

PG_CONF=$(find /etc/postgresql -name postgresql.conf | head -1)
PG_HBA=$(find /etc/postgresql -name pg_hba.conf | head -1)
PG_VERSION_DIR=$(dirname "$PG_CONF")

sed -i "s/^#\?listen_addresses\s*=.*/listen_addresses = 'localhost,${STATEFUL_PRIVATE_IP}'/" "$PG_CONF"

if ! grep -q "${STATELESS_PRIVATE_IP}/32" "$PG_HBA"; then
  echo "host    url_shortener   url_shortener   ${STATELESS_PRIVATE_IP}/32   scram-sha-256" >> "$PG_HBA"
fi

systemctl restart postgresql
systemctl enable postgresql

sudo -u postgres psql -tc "SELECT 1 FROM pg_roles WHERE rolname='url_shortener'" | grep -q 1 || \
  sudo -u postgres psql -c "CREATE USER url_shortener WITH PASSWORD '$(grep PG_PASSWORD /home/ubuntu/provision/.env.generated | cut -d= -f2)';"

sudo -u postgres psql -c "ALTER USER url_shortener WITH PASSWORD '$(grep PG_PASSWORD /home/ubuntu/provision/.env.generated | cut -d= -f2)';"

sudo -u postgres psql -tc "SELECT 1 FROM pg_database WHERE datname='url_shortener'" | grep -q 1 || \
  sudo -u postgres psql -c "CREATE DATABASE url_shortener OWNER url_shortener;"

sudo -u postgres psql -c "GRANT ALL PRIVILEGES ON DATABASE url_shortener TO url_shortener;" 2>/dev/null || true

echo "==> PostgreSQL ready"
