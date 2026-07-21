#!/usr/bin/env bash
set -Eeuo pipefail

repo_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
config_file="${DEV_ENV_FILE:-$repo_dir/infra/parameters/dev.env}"
state_file="${DEV_STATE_FILE:-$repo_dir/infra/parameters/dev-stop.state.env}"

if [[ -f "$config_file" ]]; then
  set -a
  # shellcheck disable=SC1090
  source "$config_file"
  set +a
fi

region="${AWS_REGION:-ap-southeast-1}"
environment="${ENVIRONMENT:-dev}"
project_name="${PROJECT_NAME:-personal-page}"
application_stack="${project_name}-${environment}"
log_group_name="/ecs/${project_name}/${environment}/backend"
wait_interval_seconds="${DEV_WAIT_INTERVAL_SECONDS:-15}"
wait_max_attempts="${DEV_WAIT_MAX_ATTEMPTS:-160}"

if [[ "$environment" != "dev" ]]; then
  echo "Refusing to stop environment '$environment'; this script only operates on dev." >&2
  exit 2
fi

command -v aws >/dev/null 2>&1 || {
  echo "Required command not found: aws" >&2
  exit 127
}

: "${VPC_ID:?Set VPC_ID or provide it in $config_file}"
: "${PRIVATE_SUBNET_IDS:?Set PRIVATE_SUBNET_IDS or provide it in $config_file}"
: "${DATABASE_ENDPOINT:?Set DATABASE_ENDPOINT or provide it in $config_file}"

append_unique() {
  local value="$1"
  shift
  local existing
  for existing in "$@"; do
    [[ "$existing" == "$value" ]] && return 1
  done
  return 0
}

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
    if [[ "$current_status" == "$expected_status" || ( "$expected_status" == "deleted" && "$current_status" == "None" ) ]]; then
      echo "NAT gateway $identifier reached state '$expected_status'."
      return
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
  echo "Set DATABASE_INSTANCE_ID or DATABASE_CLUSTER_ID explicitly." >&2
  exit 1
}

route_table_ids=()
nat_gateway_ids=()
IFS=',' read -r -a private_subnet_ids <<< "$PRIVATE_SUBNET_IDS"

for subnet_id in "${private_subnet_ids[@]}"; do
  subnet_id="${subnet_id//[[:space:]]/}"
  route_table_id="$(aws ec2 describe-route-tables \
    --region "$region" \
    --filters "Name=association.subnet-id,Values=$subnet_id" \
    --query 'RouteTables[0].RouteTableId' \
    --output text)"

  if [[ -z "$route_table_id" || "$route_table_id" == "None" ]]; then
    route_table_id="$(aws ec2 describe-route-tables \
      --region "$region" \
      --filters "Name=vpc-id,Values=$VPC_ID" \
      --query 'RouteTables[?Associations[?Main==`true`]].RouteTableId | [0]' \
      --output text)"
  fi

  if [[ -z "$route_table_id" || "$route_table_id" == "None" ]]; then
    echo "Could not resolve the route table for private subnet $subnet_id." >&2
    exit 1
  fi

  if append_unique "$route_table_id" "${route_table_ids[@]}"; then
    route_table_ids+=("$route_table_id")
  fi

  nat_gateway_id="$(aws ec2 describe-route-tables \
    --region "$region" \
    --route-table-ids "$route_table_id" \
    --query 'RouteTables[0].Routes[?DestinationCidrBlock==`0.0.0.0/0`].NatGatewayId | [0]' \
    --output text)"

  if [[ -n "$nat_gateway_id" && "$nat_gateway_id" != "None" ]]; then
    if append_unique "$nat_gateway_id" "${nat_gateway_ids[@]}"; then
      nat_gateway_ids+=("$nat_gateway_id")
    fi
  fi
done

if (( ${#nat_gateway_ids[@]} > 1 )); then
  echo "The private subnets use multiple NAT gateways; refusing an ambiguous stop." >&2
  printf 'NAT gateways: %s\n' "${nat_gateway_ids[*]}" >&2
  exit 1
fi

resolve_database

delete_nat_gateway=false
wait_for_deleting_nat=false
if (( ${#nat_gateway_ids[@]} == 1 )); then
  nat_gateway_id="${nat_gateway_ids[0]}"
  nat_details="$(aws ec2 describe-nat-gateways \
    --region "$region" \
    --nat-gateway-ids "$nat_gateway_id" \
    --query 'NatGateways[0].[State,SubnetId]' \
    --output text)"
  read -r nat_gateway_state nat_public_subnet_id <<< "$nat_details"
  nat_allocation_ids="$(aws ec2 describe-nat-gateways \
    --region "$region" \
    --nat-gateway-ids "$nat_gateway_id" \
    --query 'NatGateways[0].NatGatewayAddresses[].AllocationId' \
    --output text)"

  if [[ -n "$nat_public_subnet_id" && "$nat_public_subnet_id" != "None" ]]; then
    route_table_ids_csv="$(IFS=,; echo "${route_table_ids[*]}")"
    umask 077
    {
      printf '# Generated by scripts/stop-dev.sh; do not commit.\n'
      printf 'STOPPED_AWS_REGION=%q\n' "$region"
      printf 'STOPPED_VPC_ID=%q\n' "$VPC_ID"
      printf 'STOPPED_NAT_PUBLIC_SUBNET_ID=%q\n' "$nat_public_subnet_id"
      printf 'STOPPED_PRIVATE_ROUTE_TABLE_IDS=%q\n' "$route_table_ids_csv"
      printf 'STOPPED_DATABASE_KIND=%q\n' "$database_kind"
      printf 'STOPPED_DATABASE_ID=%q\n' "$database_id"
    } > "$state_file"
    echo "Saved restart metadata to $state_file."
  elif [[ ! -f "$state_file" ]]; then
    echo "The NAT gateway no longer exposes its subnet and no restart state exists." >&2
    echo "Set NAT_PUBLIC_SUBNET_ID and PRIVATE_ROUTE_TABLE_IDS in $config_file before continuing." >&2
    exit 1
  fi

  case "$nat_gateway_state" in
    available|pending)
      delete_nat_gateway=true
      ;;
    deleting)
      wait_for_deleting_nat=true
      ;;
    deleted|failed|None)
      echo "NAT gateway $nat_gateway_id is already $nat_gateway_state."
      ;;
    *)
      echo "NAT gateway $nat_gateway_id is in unexpected state '$nat_gateway_state'." >&2
      exit 1
      ;;
  esac
else
  echo "No NAT gateway route is attached to the configured private subnets; NAT cleanup is already complete."
fi

if aws cloudformation describe-stacks \
  --region "$region" \
  --stack-name "$application_stack" >/dev/null 2>&1; then
  echo "Deleting application stack $application_stack..."
  aws cloudformation delete-stack \
    --region "$region" \
    --stack-name "$application_stack"
  aws cloudformation wait stack-delete-complete \
    --region "$region" \
    --stack-name "$application_stack"
else
  echo "Application stack $application_stack is already absent."
fi

if aws logs describe-log-groups \
  --region "$region" \
  --log-group-name-prefix "$log_group_name" \
  --query "logGroups[?logGroupName==\`$log_group_name\`].logGroupName | [0]" \
  --output text | grep -qx "$log_group_name"; then
  echo "Deleting retained dev log group $log_group_name..."
  aws logs delete-log-group \
    --region "$region" \
    --log-group-name "$log_group_name"
fi

if [[ "$database_kind" == "instance" ]]; then
  database_status="$(aws rds describe-db-instances \
    --region "$region" \
    --db-instance-identifier "$database_id" \
    --query 'DBInstances[0].DBInstanceStatus' \
    --output text)"
  case "$database_status" in
    available)
      echo "Stopping RDS instance $database_id..."
      aws rds stop-db-instance --region "$region" --db-instance-identifier "$database_id" >/dev/null
      wait_for_database_status instance "$database_id" stopped
      ;;
    stopping)
      echo "Waiting for RDS instance $database_id to stop..."
      wait_for_database_status instance "$database_id" stopped
      ;;
    stopped)
      echo "RDS instance $database_id is already stopped."
      ;;
    *)
      echo "RDS instance $database_id is in state '$database_status'; stop it after the current operation finishes." >&2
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
    available)
      echo "Stopping Aurora cluster $database_id..."
      aws rds stop-db-cluster --region "$region" --db-cluster-identifier "$database_id" >/dev/null
      wait_for_database_status cluster "$database_id" stopped
      ;;
    stopping)
      echo "Waiting for Aurora cluster $database_id to stop..."
      wait_for_database_status cluster "$database_id" stopped
      ;;
    stopped)
      echo "Aurora cluster $database_id is already stopped."
      ;;
    *)
      echo "Aurora cluster $database_id is in state '$database_status'; stop it after the current operation finishes." >&2
      exit 1
      ;;
  esac
fi

if [[ "$delete_nat_gateway" == "true" ]]; then
  echo "Deleting NAT gateway $nat_gateway_id..."
  aws ec2 delete-nat-gateway \
    --region "$region" \
    --nat-gateway-id "$nat_gateway_id" >/dev/null
  wait_for_deleting_nat=true
fi

if [[ "$wait_for_deleting_nat" == "true" ]]; then
  wait_for_nat_status "$nat_gateway_id" deleted

  for allocation_id in $nat_allocation_ids; do
    [[ -z "$allocation_id" || "$allocation_id" == "None" ]] && continue
    echo "Releasing Elastic IP allocation $allocation_id..."
    aws ec2 release-address \
      --region "$region" \
      --allocation-id "$allocation_id"
  done
fi

echo "Dev environment stopped. RDS storage, retained backups, ECR images, and the VPC remain."
echo "RDS automatically starts after at most seven consecutive stopped days."
