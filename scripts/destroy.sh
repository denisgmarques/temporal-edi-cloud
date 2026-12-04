#!/usr/bin/env bash
# `make destroy`: removes the lab resources with Terraform, including the files
# in the bucket and the messages in the queues. Terraform lists what it is going
# to remove and asks first. The IAM user stays: scripts/iam-remove.sh removes it.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."
source scripts/lib.sh

for tool in terraform aws; do
  require_tool "$tool"
done
require_tty

echo "==> terraform init"
lab_terraform init -input=false

echo "==> terraform destroy (review the list, then answer the question)"
if ! lab_terraform destroy; then
  echo "error: destroy did not complete. The network interfaces of the Lambda can take a" >&2
  echo "while to be released: run 'make destroy' again, then 'make check'." >&2
  exit 1
fi

echo "Destroy finished. Run 'make check' to confirm that nothing is left."
