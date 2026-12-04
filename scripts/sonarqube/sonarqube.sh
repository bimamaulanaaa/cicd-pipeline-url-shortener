#!/usr/bin/env bash
set -euo pipefail

source /home/ubuntu/provision/.env.sonarqube

apt-get -o DPkg::Lock::Timeout=120 update -qq || true
apt-get -o DPkg::Lock::Timeout=120 upgrade -y -qq
apt-get -o DPkg::Lock::Timeout=120 install -y -qq openjdk-17-jdk unzip

sysctl -w vm.max_map_count=524288
sysctl -w fs.file-max=131072
grep -q "vm.max_map_count" /etc/sysctl.conf || echo "vm.max_map_count=524288" >> /etc/sysctl.conf
grep -q "fs.file-max" /etc/sysctl.conf || echo "fs.file-max=131072" >> /etc/sysctl.conf

cat > /etc/security/limits.d/99-sonarqube.conf <<EOF
sonarqube   -   nofile   131072
sonarqube   -   nproc    8192
EOF

id sonarqube &>/dev/null || useradd -r -m -d /opt/sonarqube -s /bin/bash sonarqube

if [ ! -f /opt/sonarqube/bin/linux-x86-64/sonar.sh ]; then
  echo "==> Downloading SonarQube ${SONAR_VERSION}..."
  cd /tmp
  wget -q "https://binaries.sonarsource.com/Distribution/sonarqube/sonarqube-${SONAR_VERSION}.zip"
  unzip -qo "sonarqube-${SONAR_VERSION}.zip"
  cp -rn "sonarqube-${SONAR_VERSION}/"* /opt/sonarqube/
  rm -rf "sonarqube-${SONAR_VERSION}" "sonarqube-${SONAR_VERSION}.zip"
fi

sed -i '/^sonar\.web\.host=/d; /^sonar\.web\.port=/d' /opt/sonarqube/conf/sonar.properties
grep -q '^sonar\.web\.host=' /opt/sonarqube/conf/sonar.properties || echo "sonar.web.host=0.0.0.0" >> /opt/sonarqube/conf/sonar.properties
grep -q '^sonar\.web\.port=' /opt/sonarqube/conf/sonar.properties || echo "sonar.web.port=9000" >> /opt/sonarqube/conf/sonar.properties

chown -R sonarqube:sonarqube /opt/sonarqube

cat > /etc/systemd/system/sonarqube.service <<EOF
[Unit]
Description=SonarQube Code Quality Server
After=network.target

[Service]
Type=forking
User=sonarqube
Group=sonarqube
ExecStart=/opt/sonarqube/bin/linux-x86-64/sonar.sh start
ExecStop=/opt/sonarqube/bin/linux-x86-64/sonar.sh stop
LimitNOFILE=131072
LimitNPROC=8192
Restart=on-failure
RestartSec=10

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable sonarqube
systemctl restart sonarqube

echo "==> Waiting for SonarQube to start..."
for i in $(seq 1 60); do
  if curl -sf http://localhost:9000/api/system/status | grep -q '"UP"'; then
    echo "==> SonarQube ready"
    exit 0
  fi
  sleep 5
done

echo "ERROR: SonarQube did not start within 5 minutes"
journalctl -u sonarqube --no-pager -n 20
exit 1
