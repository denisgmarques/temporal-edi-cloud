#!/usr/bin/env bash
# Creates the least-privilege IAM user of the lab and stores its access key in
# the local AWS CLI profile "lab". An administrator runs it by hand, with
# administrator credentials, after reviewing the policies in scripts/iam/.
set -euo pipefail
# Command substitutions stop on errors too: a failed query never reads as empty.
shopt -s inherit_errexit
umask 077

PREFIX=temporal-edi-cloud
USER_NAME="$PREFIX-lab"
BOUNDARY_NAME="$PREFIX-boundary"
PROFILE=lab
REGION=us-east-1
TAG="Key=Project,Value=$PREFIX"
CONFIRMATION="create $USER_NAME"

policy_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/iam" && pwd)"

die() {
  echo "error: $*" >&2
  exit 1
}

# --- guards: nothing below this block runs without a confirming person --------
for tool in aws jq python3; do
  command -v "$tool" >/dev/null 2>&1 || die "required tool is missing: $tool"
done
[ -t 0 ] && [ -t 1 ] || die "this script needs an interactive terminal"
if [ "${AWS_PROFILE:-}" = "$PROFILE" ] || [ "${AWS_DEFAULT_PROFILE:-}" = "$PROFILE" ]; then
  die "the profile '$PROFILE' cannot be the administrator identity; select an administrator profile"
fi

echo "This creates the IAM user $USER_NAME, its permissions boundary, its policies"
echo "and one access key, using your current administrator credentials."
read -r -p "Type '$CONFIRMATION' to continue: " answer
[ "$answer" = "$CONFIRMATION" ] || die "not confirmed; nothing was changed"

# --- preconditions -------------------------------------------------------------
export AWS_PAGER=""

profiles="$(aws configure list-profiles)"
if grep -qxF "$PROFILE" <<<"$profiles"; then
  die "a local AWS profile named '$PROFILE' already exists; run scripts/iam-remove.sh or remove it first"
fi

caller_arn="$(aws sts get-caller-identity --query Arn --output text)"
case "$caller_arn" in
  *":user/$USER_NAME") die "the lab user cannot be the administrator identity" ;;
esac

# The account id is resolved now and never written to a file.
account_id="$(aws sts get-caller-identity --query Account --output text)"
[[ "$account_id" =~ ^[0-9]+$ ]] || die "could not resolve the account id"
policy_arn_prefix="arn:aws:iam::$account_id:policy"

# Prints a policy template with the account id filled in.
render() {
  local template
  template="$(<"$1")"
  printf '%s' "${template//__ACCOUNT_ID__/$account_id}" | jq -c .
}

create_policy() {
  local name="$1" document
  document="$(render "$2")"
  echo "Creating policy $name"
  aws iam create-policy --policy-name "$name" --policy-document "$document" --tags "$TAG" >/dev/null
}

on_exit() {
  local status=$?
  if [ "$status" -ne 0 ]; then
    echo "The setup did not finish. Run scripts/iam-remove.sh to remove what was created." >&2
  fi
}
trap on_exit EXIT

# --- policies and user ----------------------------------------------------------
create_policy "$BOUNDARY_NAME" "$policy_dir/boundary.json"

operator_policies=()
for template in "$policy_dir"/operator-*.json; do
  name="$PREFIX-$(basename "$template" .json)"
  create_policy "$name" "$template"
  operator_policies+=("$name")
done

echo "Creating user $USER_NAME"
aws iam create-user --user-name "$USER_NAME" --permissions-boundary "$policy_arn_prefix/$BOUNDARY_NAME" --tags "$TAG" >/dev/null

for name in "${operator_policies[@]}"; do
  echo "Attaching policy $name"
  aws iam attach-user-policy --user-name "$USER_NAME" --policy-arn "$policy_arn_prefix/$name"
done

# --- access key ------------------------------------------------------------------
# The secret only travels through pipes: it is never held in a variable, passed as
# an argument, written to a temporary file or printed. The "User Name" column of
# the CSV is the name of the profile that the import creates.
echo "Creating the access key and storing it in the local profile '$PROFILE'"
aws iam create-access-key --user-name "$USER_NAME" --output json |
  jq -r --arg profile "$PROFILE" \
    '"User Name,Access key ID,Secret access key", ([$profile, .AccessKey.AccessKeyId, .AccessKey.SecretAccessKey] | join(","))' |
  aws configure import --csv file:///dev/stdin >/dev/null
aws configure set region "$REGION" --profile "$PROFILE"

# --- verification -----------------------------------------------------------------
# A new access key takes a few seconds to be accepted.
echo "Verifying the profile '$PROFILE'"
for attempt in $(seq 1 12); do
  if env -u AWS_ACCESS_KEY_ID -u AWS_SECRET_ACCESS_KEY -u AWS_SESSION_TOKEN -u AWS_SECURITY_TOKEN \
    aws sts get-caller-identity --profile "$PROFILE" >/dev/null 2>&1; then
    echo "Success: the profile '$PROFILE' works."
    exit 0
  fi
  echo "Not accepted yet (attempt $attempt of 12)"
  sleep 5
done
die "the profile '$PROFILE' could not be verified"
