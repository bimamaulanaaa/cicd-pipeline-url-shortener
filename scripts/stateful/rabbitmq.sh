#!/usr/bin/env bash
set -euo pipefail

source /home/ubuntu/provision/.env.generated

echo "==> Installing RabbitMQ..."
apt-get -o DPkg::Lock::Timeout=120 install -y -qq rabbitmq-server

rabbitmq-plugins enable rabbitmq_management

echo "==> Generating TLS certificates..."
mkdir -p /etc/rabbitmq/ssl
cd /etc/rabbitmq/ssl

if [ ! -f ca-key.pem ]; then
  openssl genrsa -out ca-key.pem 4096
  openssl req -new -x509 -key ca-key.pem -out ca-cert.pem -days 3650 \
    -subj "/CN=URL Shortener RabbitMQ CA"
fi

if [ ! -f server-cert.pem ]; then
  openssl genrsa -out server-key.pem 4096
  openssl req -new -key server-key.pem -out server-csr.pem \
    -subj "/CN=${RABBITMQ_PRIVATE_DNS}" \
    -addext "subjectAltName=DNS:${RABBITMQ_PRIVATE_DNS},IP:${STATEFUL_PRIVATE_IP}"
  openssl x509 -req -in server-csr.pem \
    -CA ca-cert.pem -CAkey ca-key.pem -CAcreateserial \
    -out server-cert.pem -days 3650 \
    -copy_extensions copyall
fi

chown -R rabbitmq:rabbitmq /etc/rabbitmq/ssl
chmod 600 /etc/rabbitmq/ssl/*.pem
chmod 644 /etc/rabbitmq/ssl/ca-cert.pem

cat > /etc/rabbitmq/rabbitmq.conf <<CONF
listeners.tcp = none
listeners.ssl.default = 5671

ssl_options.cacertfile = /etc/rabbitmq/ssl/ca-cert.pem
ssl_options.certfile = /etc/rabbitmq/ssl/server-cert.pem
ssl_options.keyfile = /etc/rabbitmq/ssl/server-key.pem
ssl_options.verify = verify_none
ssl_options.fail_if_no_peer_cert = false

management.ssl.port = 15671
management.ssl.cacertfile = /etc/rabbitmq/ssl/ca-cert.pem
management.ssl.certfile = /etc/rabbitmq/ssl/server-cert.pem
management.ssl.keyfile = /etc/rabbitmq/ssl/server-key.pem
CONF

cat > /etc/rabbitmq/rabbitmq-env.conf <<ENVCONF
NODE_IP_ADDRESS=${STATEFUL_PRIVATE_IP}
ENVCONF

systemctl restart rabbitmq-server
systemctl enable rabbitmq-server

rabbitmqctl list_vhosts | grep -q url_shortener || rabbitmqctl add_vhost url_shortener
rabbitmqctl list_users | grep -q url_shortener || rabbitmqctl add_user url_shortener "$(grep RABBITMQ_PASSWORD /home/ubuntu/provision/.env.generated | cut -d= -f2)"
rabbitmqctl change_password url_shortener "$(grep RABBITMQ_PASSWORD /home/ubuntu/provision/.env.generated | cut -d= -f2)"
rabbitmqctl set_permissions -p url_shortener url_shortener ".*" ".*" ".*"
rabbitmqctl set_user_tags url_shortener management
rabbitmqctl list_users | grep -q guest && rabbitmqctl delete_user guest || true

echo "==> RabbitMQ ready (TLS on 5671)"
