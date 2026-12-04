#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PROJECT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
TMP_DIR="$PROJECT_DIR/tmp"
SSH_USER="ubuntu"
SSH_KEY="$HOME/.ssh/challenge2-admin-key.pem"
SSH_OPTS="-i $SSH_KEY"
AWS_REGION="ap-southeast-3"
EC2_NAME="urlshortener-ec2-sonarqube"
SONAR_DOMAIN="url7-sonar.example.com"
SONAR_VERSION="25.5.0.107428"

cleanup() {
  rm -rf "$TMP_DIR"
  unset SSH_KEY SSH_OPTS SONARQUBE_PUBLIC_IP ENV_FILE
  unset SONAR_DOMAIN SONAR_VERSION EC2_NAME AWS_REGION confirm
}
trap cleanup EXIT

mkdir -p "$TMP_DIR"

echo "==> SonarQube Provisioning"

SONARQUBE_PUBLIC_IP=$(aws ec2 describe-instances \
  --filters "Name=tag:Name,Values=${EC2_NAME}" "Name=instance-state-name,Values=running" \
  --query "Reservations[0].Instances[0].PublicIpAddress" \
  --output text \
  --region "${AWS_REGION}")

if [[ -z "$SONARQUBE_PUBLIC_IP" || "$SONARQUBE_PUBLIC_IP" == "None" ]]; then
  echo "ERROR: Could not find running EC2 '${EC2_NAME}' in ${AWS_REGION}"
  exit 1
fi

echo ""
echo "=========================================="
echo "  EC2    : ${EC2_NAME}"
echo "  Domain : ${SONAR_DOMAIN}"
echo "  Version: ${SONAR_VERSION}"
echo "=========================================="
echo ""
read -rp "Proceed? [y/N]: " confirm
[[ "$confirm" =~ ^[Yy]$ ]] || exit 0

ENV_FILE="${TMP_DIR}/.env.sonarqube"
cat > "$ENV_FILE" <<EOF
SONAR_DOMAIN=${SONAR_DOMAIN}
SONAR_VERSION=${SONAR_VERSION}
EOF

echo "==> Deploying SonarQube..."
ssh $SSH_OPTS ${SSH_USER}@${SONARQUBE_PUBLIC_IP} "mkdir -p ~/provision/sonarqube"
scp $SSH_OPTS "$ENV_FILE" ${SSH_USER}@${SONARQUBE_PUBLIC_IP}:~/provision/
scp $SSH_OPTS "$SCRIPT_DIR"/sonarqube/*.sh ${SSH_USER}@${SONARQUBE_PUBLIC_IP}:~/provision/sonarqube/
ssh $SSH_OPTS ${SSH_USER}@${SONARQUBE_PUBLIC_IP} "chmod +x ~/provision/sonarqube/*.sh && sudo ~/provision/sonarqube/setup.sh"

echo ""
echo "==> SonarQube provisioning complete!"
echo "  Dashboard: https://${SONAR_DOMAIN}"
