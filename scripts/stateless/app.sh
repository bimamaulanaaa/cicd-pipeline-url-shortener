#!/usr/bin/env bash
set -euo pipefail

source /home/ubuntu/provision/.env.generated

echo "==> Installing RabbitMQ CA certificate..."
cp /home/ubuntu/provision/.rabbitmq-ca.pem /usr/local/share/ca-certificates/rabbitmq-ca.crt
update-ca-certificates

echo "==> Installing application..."
systemctl stop url-shortener 2>/dev/null || true
mkdir -p /opt/url-shortener
cp /home/ubuntu/provision/url-shortener /opt/url-shortener/
chmod +x /opt/url-shortener/url-shortener
chown -R ubuntu:ubuntu /opt/url-shortener

cat > /etc/systemd/system/url-shortener.service <<EOF
[Unit]
Description=URL Shortener
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=ubuntu
Group=ubuntu
WorkingDirectory=/opt/url-shortener
ExecStart=/opt/url-shortener/url-shortener
Restart=on-failure
RestartSec=5
TimeoutStopSec=15
Environment=AWS_REGION=${AWS_REGION}
Environment=SM_SECRET_NAME=${SECRET_NAME}
Environment=GIN_MODE=release
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=/opt/url-shortener

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable url-shortener
systemctl restart url-shortener

echo "==> Waiting for application health check..."
for i in $(seq 1 10); do
  if curl -sf http://localhost:8080/health > /dev/null 2>&1; then
    echo "==> Application ready"
    exit 0
  fi
  sleep 3
done

echo "ERROR: Application failed health check after 30s"
journalctl -u url-shortener --no-pager -n 20
exit 1
