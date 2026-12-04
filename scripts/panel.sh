#!/usr/bin/env bash
# `make panel`: opens the panel and the Temporal Web UI on this machine through
# two SSM port forwarding sessions. The instance accepts no inbound connection.
# Ctrl+C closes both sessions.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."
source scripts/lib.sh

PANEL_PORT=8080
WEB_UI_PORT=8233

die() {
  echo "error: $*" >&2
  exit 1
}

for tool in aws session-manager-plugin; do
  require_tool "$tool"
done

found="$(lab_aws ec2 describe-instances \
  --filters Name=tag:Project,Values=temporal-edi-cloud Name=instance-state-name,Values=running \
  --query 'Reservations[].Instances[].InstanceId' --output text)" ||
  die "cannot look for the lab instance"
read -r instance_id _ <<<"$found" || true
if [ -z "$instance_id" ] || [ "$instance_id" = None ]; then
  die "no running lab instance found; run 'make up' first"
fi

sessions=()

# Each session is a process group of its own: the AWS CLI starts the plugin as a
# child, and both have to end. The plugin closes its session on an interrupt.
stop_sessions() {
  local pid
  trap '' INT TERM HUP
  for pid in "${sessions[@]}"; do
    kill -INT -- "-$pid" 2>/dev/null || true
  done
  [ "${#sessions[@]}" -eq 0 ] || sleep 1
  for pid in "${sessions[@]}"; do
    kill -TERM -- "-$pid" 2>/dev/null || true
  done
  wait 2>/dev/null || true
}
trap stop_sessions EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'exit 129' HUP

# forward PORT: forwards the local port to the same port of the instance.
forward() {
  set -m
  "${LAB_AWS[@]}" ssm start-session --target "$instance_id" \
    --document-name AWS-StartPortForwardingSession \
    --parameters "portNumber=$1,localPortNumber=$1" </dev/null &
  sessions+=("$!")
  set +m
}

forward "$PANEL_PORT"
forward "$WEB_UI_PORT"

echo "Panel:           http://localhost:$PANEL_PORT"
echo "Temporal Web UI: http://localhost:$WEB_UI_PORT"
echo "The pages answer once both sessions report that they wait for connections."
echo "Press Ctrl+C to close both sessions."

# Returns as soon as either session ends: one alone is of no use.
wait -n || true
die "a port forwarding session ended, closing both"
