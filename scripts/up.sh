#!/usr/bin/env bash
# `make up`: builds the applications, provisions the infrastructure with
# Terraform and waits until the new instance reports that the lab is ready.
# Terraform shows its plan and asks before it creates anything.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."
source scripts/lib.sh

# The boot status is looked up every 10 seconds, for up to 15 minutes.
POLL_SECONDS=10
POLL_ATTEMPTS=90

die() {
  echo "error: $*" >&2
  exit 1
}

for tool in terraform aws go mvn java zip jq; do
  require_tool "$tool"
done
require_tty

echo "==> building the applications"
bash scripts/build.sh

echo "==> checking the AWS CLI profile $LAB_PROFILE"
lab_aws sts get-caller-identity >/dev/null ||
  die "the profile $LAB_PROFILE does not work; an administrator creates it with scripts/iam-create.sh"

# The type that is checked here is also the one handed to Terraform below.
instance_type="${TF_VAR_instance_type:-$(
  sed -n '/^variable "instance_type"/,/^}/s/^ *default *= *"\(.*\)"$/\1/p' infra/variables.tf
)}"
[ -n "$instance_type" ] || die "cannot read the default instance type from infra/variables.tf"

echo "==> checking that $instance_type is eligible for the free plan"
eligible="$(lab_aws ec2 describe-instance-types \
  --filters Name=free-tier-eligible,Values=true \
  --query 'InstanceTypes[].InstanceType' --output text)" ||
  die "cannot ask AWS for the eligible instance types, nothing was applied"
if ! tr -s '[:space:]' '\n' <<<"$eligible" | grep -qxF -- "$instance_type"; then
  echo "eligible types reported for this account: $(tr -s '[:space:]' ' ' <<<"$eligible")" >&2
  die "$instance_type is not reported as free tier eligible, nothing was applied" \
    "(the other allowed type can be chosen with TF_VAR_instance_type)"
fi

echo "==> terraform init"
lab_terraform init -input=false

echo "==> terraform apply (review the plan, then answer the question)"
lab_terraform apply -var "instance_type=$instance_type"

bucket="$(lab_terraform output -raw bucket_name)"
instance_id="$(lab_terraform output -raw instance_id)"
status_key="deploy/status/$instance_id.json"

echo "==> waiting for instance $instance_id to boot (up to 15 minutes)"
for ((attempt = 1; attempt <= POLL_ATTEMPTS; attempt++)); do
  # The object does not exist until the boot script has finished.
  status=""
  if report="$(lab_aws s3 cp "s3://$bucket/$status_key" - 2>/dev/null)"; then
    status="$(jq -r '.status // empty' <<<"$report")" || status=""
  fi
  case "$status" in
    ready)
      echo "The lab is ready. Run 'make panel' to open it."
      echo "The instance terminates itself 4 hours after boot. Run 'make destroy' when you are done."
      exit 0
      ;;
    failed)
      echo "--- end of the boot log" >&2
      lab_aws s3 cp "s3://$bucket/deploy/status/$instance_id.log" - | tail -n 40 >&2 ||
        echo "the boot log could not be read" >&2
      die "the instance failed to boot; run 'make destroy' to remove the lab"
      ;;
  esac
  sleep "$POLL_SECONDS"
done

# Shows why the last attempt could not read the status, if that was the problem.
lab_aws s3 cp "s3://$bucket/$status_key" - >&2 || true
die "no boot status after 15 minutes; run 'make destroy' to remove the lab"
