#!/usr/bin/env bash
set -euo pipefail

source /home/ubuntu/provision/.env.sonarqube

apt-get -o DPkg::Lock::Timeout=120 install -y -qq nginx

if [ ! -f /etc/nginx/sites-available/sonarqube ]; then
cat > /etc/nginx/sites-available/sonarqube <<EOF
server {
    listen 80;
    server_name ${SONAR_DOMAIN};

    location / {
        proxy_pass http://127.0.0.1:9000;
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
    }
}
EOF
fi

ln -sf /etc/nginx/sites-available/sonarqube /etc/nginx/sites-enabled/
rm -f /etc/nginx/sites-enabled/default

nginx -t
systemctl reload nginx
systemctl enable nginx

echo "==> Nginx ready"
