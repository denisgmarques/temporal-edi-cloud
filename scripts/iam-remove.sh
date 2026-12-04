#!/usr/bin/env bash
# Removes everything that scripts/iam-create.sh created: the lab user, its access
# keys, its policies, the permissions boundary and the local "lab" profile. An
# administrator runs it by hand, with administrator credentials, after
# `make destroy`. Running it again is safe.
set -euo pipefail
# Command substitutions stop on errors too: a failed query never reads as empty.
shopt -s inherit_errexit
umask 077

PREFIX=temporal-edi-cloud
USER_NAME="$PREFIX-lab"
BOUNDARY_NAME="$PREFIX-boundary"
PROFILE=lab
CONFIRMATION="remove $USER_NAME"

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

echo "This deletes the IAM user $USER_NAME, its access keys, its policies, the"
echo "permissions boundary and the local AWS profile '$PROFILE'."
read -r -p "Type '$CONFIRMATION' to continue: " answer
[ "$answer" = "$CONFIRMATION" ] || die "not confirmed; nothing was changed"

export AWS_PAGER=""

caller_arn="$(aws sts get-caller-identity --query Arn --output text)"
case "$caller_arn" in
  *":user/$USER_NAME") die "the lab user cannot be the administrator identity" ;;
esac
account_id="$(aws sts get-caller-identity --query Account --output text)"
[[ "$account_id" =~ ^[0-9]+$ ]] || die "could not resolve the account id"
boundary_arn="arn:aws:iam::$account_id:policy/$BOUNDARY_NAME"

# exists IAM-COMMAND [ARGS...]: succeeds when the entity exists and fails when IAM
# says it does not. Any other error stops the script: it must never read as
# "already removed".
exists() {
  local errors
  if errors="$(aws iam "$@" 2>&1 >/dev/null)"; then
    return 0
  fi
  case "$errors" in
    *NoSuchEntity*) return 1 ;;
  esac
  die "IAM query '$1' failed: $errors"
}

lab_roles() {
  aws iam list-roles --query "Roles[?starts_with(RoleName, '$PREFIX-')].RoleName" --output text
}

# The boundary and the operator policies, one ARN per word.
lab_policies() {
  aws iam list-policies --scope Local --output text \
    --query "Policies[?PolicyName=='$BOUNDARY_NAME' || starts_with(PolicyName, '$PREFIX-operator-')].Arn"
}

# Turns the text output of a list query into one item per line.
items() {
  tr -s '[:space:]' '\n' <<<"$1" | grep -vxE 'None|' || true
}

# --- refuse while the lab is deployed --------------------------------------------
roles="$(lab_roles)"
if [ -n "$(items "$roles")" ]; then
  die "lab roles still exist ($(items "$roles" | tr '\n' ' ')); run 'make destroy' first"
fi

# --- user and access keys -----------------------------------------------------------
if exists get-user --user-name "$USER_NAME"; then
  keys="$(aws iam list-access-keys --user-name "$USER_NAME" --query 'AccessKeyMetadata[].AccessKeyId' --output text)"
  for key_id in $(items "$keys"); do
    echo "Deleting an access key of $USER_NAME"
    aws iam delete-access-key --user-name "$USER_NAME" --access-key-id "$key_id"
  done

  attached="$(aws iam list-attached-user-policies --user-name "$USER_NAME" --query 'AttachedPolicies[].PolicyArn' --output text)"
  for arn in $(items "$attached"); do
    echo "Detaching a policy from $USER_NAME"
    aws iam detach-user-policy --user-name "$USER_NAME" --policy-arn "$arn"
  done

  inline="$(aws iam list-user-policies --user-name "$USER_NAME" --query 'PolicyNames[]' --output text)"
  for name in $(items "$inline"); do
    echo "Deleting the inline policy $name"
    aws iam delete-user-policy --user-name "$USER_NAME" --policy-name "$name"
  done

  boundary="$(aws iam get-user --user-name "$USER_NAME" --query 'User.PermissionsBoundary.PermissionsBoundaryArn' --output text)"
  if [ -n "$(items "$boundary")" ]; then
    aws iam delete-user-permissions-boundary --user-name "$USER_NAME"
  fi

  echo "Deleting user $USER_NAME"
  aws iam delete-user --user-name "$USER_NAME"
else
  echo "User $USER_NAME does not exist"
fi

# --- policies, including the boundary -----------------------------------------------
policies="$(lab_policies)"
for arn in $(items "$policies"); do
  name="${arn##*/}"
  versions="$(aws iam list-policy-versions --policy-arn "$arn" --query 'Versions[?!IsDefaultVersion].VersionId' --output text)"
  for version in $(items "$versions"); do
    aws iam delete-policy-version --policy-arn "$arn" --version-id "$version"
  done
  echo "Deleting policy $name"
  aws iam delete-policy --policy-arn "$arn"
done

# --- local profile --------------------------------------------------------------------
# Removes one section of an AWS CLI file and leaves everything else untouched.
remove_section() {
  python3 -I - "$1" "$2" <<'PY'
import os
import re
import sys
import tempfile

path, section = os.path.realpath(os.path.expanduser(sys.argv[1])), sys.argv[2]
if not os.path.isfile(path):
    sys.exit(0)

with open(path, encoding="utf-8") as source:
    lines = source.readlines()

kept, skipping = [], False
for line in lines:
    header = re.match(r"\s*\[([^\]]*)\]", line)
    if header:
        skipping = " ".join(header.group(1).split()) == section
    if not skipping:
        kept.append(line)

if kept != lines:
    # Replace the file in one step; the temporary file is readable by its owner only.
    descriptor, temporary = tempfile.mkstemp(dir=os.path.dirname(path))
    with os.fdopen(descriptor, "w", encoding="utf-8") as target:
        target.writelines(kept)
    os.chmod(temporary, os.stat(path).st_mode & 0o777)
    os.replace(temporary, path)
PY
}

echo "Removing the local profile '$PROFILE'"
remove_section "${AWS_SHARED_CREDENTIALS_FILE:-$HOME/.aws/credentials}" "$PROFILE"
remove_section "${AWS_CONFIG_FILE:-$HOME/.aws/config}" "profile $PROFILE"

# --- verification ----------------------------------------------------------------------
# Prints one line per thing that is still there. IAM listings may lag behind a
# deletion, so the caller repeats it a few times.
remainders() {
  local profiles left arn
  if exists get-user --user-name "$USER_NAME"; then
    echo "user $USER_NAME (and possibly its access keys)"
  fi
  if exists get-policy --policy-arn "$boundary_arn"; then
    echo "permissions boundary $BOUNDARY_NAME"
  fi
  left="$(lab_policies)" || exit 1
  for arn in $(items "$left"); do
    echo "policy ${arn##*/}"
  done
  profiles="$(aws configure list-profiles)" || exit 1
  if grep -qxF "$PROFILE" <<<"$profiles"; then
    echo "local AWS profile '$PROFILE'"
  fi
}

for attempt in 1 2 3 4 5 6; do
  # A failing query makes the assignment fail, which stops the script.
  remaining="$(remainders)" || exit 1
  if [ -z "$remaining" ]; then
    echo "Verified: the lab user, its keys, its policies and the profile '$PROFILE' are gone."
    exit 0
  fi
  [ "$attempt" -eq 6 ] || sleep 5
done
echo "error: the removal is incomplete. Still present:" >&2
echo "$remaining" >&2
exit 1
