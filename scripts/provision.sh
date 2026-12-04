#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PROJECT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
TMP_DIR="$PROJECT_DIR/tmp"
SSH_USER="ubuntu"
SSH_KEY="$HOME/.ssh/challenge2-admin-key.pem"
SSH_OPTS="-i $SSH_KEY"

cleanup() {
  rm -rf "$TMP_DIR"
  unset PG_PASSWORD REDIS_PASSWORD RABBITMQ_PASSWORD
  unset STATELESS_PUBLIC_IP STATELESS_PRIVATE_IP STATEFUL_PRIVATE_IP
  unset SSH_KEY SSH_OPTS ENV_FILE
  unset DOMAIN SECRET_NAME PG_PRIVATE_DNS REDIS_PRIVATE_DNS RABBITMQ_PRIVATE_DNS
  unset S3_BUCKET AWS_REGION ENV env_choice confirm STATEFUL_EC2_NAME
}
trap cleanup EXIT

mkdir -p "$TMP_DIR"

echo "==> URL Shortener — Provisioning"
echo ""
echo "Select environment:"
echo "  1) dev"
echo "  2) staging"
echo "  3) prod"
read -rp "Choice [1-3]: " env_choice

case $env_choice in
  1) ENV="dev" ;;
  2) ENV="staging" ;;
  3) ENV="prod" ;;
  *) echo "Invalid choice"; exit 1 ;;
esac

DOMAIN="url7-${ENV}.example.com"
SECRET_NAME="urlshortener-secretsmanager-${ENV}"
S3_BUCKET="example-urlshortener-artifacts"
AWS_REGION="ap-southeast-3"

case $ENV in
  prod)
    PG_PRIVATE_DNS="url7-prod-postgre.private.example.com"
    REDIS_PRIVATE_DNS="url7-prod-redis.private.example.com"
    RABBITMQ_PRIVATE_DNS="url7-prod-rabbitmq.private.example.com"
    ;;
  *)
    PG_PRIVATE_DNS="url7-postgresql-${ENV}.private.example.com"
    REDIS_PRIVATE_DNS="url7-redis-${ENV}.private.example.com"
    RABBITMQ_PRIVATE_DNS="url7-rabbitmq-${ENV}.private.example.com"
    ;;
esac

echo ""
echo "==> Resolving IPs from DNS..."

STATELESS_PUBLIC_IP=$(dig +short "$DOMAIN" | tail -1)
if [[ -z "$STATELESS_PUBLIC_IP" ]]; then
  echo "ERROR: Could not resolve $DOMAIN"
  exit 1
fi

STATEFUL_EC2_NAME="urlshortener-stateful-${ENV}"
STATEFUL_PRIVATE_IP=$(aws ec2 describe-instances \
  --filters "Name=tag:Name,Values=${STATEFUL_EC2_NAME}" "Name=instance-state-name,Values=running" \
  --query "Reservations[0].Instances[0].PrivateIpAddress" \
  --output text \
  --region "$AWS_REGION")
if [[ -z "$STATEFUL_PRIVATE_IP" || "$STATEFUL_PRIVATE_IP" == "None" ]]; then
  echo "ERROR: Could not find running EC2 '${STATEFUL_EC2_NAME}' in ${AWS_REGION}"
  exit 1
fi

STATELESS_PRIVATE_IP=$(aws ec2 describe-instances \
  --filters "Name=ip-address,Values=${STATELESS_PUBLIC_IP}" "Name=instance-state-name,Values=running" \
  --query "Reservations[0].Instances[0].PrivateIpAddress" \
  --output text \
  --region "$AWS_REGION")
if [[ -z "$STATELESS_PRIVATE_IP" || "$STATELESS_PRIVATE_IP" == "None" ]]; then
  echo "ERROR: Could not find running EC2 for $DOMAIN"
  exit 1
fi

ENV_FILE="$TMP_DIR/.env.generated"
if [[ -f "$SCRIPT_DIR/.env.generated" ]] && grep -q "^ENV=${ENV}$" "$SCRIPT_DIR/.env.generated"; then
  source "$SCRIPT_DIR/.env.generated"
  echo "(Reusing existing passwords from .env.generated)"
else
  PG_PASSWORD=$(openssl rand -base64 48 | tr -dc 'a-zA-Z0-9' | head -c 32)
  REDIS_PASSWORD=$(openssl rand -base64 48 | tr -dc 'a-zA-Z0-9' | head -c 32)
  RABBITMQ_PASSWORD=$(openssl rand -base64 48 | tr -dc 'a-zA-Z0-9' | head -c 32)
fi

echo ""
echo "=========================================="
echo "  Environment : $ENV"
echo "  Domain      : $DOMAIN"
echo "  Stateful DB : $PG_PRIVATE_DNS"
echo "  Passwords   : generated ✓"
echo "=========================================="

cat > "$ENV_FILE" <<EOF
ENV=$ENV
STATELESS_PUBLIC_IP=$STATELESS_PUBLIC_IP
STATELESS_PRIVATE_IP=$STATELESS_PRIVATE_IP
STATEFUL_PRIVATE_IP=$STATEFUL_PRIVATE_IP
DOMAIN=$DOMAIN
PG_PRIVATE_DNS=$PG_PRIVATE_DNS
REDIS_PRIVATE_DNS=$REDIS_PRIVATE_DNS
RABBITMQ_PRIVATE_DNS=$RABBITMQ_PRIVATE_DNS
PG_PASSWORD=$PG_PASSWORD
REDIS_PASSWORD=$REDIS_PASSWORD
RABBITMQ_PASSWORD=$RABBITMQ_PASSWORD
SECRET_NAME=$SECRET_NAME
S3_BUCKET=$S3_BUCKET
AWS_REGION=$AWS_REGION
EOF

cp "$ENV_FILE" "$SCRIPT_DIR/.env.generated"

echo "==> Building Go binary for linux/amd64..."
cd "$PROJECT_DIR"
GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o "$TMP_DIR/url-shortener" ./cmd/server

jump_ssh() { ssh -i "$SSH_KEY" -o ProxyCommand="ssh -i $SSH_KEY -W %h:%p ${SSH_USER}@${STATELESS_PUBLIC_IP}" "$@"; }
jump_scp() { scp -i "$SSH_KEY" -o ProxyCommand="ssh -i $SSH_KEY -W %h:%p ${SSH_USER}@${STATELESS_PUBLIC_IP}" "$@"; }

echo "==> Deploying stateful..."
jump_ssh ${SSH_USER}@${STATEFUL_PRIVATE_IP} "mkdir -p ~/provision/stateful"
jump_scp "$ENV_FILE" ${SSH_USER}@${STATEFUL_PRIVATE_IP}:~/provision/
jump_scp "$SCRIPT_DIR"/stateful/*.sh ${SSH_USER}@${STATEFUL_PRIVATE_IP}:~/provision/stateful/
jump_ssh ${SSH_USER}@${STATEFUL_PRIVATE_IP} "chmod +x ~/provision/stateful/*.sh && sudo ~/provision/stateful/setup.sh"

echo "==> Retrieving RabbitMQ CA certificate..."
jump_scp ${SSH_USER}@${STATEFUL_PRIVATE_IP}:/etc/rabbitmq/ssl/ca-cert.pem "$TMP_DIR/.rabbitmq-ca.pem"

echo "==> Deploying stateless..."
ssh $SSH_OPTS ${SSH_USER}@${STATELESS_PUBLIC_IP} "mkdir -p ~/provision/stateless"
scp $SSH_OPTS "$ENV_FILE" "$TMP_DIR/.rabbitmq-ca.pem" "$TMP_DIR/url-shortener" ${SSH_USER}@${STATELESS_PUBLIC_IP}:~/provision/
scp $SSH_OPTS "$SCRIPT_DIR"/stateless/*.sh ${SSH_USER}@${STATELESS_PUBLIC_IP}:~/provision/stateless/
ssh $SSH_OPTS ${SSH_USER}@${STATELESS_PUBLIC_IP} "chmod +x ~/provision/stateless/*.sh && sudo ~/provision/stateless/setup.sh"

echo "==> Setting up monitoring on stateless..."
ssh $SSH_OPTS ${SSH_USER}@${STATELESS_PUBLIC_IP} "mkdir -p ~/provision/monitoring"
scp $SSH_OPTS \
  "$SCRIPT_DIR/monitoring/alloy-stateless.sh" \
  "$PROJECT_DIR/deploy/alloy/stateless.alloy" \
  ${SSH_USER}@${STATELESS_PUBLIC_IP}:~/provision/monitoring/
ssh $SSH_OPTS ${SSH_USER}@${STATELESS_PUBLIC_IP} "chmod +x ~/provision/monitoring/alloy-stateless.sh && sudo ~/provision/monitoring/alloy-stateless.sh"

echo "==> Setting up monitoring on stateful..."
jump_ssh ${SSH_USER}@${STATEFUL_PRIVATE_IP} "mkdir -p ~/provision/monitoring"
jump_scp \
  "$SCRIPT_DIR/monitoring/alloy-stateful.sh" \
  "$PROJECT_DIR/deploy/alloy/stateful.alloy" \
  ${SSH_USER}@${STATEFUL_PRIVATE_IP}:~/provision/monitoring/
jump_ssh ${SSH_USER}@${STATEFUL_PRIVATE_IP} "chmod +x ~/provision/monitoring/alloy-stateful.sh && sudo ~/provision/monitoring/alloy-stateful.sh"

echo ""
echo "==> Provisioning complete!"
echo "  Health: https://$DOMAIN/health"
