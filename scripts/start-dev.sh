#!/usr/bin/env bash
set -Eeuo pipefail

repo_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
config_file="${DEV_ENV_FILE:-$repo_dir/infra/parameters/dev.env}"
state_file="${DEV_STATE_FILE:-$repo_dir/infra/parameters/dev-stop.state.env}"

if [[ ! -f "$config_file" ]]; then
  echo "Missing dev configuration: $config_file" >&2
  exit 1
fi

set -a
# shellcheck disable=SC1090
source "$config_file"
set +a

if [[ -f "$state_file" ]]; then
  # shellcheck disable=SC1090
  source "$state_file"
fi

region="${AWS_REGION:-${STOPPED_AWS_REGION:-ap-southeast-1}}"
environment="${ENVIRONMENT:-dev}"
project_name="${PROJECT_NAME:-personal-page}"
nat_public_subnet_id="${NAT_PUBLIC_SUBNET_ID:-${STOPPED_NAT_PUBLIC_SUBNET_ID:-}}"
private_route_table_ids="${PRIVATE_ROUTE_TABLE_IDS:-${STOPPED_PRIVATE_ROUTE_TABLE_IDS:-}}"
wait_interval_seconds="${DEV_WAIT_INTERVAL_SECONDS:-15}"
wait_max_attempts="${DEV_WAIT_MAX_ATTEMPTS:-160}"

if [[ "$environment" != "dev" ]]; then
  echo "Refusing to start environment '$environment'; this script only operates on dev." >&2
  exit 2
fi

for command_name in aws docker npm sam; do
  command -v "$command_name" >/dev/null 2>&1 || {
    echo "Required command not found: $command_name" >&2
    exit 127
  }
done

: "${VPC_ID:?Set VPC_ID in $config_file}"
: "${DATABASE_ENDPOINT:?Set DATABASE_ENDPOINT in $config_file}"

if [[ -z "$nat_public_subnet_id" || -z "$private_route_table_ids" ]]; then
  echo "Missing NAT restart metadata." >&2
  echo "Run stop-dev.sh first, or set NAT_PUBLIC_SUBNET_ID and PRIVATE_ROUTE_TABLE_IDS in $config_file." >&2
  exit 1
fi

wait_for_database_status() {
  local kind="$1"
  local identifier="$2"
  local expected_status="$3"
  local attempt current_status previous_status=""

  for ((attempt = 1; attempt <= wait_max_attempts; attempt++)); do
    if [[ "$kind" == "instance" ]]; then
      current_status="$(aws rds describe-db-instances \
        --region "$region" \
        --db-instance-identifier "$identifier" \
        --query 'DBInstances[0].DBInstanceStatus' \
        --output text)"
    else
      current_status="$(aws rds describe-db-clusters \
        --region "$region" \
        --db-cluster-identifier "$identifier" \
        --query 'DBClusters[0].Status' \
        --output text)"
    fi

    if [[ "$current_status" == "$expected_status" ]]; then
      echo "Database $identifier reached state '$expected_status'."
      return
    fi
    if [[ "$current_status" != "$previous_status" ]]; then
      echo "Database $identifier is '$current_status'; waiting for '$expected_status'..."
      previous_status="$current_status"
    fi
    sleep "$wait_interval_seconds"
  done

  echo "Timed out waiting for database $identifier to become '$expected_status'." >&2
  exit 1
}

wait_for_nat_status() {
  local identifier="$1"
  local expected_status="$2"
  local attempt current_status previous_status=""

  for ((attempt = 1; attempt <= wait_max_attempts; attempt++)); do
    current_status="$(aws ec2 describe-nat-gateways \
      --region "$region" \
      --nat-gateway-ids "$identifier" \
      --query 'NatGateways[0].State' \
      --output text)"
    if [[ "$current_status" == "$expected_status" ]]; then
      echo "NAT gateway $identifier reached state '$expected_status'."
      return
    fi
    if [[ "$current_status" == "failed" ]]; then
      echo "NAT gateway $identifier failed to become available." >&2
      exit 1
    fi
    if [[ "$current_status" != "$previous_status" ]]; then
      echo "NAT gateway $identifier is '$current_status'; waiting for '$expected_status'..."
      previous_status="$current_status"
    fi
    sleep "$wait_interval_seconds"
  done

  echo "Timed out waiting for NAT gateway $identifier to become '$expected_status'." >&2
  exit 1
}

resolve_database() {
  if [[ -n "${DATABASE_INSTANCE_ID:-}" ]]; then
    database_kind="instance"
    database_id="$DATABASE_INSTANCE_ID"
    return
  fi

  if [[ -n "${DATABASE_CLUSTER_ID:-}" ]]; then
    database_kind="cluster"
    database_id="$DATABASE_CLUSTER_ID"
    return
  fi

  if [[ -n "${STOPPED_DATABASE_ID:-}" && -n "${STOPPED_DATABASE_KIND:-}" ]]; then
    database_kind="$STOPPED_DATABASE_KIND"
    database_id="$STOPPED_DATABASE_ID"
    return
  fi

  database_id="$(aws rds describe-db-instances \
    --region "$region" \
    --query "DBInstances[?Endpoint.Address==\`$DATABASE_ENDPOINT\`].DBInstanceIdentifier | [0]" \
    --output text)"
  if [[ -n "$database_id" && "$database_id" != "None" ]]; then
    database_kind="instance"
    return
  fi

  database_id="$(aws rds describe-db-clusters \
    --region "$region" \
    --query "DBClusters[?Endpoint==\`$DATABASE_ENDPOINT\`].DBClusterIdentifier | [0]" \
    --output text)"
  if [[ -n "$database_id" && "$database_id" != "None" ]]; then
    database_kind="cluster"
    return
  fi

  echo "Could not find an RDS instance or Aurora cluster for $DATABASE_ENDPOINT." >&2
  exit 1
}

resolve_database

if [[ "$database_kind" == "instance" ]]; then
  database_status="$(aws rds describe-db-instances \
    --region "$region" \
    --db-instance-identifier "$database_id" \
    --query 'DBInstances[0].DBInstanceStatus' \
    --output text)"
  case "$database_status" in
    stopped)
      echo "Starting RDS instance $database_id..."
      aws rds start-db-instance --region "$region" --db-instance-identifier "$database_id" >/dev/null
      ;;
    starting)
      echo "RDS instance $database_id is already starting."
      ;;
    available)
      echo "RDS instance $database_id is already available."
      ;;
    *)
      echo "RDS instance $database_id is in state '$database_status'; cannot start dev yet." >&2
      exit 1
      ;;
  esac
else
  database_status="$(aws rds describe-db-clusters \
    --region "$region" \
    --db-cluster-identifier "$database_id" \
    --query 'DBClusters[0].Status' \
    --output text)"
  case "$database_status" in
    stopped)
      echo "Starting Aurora cluster $database_id..."
      aws rds start-db-cluster --region "$region" --db-cluster-identifier "$database_id" >/dev/null
      ;;
    starting)
      echo "Aurora cluster $database_id is already starting."
      ;;
    available)
      echo "Aurora cluster $database_id is already available."
      ;;
    *)
      echo "Aurora cluster $database_id is in state '$database_status'; cannot start dev yet." >&2
      exit 1
      ;;
  esac
fi

existing_nat_id="$(aws ec2 describe-nat-gateways \
  --region "$region" \
  --filter \
    "Name=vpc-id,Values=$VPC_ID" \
    "Name=subnet-id,Values=$nat_public_subnet_id" \
    'Name=state,Values=available,pending' \
  --query 'NatGateways[0].NatGatewayId' \
  --output text)"

new_allocation_id=""
if [[ -n "$existing_nat_id" && "$existing_nat_id" != "None" ]]; then
  nat_gateway_id="$existing_nat_id"
  echo "Using existing NAT gateway $nat_gateway_id."
else
  echo "Allocating an Elastic IP for the dev NAT gateway..."
  new_allocation_id="$(aws ec2 allocate-address \
    --region "$region" \
    --domain vpc \
    --query AllocationId \
    --output text)"

  cleanup_unattached_eip() {
    if [[ -n "$new_allocation_id" ]]; then
      echo "Start failed; releasing unattached Elastic IP $new_allocation_id." >&2
      aws ec2 release-address --region "$region" --allocation-id "$new_allocation_id" >/dev/null 2>&1 || true
    fi
  }
  trap cleanup_unattached_eip ERR

  echo "Creating NAT gateway in $nat_public_subnet_id..."
  nat_gateway_id="$(aws ec2 create-nat-gateway \
    --region "$region" \
    --subnet-id "$nat_public_subnet_id" \
    --allocation-id "$new_allocation_id" \
    --tag-specifications "ResourceType=natgateway,Tags=[{Key=Name,Value=${project_name}-dev-nat}]" \
    --query 'NatGateway.NatGatewayId' \
    --output text)"
  new_allocation_id=""
  trap - ERR
fi

echo "Waiting for NAT gateway $nat_gateway_id..."
wait_for_nat_status "$nat_gateway_id" available

IFS=',' read -r -a route_table_ids <<< "$private_route_table_ids"
for route_table_id in "${route_table_ids[@]}"; do
  route_table_id="${route_table_id//[[:space:]]/}"
  echo "Routing $route_table_id through $nat_gateway_id..."
  if ! aws ec2 replace-route \
    --region "$region" \
    --route-table-id "$route_table_id" \
    --destination-cidr-block 0.0.0.0/0 \
    --nat-gateway-id "$nat_gateway_id" >/dev/null 2>&1; then
    aws ec2 create-route \
      --region "$region" \
      --route-table-id "$route_table_id" \
      --destination-cidr-block 0.0.0.0/0 \
      --nat-gateway-id "$nat_gateway_id" >/dev/null
  fi
done

if [[ "$database_kind" == "instance" ]]; then
  echo "Waiting for RDS instance $database_id..."
  wait_for_database_status instance "$database_id" available
else
  echo "Waiting for Aurora cluster $database_id..."
  wait_for_database_status cluster "$database_id" available
fi

echo "Deploying the dev application stack..."
"$repo_dir/scripts/deploy.sh"

echo "Dev environment started successfully."
