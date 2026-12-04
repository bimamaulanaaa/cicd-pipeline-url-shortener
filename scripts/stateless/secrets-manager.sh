#!/usr/bin/env bash
set -euo pipefail

source /home/ubuntu/provision/.env.generated

echo "==> Creating AWS Secrets Manager secret..."

if ! command -v aws &>/dev/null; then
  apt-get -o DPkg::Lock::Timeout=120 update -qq || true
  apt-get -o DPkg::Lock::Timeout=120 install -y -qq unzip curl
  curl -fsSL "https://awscli.amazonaws.com/awscli-exe-linux-x86_64.zip" -o /tmp/awscliv2.zip
  unzip -qo /tmp/awscliv2.zip -d /tmp
  /tmp/aws/install --update
  rm -rf /tmp/aws /tmp/awscliv2.zip
fi

SECRET_JSON=$(cat <<JSON
{
  "SERVER_PORT": "8080",
  "BASE_URL": "https://${DOMAIN}",
  "DB_HOST": "${PG_PRIVATE_DNS}",
  "DB_PORT": "5432",
  "DB_USER": "url_shortener",
  "DB_PASSWORD": "${PG_PASSWORD}",
  "DB_NAME": "url_shortener",
  "DB_SSLMODE": "disable",
  "REDIS_HOST": "${REDIS_PRIVATE_DNS}",
  "REDIS_PORT": "6379",
  "REDIS_PASSWORD": "${REDIS_PASSWORD}",
  "REDIS_DB": "0",
  "RABBITMQ_HOST": "${RABBITMQ_PRIVATE_DNS}",
  "RABBITMQ_PORT": "5671",
  "RABBITMQ_USER": "url_shortener",
  "RABBITMQ_PASSWORD": "${RABBITMQ_PASSWORD}",
  "RABBITMQ_VHOST": "url_shortener",
  "REDIS_TLS_ENABLED": "false",
  "RABBITMQ_TLS_ENABLED": "true",
  "AWS_REGION": "${AWS_REGION}",
  "S3_BUCKET": "${S3_BUCKET}",
  "USE_IAM_ROLE": "true",
  "AWS_ACCESS_KEY_ID": "",
  "AWS_SECRET_ACCESS_KEY": ""
}
JSON
)

if aws secretsmanager describe-secret --secret-id "$SECRET_NAME" --region "$AWS_REGION" &>/dev/null; then
  aws secretsmanager put-secret-value \
    --secret-id "$SECRET_NAME" \
    --region "$AWS_REGION" \
    --secret-string "$SECRET_JSON"
  echo "==> Secret updated"
else
  aws secretsmanager create-secret \
    --name "$SECRET_NAME" \
    --region "$AWS_REGION" \
    --secret-string "$SECRET_JSON"
  echo "==> Secret created"
fi
