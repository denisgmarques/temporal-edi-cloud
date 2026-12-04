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

# lab_aws ARGS...: the AWS CLI as the lab user, in the lab region. Credentials
# from the environment are dropped, so that only the "lab" profile can apply.
lab_aws() {
  env \
    -u AWS_ACCESS_KEY_ID -u AWS_SECRET_ACCESS_KEY -u AWS_SESSION_TOKEN -u AWS_SECURITY_TOKEN \
    -u AWS_PROFILE -u AWS_DEFAULT_PROFILE -u AWS_REGION -u AWS_DEFAULT_REGION \
    -u AWS_WEB_IDENTITY_TOKEN_FILE -u AWS_ROLE_ARN \
    -u AWS_CONTAINER_CREDENTIALS_RELATIVE_URI -u AWS_CONTAINER_CREDENTIALS_FULL_URI \
    AWS_PAGER= \
    aws --profile "$LAB_PROFILE" --region "$LAB_REGION" "$@"
}
