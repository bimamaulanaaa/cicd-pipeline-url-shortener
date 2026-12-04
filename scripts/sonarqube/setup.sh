#!/usr/bin/env bash
set -euo pipefail

source /home/ubuntu/provision/.env.sonarqube

echo "==> SonarQube setup"

/home/ubuntu/provision/sonarqube/sonarqube.sh
/home/ubuntu/provision/sonarqube/nginx.sh
/home/ubuntu/provision/sonarqube/certbot.sh

echo "==> SonarQube setup complete"
