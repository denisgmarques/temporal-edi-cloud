#!/usr/bin/env bash
# `make check`: read-only inventory of everything `make up` creates. It exits
#
#   0  when nothing of the lab is left;
#   1  when it lists leftover resources;
#   2  when a query failed, because then "nothing found" proves nothing.
#
# The IAM user and its policies belong to the IAM scripts and are not checked.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."
source scripts/lib.sh

PREFIX=temporal-edi-cloud
TAG_FILTER="Name=tag:Project,Values=$PREFIX"
# A deleted queue can still be listed for up to a minute.
QUEUE_ATTEMPTS=7
QUEUE_WAIT_SECONDS=10

require_tool aws

lab_aws sts get-caller-identity >/dev/null || {
  echo "error: the profile $LAB_PROFILE does not work, nothing was checked" >&2
  exit 2
}

leftovers=0
failed=()
found=()

# query KIND ARGS...: runs one listing and puts the identifiers in "found". A
# failure is remembered and returns non-zero.
query() {
  local kind="$1" output item
  shift
  found=()
  if ! output="$(lab_aws "$@" --output text)"; then
    failed+=("$kind")
    return 1
  fi
  # Identifiers hold no blanks. The CLI prints "None" for a missing list.
  while read -r item; do
    case "$item" in
      "" | None) ;;
      *) found+=("$item") ;;
    esac
  done < <(tr -s '[:space:]' '\n' <<<"$output")
}

# report KIND: lists what the last query found.
report() {
  local item
  for item in "${found[@]}"; do
    echo "leftover $1: $item"
    leftovers=$((leftovers + 1))
  done
}

# inventory KIND ARGS...
inventory() {
  if query "$@"; then
    report "$1"
  fi
}

# --- compute and network --------------------------------------------------------
# A terminated instance stays visible for a while, but it is gone.
inventory instance ec2 describe-instances \
  --filters "$TAG_FILTER" Name=instance-state-name,Values=pending,running,shutting-down,stopping,stopped \
  --query 'Reservations[].Instances[].InstanceId'
inventory volume ec2 describe-volumes --filters "$TAG_FILTER" --query 'Volumes[].VolumeId'

vpcs=()
if query vpc ec2 describe-vpcs --filters "$TAG_FILTER" --query 'Vpcs[].VpcId'; then
  report vpc
  vpcs=("${found[@]}")
fi

# Network interfaces: the tagged ones, and every one in a lab VPC, because those
# that Lambda creates carry no tag.
interfaces=()
if query "network interface" ec2 describe-network-interfaces \
  --filters "$TAG_FILTER" --query 'NetworkInterfaces[].NetworkInterfaceId'; then
  interfaces+=("${found[@]}")
fi
for vpc in "${vpcs[@]}"; do
  if query "network interface" ec2 describe-network-interfaces \
    --filters "Name=vpc-id,Values=$vpc" --query 'NetworkInterfaces[].NetworkInterfaceId'; then
    interfaces+=("${found[@]}")
  fi
done
found=()
if [ "${#interfaces[@]}" -gt 0 ]; then
  mapfile -t found < <(printf '%s\n' "${interfaces[@]}" | sort -u)
fi
report "network interface"

inventory subnet ec2 describe-subnets --filters "$TAG_FILTER" --query 'Subnets[].SubnetId'
inventory "security group" ec2 describe-security-groups \
  --filters "$TAG_FILTER" --query 'SecurityGroups[].GroupId'
inventory "route table" ec2 describe-route-tables \
  --filters "$TAG_FILTER" --query 'RouteTables[].RouteTableId'
inventory "internet gateway" ec2 describe-internet-gateways \
  --filters "$TAG_FILTER" --query 'InternetGateways[].InternetGatewayId'
inventory "vpc endpoint" ec2 describe-vpc-endpoints --filters "$TAG_FILTER" \
  --query "VpcEndpoints[?State!='deleted' && State!='Deleted'].VpcEndpointId"

# --- storage, queues and the router ---------------------------------------------
inventory bucket s3api list-buckets --query "Buckets[?starts_with(Name, '$PREFIX')].Name"

for ((attempt = 1; attempt <= QUEUE_ATTEMPTS; attempt++)); do
  query queue sqs list-queues --queue-name-prefix "$PREFIX" --query 'QueueUrls[]' || break
  if [ "${#found[@]}" -eq 0 ] || [ "$attempt" -eq "$QUEUE_ATTEMPTS" ]; then
    report queue
    break
  fi
  echo "queues are still listed, looking again in $QUEUE_WAIT_SECONDS seconds"
  sleep "$QUEUE_WAIT_SECONDS"
done

inventory "lambda function" lambda list-functions \
  --query "Functions[?starts_with(FunctionName, '$PREFIX')].FunctionName"
# not_null: some kinds of event sources have no ARN.
inventory "event source mapping" lambda list-event-source-mappings \
  --query "EventSourceMappings[?contains(not_null(FunctionArn, ''), ':function:$PREFIX') || contains(not_null(EventSourceArn, ''), ':$PREFIX')].UUID"

# Lambda creates its log group under /aws/lambda/ if Terraform's one is missing.
for group_prefix in "/aws/lambda/$PREFIX" "$PREFIX"; do
  inventory "log group" logs describe-log-groups \
    --log-group-name-prefix "$group_prefix" --query 'logGroups[].logGroupName'
done

# --- IAM roles of the lab -------------------------------------------------------
inventory role iam list-roles --query "Roles[?starts_with(RoleName, '$PREFIX')].RoleName"
inventory "instance profile" iam list-instance-profiles \
  --query "InstanceProfiles[?starts_with(InstanceProfileName, '$PREFIX')].InstanceProfileName"

# --- verdict ----------------------------------------------------------------------
if [ "${#failed[@]}" -gt 0 ]; then
  echo "check INCOMPLETE: $leftovers leftover(s) listed, and these queries failed:" >&2
  printf '  %s\n' "${failed[@]}" >&2
  exit 2
fi
if [ "$leftovers" -gt 0 ]; then
  echo "check FAILED: $leftovers leftover resource(s)" >&2
  exit 1
fi
echo "check passed: no leftover lab resources"
