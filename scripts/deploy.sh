#!/usr/bin/env bash
set -Eeuo pipefail

repo_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_dir"

environment="${ENVIRONMENT:-dev}"
region="${AWS_REGION:-ap-southeast-1}"
project_name="${PROJECT_NAME:-personal-page}"
desired_count="${BACKEND_DESIRED_COUNT:-1}"
canary_percent="${BACKEND_CANARY_PERCENT:-5}"
canary_bake_time="${BACKEND_CANARY_BAKE_TIME_MINUTES:-10}"
backend_bake_time="${BACKEND_BAKE_TIME_MINUTES:-10}"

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

stack_lookup="$(aws cloudformation describe-stacks \
  --region "$region" \
  --stack-name "$application_stack" \
  --query 'Stacks[0].StackStatus' \
  --output text 2>&1)" && stack_exists=true || stack_exists=false

backend_lane="${BACKEND_LANE:-}"
if [[ -z "$backend_lane" ]]; then
  if [[ "$stack_exists" == true ]]; then
    current_backend_lane="$(aws cloudformation describe-stacks \
      --region "$region" \
      --stack-name "$application_stack" \
      --query 'Stacks[0].Parameters[?ParameterKey==`BackendLane`].ParameterValue' \
      --output text)"
    case "$current_backend_lane" in
      blue) backend_lane="green" ;;
      green) backend_lane="blue" ;;
      ""|None) backend_lane="green" ;;
      *) echo "Unexpected BackendLane in ${application_stack}: ${current_backend_lane}" >&2; exit 2 ;;
    esac
  elif [[ "$stack_lookup" == *"does not exist"* ]]; then
    backend_lane="blue"
  else
    echo "$stack_lookup" >&2
    exit 1
  fi
fi

case "$backend_lane" in
  blue|green) ;;
  *) echo "BACKEND_LANE must be blue or green" >&2; exit 2 ;;
esac

if [[ "$stack_exists" == true ]]; then
  cluster_name="$(aws cloudformation describe-stacks \
    --region "$region" \
    --stack-name "$application_stack" \
    --query 'Stacks[0].Outputs[?OutputKey==`ClusterName`].OutputValue' \
    --output text)"
  service_name="$(aws cloudformation describe-stacks \
    --region "$region" \
    --stack-name "$application_stack" \
    --query 'Stacks[0].Outputs[?OutputKey==`ServiceName`].OutputValue' \
    --output text)"

  if [[ -n "$cluster_name" && "$cluster_name" != "None" && -n "$service_name" && "$service_name" != "None" ]]; then
    service_registry_count="$(aws ecs describe-services \
      --region "$region" \
      --cluster "$cluster_name" \
      --services "$service_name" \
      --query 'length(services[0].serviceRegistries)' \
      --output text)"

    if [[ "$service_registry_count" != "0" ]]; then
      deployment_strategy="$(aws ecs describe-services \
        --region "$region" \
        --cluster "$cluster_name" \
        --services "$service_name" \
        --query 'services[0].deploymentConfiguration.strategy' \
        --output text)"
      if [[ "$deployment_strategy" != "ROLLING" && "$deployment_strategy" != "None" ]]; then
        echo "Cannot remove legacy service registries while deployment strategy is ${deployment_strategy}." >&2
        exit 1
      fi

      echo "Removing legacy Cloud Map registration before migrating the ECS service to canary deployments..."
      aws ecs update-service \
        --region "$region" \
        --cluster "$cluster_name" \
        --service "$service_name" \
        --service-registries '[]' \
        >/dev/null
      aws ecs wait services-stable \
        --region "$region" \
        --cluster "$cluster_name" \
        --services "$service_name"
    fi
  fi
fi

echo "Backend release lane: ${backend_lane}; canary: ${canary_percent}% for ${canary_bake_time} minutes."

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
    "BackendDesiredCount=$desired_count" \
    "BackendLane=$backend_lane" \
    "BackendCanaryPercent=$canary_percent" \
    "BackendCanaryBakeTimeMinutes=$canary_bake_time" \
    "BackendBakeTimeMinutes=$backend_bake_time"

aws cloudformation describe-stacks \
  --region "$region" \
  --stack-name "$application_stack" \
  --query 'Stacks[0].Outputs' \
  --output table
