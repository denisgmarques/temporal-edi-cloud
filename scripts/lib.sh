#!/usr/bin/env bash
# Shared helpers of the build and operator scripts. Source it, do not execute it.

LAB_PROFILE=lab
LAB_REGION=us-east-1

# require_tool NAME: exits with a message naming the tool when it is not on PATH.
require_tool() {
  command -v "$1" >/dev/null 2>&1 && return 0
  echo "error: required tool is missing: $1" >&2
  if [ "$1" = session-manager-plugin ]; then
    echo "See the README for how to install the AWS Session Manager plugin." >&2
  fi
  exit 1
}

# require_tty: exits unless a person can answer on an interactive terminal.
require_tty() {
  [ -t 0 ] && [ -t 1 ] && return 0
  echo "error: this command needs an interactive terminal" >&2
  exit 1
}

# Prefix of a command that must act as the lab user: it drops the credentials and
# settings of the environment, so that only the "lab" profile can apply.
LAB_ENV=(
  env
  -u AWS_ACCESS_KEY_ID -u AWS_SECRET_ACCESS_KEY -u AWS_SESSION_TOKEN -u AWS_SECURITY_TOKEN
  -u AWS_PROFILE -u AWS_DEFAULT_PROFILE -u AWS_REGION -u AWS_DEFAULT_REGION
  -u AWS_WEB_IDENTITY_TOKEN_FILE -u AWS_ROLE_ARN
  -u AWS_CONTAINER_CREDENTIALS_RELATIVE_URI -u AWS_CONTAINER_CREDENTIALS_FULL_URI
)

# The AWS CLI as the lab user, in the lab region. As an array, it can also be
# started in the background without an extra shell in between.
LAB_AWS=("${LAB_ENV[@]}" AWS_PAGER= aws --profile "$LAB_PROFILE" --region "$LAB_REGION")

# lab_aws ARGS...
lab_aws() {
  "${LAB_AWS[@]}" "$@"
}

# lab_terraform ARGS...: Terraform on infra/, whose provider uses the "lab"
# profile. Extra arguments from the environment are dropped, so that nothing can
# skip the approval question. TF_VAR_* settings are kept.
lab_terraform() {
  "${LAB_ENV[@]}" \
    -u TF_CLI_ARGS -u TF_CLI_ARGS_init -u TF_CLI_ARGS_apply -u TF_CLI_ARGS_destroy \
    -u TF_CLI_ARGS_output -u TF_INPUT -u TF_WORKSPACE -u TF_DATA_DIR \
    terraform -chdir=infra "$@"
}
