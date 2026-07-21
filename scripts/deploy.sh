#!/usr/bin/env bash
set -Eeuo pipefail

repo_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_dir"

environment="${ENVIRONMENT:-dev}"
region="${AWS_REGION:-ap-southeast-1}"
project_name="${PROJECT_NAME:-personal-page}"
desired_count="${BACKEND_DESIRED_COUNT:-1}"

: "${VPC_ID:?Set VPC_ID to the target VPC ID}"
: "${PRIVATE_SUBNET_IDS:?Set PRIVATE_SUBNET_IDS to at least two comma-separated private subnet IDs}"
: "${DATABASE_ENDPOINT:?Set DATABASE_ENDPOINT to the native RDS/Aurora writer endpoint}"
: "${DATABASE_NAME:?Set DATABASE_NAME to the PostgreSQL database name}"
: "${DATABASE_USER:?Set DATABASE_USER to the PostgreSQL role granted rds_iam}"
: "${DATABASE_RESOURCE_ID:?Set DATABASE_RESOURCE_ID to the RDS/Aurora resource ID used by rds-db:connect}"
: "${DATABASE_SECURITY_GROUP_ID:?Set DATABASE_SECURITY_GROUP_ID to the security group attached to the database}"
database_port="${DATABASE_PORT:-5432}"

case "$environment" in
  dev|prod) ;;
  *) echo "ENVIRONMENT must be dev or prod" >&2; exit 2 ;;
esac

for command_name in aws docker npm sam; do
  command -v "$command_name" >/dev/null 2>&1 || {
    echo "Required command not found: $command_name" >&2
    exit 127
  }
done

registry_stack="${project_name}-registry"
application_stack="${project_name}-${environment}"

echo "Deploying the shared backend registry..."
aws cloudformation deploy \
  --region "$region" \
  --stack-name "$registry_stack" \
  --template-file infra/ecr.yaml \
  --parameter-overrides "ProjectName=$project_name" \
  --no-fail-on-empty-changeset

repository_uri="$(aws cloudformation describe-stacks \
  --region "$region" \
  --stack-name "$registry_stack" \
  --query 'Stacks[0].Outputs[?OutputKey==`RepositoryUri`].OutputValue' \
  --output text)"

account_id="$(aws sts get-caller-identity --query Account --output text)"
registry_host="${account_id}.dkr.ecr.${region}.amazonaws.com"
image_tag="$(git rev-parse --short=12 HEAD 2>/dev/null || date -u +%Y%m%d%H%M%S)"
image_uri="${repository_uri}:${image_tag}"

echo "Building and pushing backend image ${image_uri}..."
aws ecr get-login-password --region "$region" | docker login --username AWS --password-stdin "$registry_host"
docker build --platform linux/amd64 --tag "$image_uri" backend
docker push "$image_uri"

echo "Building the Lambda artifact..."
npm --prefix front run build:lambda

echo "Deploying application stack ${application_stack}..."
sam deploy \
  --region "$region" \
  --stack-name "$application_stack" \
  --template-file infra/template.yaml \
  --resolve-s3 \
  --capabilities CAPABILITY_IAM \
  --no-confirm-changeset \
  --no-fail-on-empty-changeset \
  --parameter-overrides \
    "ProjectName=$project_name" \
    "Environment=$environment" \
    "VpcId=$VPC_ID" \
    "PrivateSubnetIds=$PRIVATE_SUBNET_IDS" \
    "BackendImageUri=$image_uri" \
    "DatabaseEndpoint=$DATABASE_ENDPOINT" \
    "DatabasePort=$database_port" \
    "DatabaseName=$DATABASE_NAME" \
    "DatabaseUser=$DATABASE_USER" \
    "DatabaseResourceId=$DATABASE_RESOURCE_ID" \
    "DatabaseSecurityGroupId=$DATABASE_SECURITY_GROUP_ID" \
    "BackendDesiredCount=$desired_count"

aws cloudformation describe-stacks \
  --region "$region" \
  --stack-name "$application_stack" \
  --query 'Stacks[0].Outputs' \
  --output table
