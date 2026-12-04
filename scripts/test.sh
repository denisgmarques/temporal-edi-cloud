#!/usr/bin/env bash
# Single offline test entry point (`make test`). It never calls AWS.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."
root="$(pwd)"

# Neutralize every AWS credential source before anything else runs.
export AWS_CONFIG_FILE=/dev/null
export AWS_SHARED_CREDENTIALS_FILE=/dev/null
export AWS_EC2_METADATA_DISABLED=true
unset AWS_PROFILE AWS_DEFAULT_PROFILE
unset AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AWS_SESSION_TOKEN AWS_SECURITY_TOKEN
unset AWS_WEB_IDENTITY_TOKEN_FILE AWS_ROLE_ARN AWS_ROLE_SESSION_NAME
unset AWS_CONTAINER_CREDENTIALS_RELATIVE_URI AWS_CONTAINER_CREDENTIALS_FULL_URI
unset AWS_CONTAINER_AUTHORIZATION_TOKEN AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE

step() {
  printf '\n==> %s\n' "$*"
}

step "go vet"
go vet ./...

step "go test"
go test ./...

step "mvn verify (supplier)"
mvn -B -q -f apps/supplier/pom.xml verify

# A separate data directory keeps the tests away from the working directory that
# a real deployment uses. Extra CLI arguments from the environment are dropped.
export TF_DATA_DIR="$root/.cache/terraform"
export CHECKPOINT_DISABLE=1
unset TF_CLI_ARGS TF_CLI_ARGS_init TF_CLI_ARGS_validate TF_CLI_ARGS_fmt TF_WORKSPACE

step "terraform init (no backend)"
terraform -chdir=infra init -backend=false -input=false

step "terraform validate"
terraform -chdir=infra validate

step "terraform fmt"
terraform fmt -check -recursive infra

step "script tests"
bash scripts/tests/run.sh

step "all tests passed"
