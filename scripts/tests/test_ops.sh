#!/usr/bin/env bash
# Tests of the operator scripts: up, panel, destroy and check. They run in the
# isolated harness only, where `aws` and `terraform` are fakes written below.
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
cd "$REPO_ROOT"

scripts=(up panel destroy check)

# --- static checks -----------------------------------------------------------------
for name in "${scripts[@]}"; do
  file="scripts/$name.sh"
  bash -n "$file" || fail "$file has a syntax error"
  grep -qxF 'source scripts/lib.sh' "$file" || fail "$file must use scripts/lib.sh"
  code="$(grep -Ev '^[[:space:]]*#' "$file")"
  if grep -Eq '(^|[;&|(][[:space:]]*|\$\()(aws|terraform)[[:space:]]' <<<"$code"; then
    fail "$file must call AWS and Terraform through the helpers of scripts/lib.sh"
  fi
  if grep -Eq -- '--profile|set[[:space:]]+-[a-wyz]*x' <<<"$code"; then
    fail "$file must not choose a profile or enable shell tracing"
  fi
done

skip_approval="-auto""-approve"
if grep -rnF -- "$skip_approval" Makefile scripts infra deploy apps README.md; then
  fail "nothing may skip the approval of Terraform"
fi

# --- harness and fakes -----------------------------------------------------------------
harness_init
harness_link jq
harness_link timeout
calls="$HARNESS_HOME/calls.log"

# A copy of the scripts, with a build that only records that it ran. Nothing that
# a script under test does can touch the real tree.
copy="$HARNESS_TMP/repo"
mkdir -p "$copy/scripts" "$copy/infra"
cp scripts/lib.sh scripts/up.sh scripts/panel.sh scripts/destroy.sh scripts/check.sh "$copy/scripts/"
cp infra/variables.tf "$copy/infra/"
cat >"$copy/scripts/build.sh" <<'BUILD'
echo build >>"$HOME/calls.log"
BUILD

# The fake AWS CLI. FAKE_LEFTOVER names the one kind of resource that exists,
# FAKE_FAIL the one operation that fails.
fake_aws() {
  harness_fake aws <<'FAKE'
echo "aws $*" >>"$HOME/calls.log"
if [ "$1 $2 $3 $4" != "--profile lab --region us-east-1" ] || [ -n "${AWS_ACCESS_KEY_ID:-}" ]; then
  echo "fake aws: not called as the lab profile" >&2
  exit 90
fi
shift 4
operation="$1 $2"
args="$*"
if [ "${FAKE_FAIL:-}" = "$operation" ]; then
  echo "fake aws: AccessDenied for $operation" >&2
  exit 254
fi

# when KIND VALUE: prints the value if that kind is the leftover, else nothing.
when() {
  if [ "${FAKE_LEFTOVER:-}" = "$1" ]; then echo "$2"; else echo "${3:-}"; fi
}

case "$operation" in
  "sts get-caller-identity") echo "fake identity" ;;
  "ec2 describe-instance-types") printf '%s\n' "${FAKE_TYPES-t3.micro	t3.small	c7i-flex.large}" ;;
  "ec2 describe-instances")
    if [[ "$args" == *Values=running\ * ]]; then
      echo "${FAKE_RUNNING:-}"
    else
      when instance i-left
    fi
    ;;
  "ec2 describe-volumes") when volume vol-left ;;
  "ec2 describe-network-interfaces")
    if [[ "$args" == *Name=vpc-id,Values=vpc-left* ]]; then
      when lambda-interface eni-lambda
    else
      when interface eni-left
    fi
    ;;
  "ec2 describe-vpcs")
    if [ "${FAKE_LEFTOVER:-}" = lambda-interface ]; then echo vpc-left; else when vpc vpc-left; fi
    ;;
  "ec2 describe-subnets") when subnet subnet-left ;;
  "ec2 describe-security-groups") when security-group sg-left ;;
  "ec2 describe-route-tables") when route-table rtb-left ;;
  "ec2 describe-internet-gateways") when internet-gateway igw-left ;;
  "ec2 describe-vpc-endpoints") when vpc-endpoint vpce-left ;;
  "s3api list-buckets") when bucket temporal-edi-cloud-left ;;
  "sqs list-queues")
    # FAKE_QUEUE_LISTINGS: how often a deleted queue is still listed.
    seen="$(grep -c 'sqs list-queues' "$HOME/calls.log")"
    if [ "$seen" -le "${FAKE_QUEUE_LISTINGS:-0}" ]; then
      echo https://queue.invalid/temporal-edi-cloud-deleted
    else
      when queue https://queue.invalid/temporal-edi-cloud-left None
    fi
    ;;
  "lambda list-functions") when function temporal-edi-cloud-left ;;
  "lambda list-event-source-mappings") when mapping mapping-left ;;
  "logs describe-log-groups")
    if [[ "$args" == *"--log-group-name-prefix /aws/lambda/temporal-edi-cloud "* ]]; then
      when lambda-log-group /aws/lambda/temporal-edi-cloud-left
    else
      when log-group temporal-edi-cloud-left
    fi
    ;;
  "iam list-roles") when role temporal-edi-cloud-left ;;
  "iam list-instance-profiles") when instance-profile temporal-edi-cloud-left ;;
  "s3 cp")
    case "$3" in
      *.json)
        [ -n "${FAKE_BOOT-ready}" ] || exit 1
        printf '{"status":"%s"}\n' "${FAKE_BOOT-ready}"
        ;;
      *.log) echo "fake boot log line" ;;
    esac
    ;;
  "ssm start-session")
    # The panel session stays open with a child, like the real plugin. The Web UI
    # session ends, or interrupts the script, as FAKE_SESSION says.
    case "$args" in
      *portNumber=8080,localPortNumber=8080*)
        sleep 60 &
        echo "$$ $!" >"$HOME/panel-session"
        wait
        ;;
      *portNumber=8233,localPortNumber=8233*)
        while [ ! -s "$HOME/panel-session" ]; do sleep 0.1; done
        if [ "${FAKE_SESSION:-}" = interrupt ]; then
          kill -TERM "$PPID"
          exec sleep 60
        fi
        exit 1
        ;;
    esac
    ;;
  *)
    echo "fake aws: unexpected operation $operation" >&2
    exit 91
    ;;
esac
FAKE
}

fake_terraform() {
  harness_fake terraform <<'FAKE'
echo "terraform $*" >>"$HOME/calls.log"
if [ -n "${AWS_ACCESS_KEY_ID:-}${TF_CLI_ARGS:-}${TF_CLI_ARGS_apply:-}${TF_CLI_ARGS_destroy:-}" ]; then
  echo "fake terraform: the environment was not cleaned" >&2
  exit 90
fi
case "$*" in
  *"output -raw bucket_name") echo fake-bucket ;;
  *"output -raw instance_id") echo i-fake ;;
  *) [ "${FAKE_TF_FAIL:-}" != "$2" ] || exit 1 ;;
esac
FAKE
}

# Tools that the scripts only look for, plus a sleep that does not wait.
fake_tools() {
  local tool
  for tool in go mvn java zip session-manager-plugin; do
    harness_fake "$tool" </dev/null
  done
}

fake_aws
fake_terraform
fake_tools

# run SCRIPT [NAME=value...]: runs a copied script without a terminal. Sets
# "status" and "output" and starts a new call log.
run() {
  local name="$1"
  shift
  rm -f "$calls" "$HARNESS_HOME/panel-session"
  status=0
  output="$(harness_run env "$@" timeout 30 bash "$copy/scripts/$name.sh" </dev/null 2>&1)" || status=$?
}

# run_tty SCRIPT [NAME=value...]: the same, on a pseudo terminal.
run_tty() {
  local name="$1"
  shift
  rm -f "$calls"
  status=0
  output="$(harness_run env "$@" timeout 30 script -qec "bash '$copy/scripts/$name.sh'" /dev/null </dev/null 2>&1)" ||
    status=$?
}

expect_status() {
  [ "$status" -eq "$1" ] || fail "expected exit status $1, got $status: $output"
}

expect_failure() {
  [ "$status" -ne 0 ] || fail "expected a failure: $output"
}

expect_output() {
  [[ "$output" == *"$1"* ]] || fail "expected '$1' in the output: $output"
}

called() {
  [ -f "$calls" ] && grep -qF -- "$1" "$calls"
}

expect_call() {
  called "$1" || fail "expected the call '$1': $(cat "$calls" 2>/dev/null)"
}

refuse_call() {
  if called "$1"; then
    fail "unexpected call '$1': $(cat "$calls")"
  fi
}

expect_no_calls() {
  [ ! -s "$calls" ] || fail "expected no call at all: $(cat "$calls")"
}

# --- missing tools are named before anything happens -------------------------------------
declare -A needs=(
  [up]="terraform aws go mvn java zip jq"
  [panel]="aws session-manager-plugin"
  [destroy]="terraform aws"
  [check]="aws"
)
for name in "${scripts[@]}"; do
  for tool in ${needs[$name]}; do
    harness_remove "$tool"
    run "$name"
    expect_failure
    expect_output "required tool is missing: $tool"
    [ "$tool" != session-manager-plugin ] || expect_output README
    expect_no_calls
    case "$tool" in
      aws) fake_aws ;;
      terraform) fake_terraform ;;
      jq) harness_link jq ;;
      *) fake_tools ;;
    esac
  done
done

# --- up and destroy need a terminal ---------------------------------------------------------
for name in up destroy; do
  run "$name"
  expect_failure
  expect_output "needs an interactive terminal"
  expect_no_calls
done

# --- panel ----------------------------------------------------------------------------------
run panel
expect_failure
expect_output "make up"
refuse_call start-session

run panel "FAKE_FAIL=ec2 describe-instances"
expect_failure
expect_output "cannot look for the lab instance"
refuse_call start-session

# gone PID: the process disappears within a few seconds.
gone() {
  local attempt
  for attempt in $(seq 1 50); do
    kill -0 "$1" 2>/dev/null || return 0
    sleep 0.1
  done
  return 1
}

# Both when one session fails and when the script is stopped, nothing survives.
for mode in fail interrupt; do
  run panel FAKE_RUNNING=i-fake "FAKE_SESSION=$mode" AWS_ACCESS_KEY_ID=placeholder
  if [ "$mode" = fail ]; then
    expect_status 1
    expect_output "a port forwarding session ended"
  else
    expect_status 143
  fi
  expect_output http://localhost:8080
  expect_output http://localhost:8233
  for port in 8080 8233; do
    expect_call "ssm start-session --target i-fake --document-name AWS-StartPortForwardingSession --parameters portNumber=$port,localPortNumber=$port"
  done
  read -r session child <"$HARNESS_HOME/panel-session"
  gone "$session" || fail "panel.sh left a session running ($mode)"
  gone "$child" || fail "panel.sh left the child of a session running ($mode)"
done

# --- check ------------------------------------------------------------------------------------
harness_fake sleep </dev/null

run check AWS_ACCESS_KEY_ID=placeholder
expect_status 0
expect_output "no leftover lab resources"

# Every kind is asked for, and only with read operations.
operations=(
  "ec2 describe-instances" "ec2 describe-volumes" "ec2 describe-network-interfaces"
  "ec2 describe-vpcs" "ec2 describe-subnets" "ec2 describe-security-groups"
  "ec2 describe-route-tables" "ec2 describe-internet-gateways" "ec2 describe-vpc-endpoints"
  "s3api list-buckets" "sqs list-queues" "lambda list-functions"
  "lambda list-event-source-mappings" "logs describe-log-groups" "iam list-roles"
  "iam list-instance-profiles"
)
for operation in "${operations[@]}"; do
  expect_call "$operation"
done
if grep -Ev '^aws --profile lab --region us-east-1 [a-z0-9]+ (describe|list|get)-' "$calls"; then
  fail "check.sh must only read"
fi
expect_call "Name=tag:Project,Values=temporal-edi-cloud Name=instance-state-name,Values=pending,running,shutting-down,stopping,stopped"
expect_call "--log-group-name-prefix /aws/lambda/temporal-edi-cloud "

# kind of the fake : text that check.sh must list
leftover_kinds=(
  "instance:instance: i-left"
  "volume:volume: vol-left"
  "interface:network interface: eni-left"
  "lambda-interface:network interface: eni-lambda"
  "vpc:vpc: vpc-left"
  "subnet:subnet: subnet-left"
  "security-group:security group: sg-left"
  "route-table:route table: rtb-left"
  "internet-gateway:internet gateway: igw-left"
  "vpc-endpoint:vpc endpoint: vpce-left"
  "bucket:bucket: temporal-edi-cloud-left"
  "queue:queue: https://queue.invalid/temporal-edi-cloud-left"
  "function:lambda function: temporal-edi-cloud-left"
  "mapping:event source mapping: mapping-left"
  "lambda-log-group:log group: /aws/lambda/temporal-edi-cloud-left"
  "log-group:log group: temporal-edi-cloud-left"
  "role:role: temporal-edi-cloud-left"
  "instance-profile:instance profile: temporal-edi-cloud-left"
)
for entry in "${leftover_kinds[@]}"; do
  run check "FAKE_LEFTOVER=${entry%%:*}"
  expect_status 1
  expect_output "leftover ${entry#*:}"
done

for operation in "sts get-caller-identity" "${operations[@]}"; do
  run check "FAKE_FAIL=$operation"
  expect_status 2
  [[ "$output" != *"check passed"* ]] || fail "a failed query ($operation) must not read as clean"
done

# A failing query does not hide what the others find.
run check "FAKE_FAIL=ec2 describe-volumes" FAKE_LEFTOVER=role
expect_status 2
expect_output "leftover role: temporal-edi-cloud-left"

# A queue that is being deleted disappears after a few more looks.
run check FAKE_QUEUE_LISTINGS=2
expect_status 0
[ "$(grep -c 'sqs list-queues' "$calls")" -eq 3 ] || fail "expected three queue listings"

# --- up and destroy on a terminal ----------------------------------------------------------------
if ! command -v script >/dev/null 2>&1; then
  echo "NOTICE: 'script' is not available, the terminal tests of up.sh and destroy.sh were skipped"
  exit 0
fi
harness_link script

# Assembled, so that no line of this file reads as a real Terraform run.
tf="terraform -chdir=infra"

run_tty up AWS_ACCESS_KEY_ID=placeholder TF_CLI_ARGS_apply=-unwanted
expect_status 0
expect_output "make panel"
[ "$(sed -E 's/^aws --profile lab --region us-east-1 /aws /; s/ --(filters|query) .*//' "$calls")" = "build
aws sts get-caller-identity
aws ec2 describe-instance-types
$tf init -input=false
$tf apply -var instance_type=t3.small
$tf output -raw bucket_name
$tf output -raw instance_id
aws s3 cp s3://fake-bucket/deploy/status/i-fake.json -" ] || fail "unexpected steps of up.sh: $(cat "$calls")"
expect_call "--filters Name=free-tier-eligible,Values=true"

run_tty up TF_VAR_instance_type=c7i-flex.large
expect_status 0
expect_call "$tf apply -var instance_type=c7i-flex.large"

# No apply when the type is not reported as eligible, or when a query fails.
for setting in "FAKE_TYPES=t3.micro t3.small.other" "FAKE_TYPES=" "FAKE_TYPES=None" \
  "FAKE_FAIL=ec2 describe-instance-types" "FAKE_FAIL=sts get-caller-identity"; do
  run_tty up "$setting"
  expect_failure
  expect_output "error:"
  refuse_call terraform
done

run_tty up FAKE_TF_FAIL=apply
expect_failure
refuse_call "s3 cp"

run_tty up FAKE_BOOT=failed
expect_failure
expect_output "fake boot log line"
expect_output "failed to boot"

run_tty up FAKE_BOOT=
expect_failure
expect_output "no boot status after 15 minutes"

run_tty destroy AWS_ACCESS_KEY_ID=placeholder TF_CLI_ARGS_destroy=-unwanted
expect_status 0
expect_output "make check"
[ "$(cat "$calls")" = "$tf init -input=false
$tf destroy" ] || fail "unexpected steps of destroy.sh: $(cat "$calls")"

run_tty destroy FAKE_TF_FAIL=destroy
expect_failure
expect_output "did not complete"
