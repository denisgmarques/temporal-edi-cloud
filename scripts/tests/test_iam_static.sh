#!/usr/bin/env bash
# Static checks of the IAM policies and scripts. The IAM scripts are NEVER
# executed here, not even against fakes: this file only reads them.
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
cd "$REPO_ROOT"

command -v jq >/dev/null 2>&1 || fail "required tool is missing: jq"

scripts=(scripts/iam-create.sh scripts/iam-remove.sh)
boundary=scripts/iam/boundary.json
shopt -s nullglob
operators=(scripts/iam/operator-*.json)
[ "${#operators[@]}" -gt 0 ] || fail "no operator policy found"
policies=("$boundary" "${operators[@]}")

# --- scripts parse ---------------------------------------------------------------
for script in "${scripts[@]}"; do
  bash -n "$script" || fail "$script has a syntax error"
done

# --- policies: JSON, size and forbidden grants -------------------------------------
for policy in "${policies[@]}"; do
  jq -e '.Version == "2012-10-17" and (.Statement | length > 0)' "$policy" >/dev/null ||
    fail "$policy is not a valid policy document"
  size="$(tr -d '[:space:]' <"$policy" | wc -c)"
  [ "$size" -lt 6144 ] || fail "$policy has $size non-whitespace characters, the limit is 6144"
  jq -e '[.Statement[] | select(.Effect == "Allow")
          | select(has("NotAction") or ([.Action] | flatten | index("*") != null))] | length == 0' \
    "$policy" >/dev/null || fail "$policy grants every action"
  if grep -q 'AdministratorAccess' "$policy"; then
    fail "$policy mentions AdministratorAccess"
  fi
done
for script in "${scripts[@]}"; do
  if grep -q 'AdministratorAccess' "$script"; then
    fail "$script mentions AdministratorAccess"
  fi
done

# --- operator policies: no user or key management, region and name bound -------------
for policy in "${operators[@]}"; do
  jq -e '[.Statement[] | select(.Effect == "Allow") | [.Action] | flatten[]
          | select(test("^iam:\\*|User|AccessKey|LoginProfile|^iam:(Create|Delete|Attach|Detach|SetDefault)Policy"))]
         | length == 0' "$policy" >/dev/null || fail "$policy grants user, key or managed policy management"
  jq -e '[.Statement[] | [.Action] | flatten[] | select(test("^[a-z0-9-]+:\\*$"))] | length == 0' \
    "$policy" >/dev/null || fail "$policy grants a whole service"
  # S3, SQS, Lambda, log and IAM role permissions are scoped by the name prefix;
  # only listings and the event source mappings (random ids) are not.
  jq -e '[.Statement[]
          | select(.Sid | test("^(Listings|ListRoles|LabEventSourceMapping|EventSourceMappingReadAndTags)$") | not)
          | select([.Action] | flatten | any(test("^(s3|sqs|lambda|logs|iam):")))
          | [.Resource] | flatten[]
          | select(contains("temporal-edi-cloud") | not)] | length == 0' "$policy" >/dev/null ||
    fail "$policy has a statement that is not scoped by the name prefix"
  # Every statement of a regional service is bound to us-east-1, by condition or by ARN.
  jq -e '[.Statement[]
          | select([.Action] | flatten | any(startswith("iam:") | not))
          | select((.Condition.StringEquals["aws:RequestedRegion"] == "us-east-1") | not)
          | select(([.Resource] | flatten
                    | all(test("^arn:aws:[a-z0-9]+:us-east-1:") or contains(":session/"))) | not)]
         | length == 0' "$policy" >/dev/null || fail "$policy has a statement that is not bound to us-east-1"
done

all_operators="$(jq -s '[.[].Statement[]]' "${operators[@]}")"

jq -e '[.[] | select(.Action == "ec2:RunInstances")
        | select([.Resource] | flatten | any(contains(":instance/")))]
       | length == 1 and .[0].Condition.StringEquals["ec2:InstanceType"] == ["t3.small", "c7i-flex.large"]' \
  <<<"$all_operators" >/dev/null || fail "RunInstances must limit the instance types"

for action in ec2:TerminateInstances ec2:DeleteVpc ec2:DeleteSecurityGroup ec2:DeleteSubnet \
  ec2:DeleteRouteTable ec2:DeleteInternetGateway ec2:DeleteVpcEndpoints ec2:DeleteTags; do
  jq -e --arg action "$action" '[.[] | select([.Action] | flatten | index($action) != null)]
        | length > 0 and all(.Condition.StringEquals["aws:ResourceTag/Project"] == "temporal-edi-cloud")' \
    <<<"$all_operators" >/dev/null || fail "$action must be conditioned on the project tag"
done

jq -e '[.[] | select([.Action] | flatten | index("iam:PassRole") != null)
        | [.Resource, .Condition.StringEquals["iam:PassedToService"]]] | sort == ([
          ["arn:aws:iam::__ACCOUNT_ID__:role/temporal-edi-cloud-instance", "ec2.amazonaws.com"],
          ["arn:aws:iam::__ACCOUNT_ID__:role/temporal-edi-cloud-router", "lambda.amazonaws.com"]
        ] | sort)' <<<"$all_operators" >/dev/null || fail "iam:PassRole must cover only the two lab roles"

# --- boundary: required Deny statements ------------------------------------------------
boundary_arn='arn:aws:iam::__ACCOUNT_ID__:policy/temporal-edi-cloud-boundary'

# denied ACTION RESOURCE: an unconditional Deny covers the action on the resource.
denied() {
  jq -e --arg action "$1" --arg resource "$2" '[.Statement[]
        | select(.Effect == "Deny" and (has("Condition") | not))
        | select([.Action] | flatten | index($action) != null)
        | select([.Resource] | flatten | index($resource) != null)] | length > 0' "$boundary" >/dev/null ||
    fail "the boundary must deny $1 on $2"
}

for action in iam:CreatePolicyVersion iam:DeletePolicy iam:DeletePolicyVersion iam:SetDefaultPolicyVersion; do
  denied "$action" 'arn:aws:iam::__ACCOUNT_ID__:policy/temporal-edi-cloud-*'
done
for action in iam:PutUserPermissionsBoundary iam:DeleteUserPermissionsBoundary iam:CreateUser \
  iam:CreateAccessKey iam:UpdateAccessKey iam:AttachUserPolicy iam:PutUserPolicy \
  iam:DeleteRolePermissionsBoundary; do
  denied "$action" '*'
done
for action in iam:CreateRole iam:PutRolePolicy iam:AttachRolePolicy iam:PutRolePermissionsBoundary; do
  jq -e --arg action "$action" --arg arn "$boundary_arn" '[.Statement[]
        | select(.Effect == "Deny" and .Resource == "*")
        | select([.Action] | flatten | index($action) != null)
        | select(.Condition == {"StringNotEquals": {"iam:PermissionsBoundary": $arn}})] | length > 0' \
    "$boundary" >/dev/null || fail "the boundary must deny $action without the boundary"
done

# --- no account id anywhere -----------------------------------------------------------------
for file in "${policies[@]}" "${scripts[@]}"; do
  if grep -Eq '(^|[^0-9])[0-9]{12}([^0-9]|$)' "$file"; then
    fail "$file holds a 12 digit literal"
  fi
done
grep -q '__ACCOUNT_ID__' "$boundary" || fail "the boundary must use the account id placeholder"

# --- scripts: safety rules -------------------------------------------------------------------
# The script without comment lines and with continued lines joined.
code() {
  sed -e ':join' -e '/\\$/{N;s/\\\n[[:space:]]*/ /;b join' -e '}' "$1" | grep -Ev '^[[:space:]]*#'
}

# Joins pipelines that are split after the pipe symbol as well.
pipelines() {
  code "$1" | sed -e ':join' -e '/|[[:space:]]*$/{N;s/\n[[:space:]]*/ /;b join' -e '}'
}

# First line number of the code that matches the pattern, or nothing.
first_line() {
  code "$1" | grep -nE -m1 -- "$2" | cut -d: -f1 || true
}

for script in "${scripts[@]}"; do
  if code "$script" | grep -Eq 'set[[:space:]]+(-[a-wyz]*x|-o[[:space:]]+xtrace)|^#!.*[[:space:]]-[a-z]*x'; then
    fail "$script enables shell tracing"
  fi
  if head -n1 "$script" | grep -q -- ' -[a-z]*x'; then
    fail "$script enables shell tracing in its first line"
  fi

  tools_line="$(first_line "$script" '^for tool in aws jq python3')"
  tty_line="$(first_line "$script" '\[ -t 0 \] && \[ -t 1 \] \|\| die')"
  identity_line="$(first_line "$script" 'AWS_PROFILE:-')"
  read_line="$(first_line "$script" '^read -r -p ')"
  confirm_line="$(first_line "$script" '^\[ "\$answer" = "\$CONFIRMATION" \] \|\| die')"
  # Any mention of an aws sub-command counts, also inside functions.
  aws_line="$(first_line "$script" '(^|[^[:alnum:]_-])aws[[:space:]]+(--|iam|sts|configure|s3|ec2)')"
  for guard in "$tools_line" "$tty_line" "$identity_line" "$read_line" "$confirm_line"; do
    [ -n "$guard" ] || fail "$script lacks one of the guards (tools, terminal, identity, confirmation)"
    [ -n "$aws_line" ] && [ "$guard" -lt "$aws_line" ] ||
      fail "$script must run its guards before the first aws call"
  done
  code "$script" | grep -qF 'die "required tool is missing: $tool"' || fail "$script must name a missing tool"
done

create=scripts/iam-create.sh
remove=scripts/iam-remove.sh

# The secret goes from the API straight into the CLI configuration.
[ "$(code "$create" | grep -c 'create-access-key')" -eq 1 ] || fail "expected exactly one create-access-key"
pipelines "$create" | grep -Eq \
  '^aws iam create-access-key [^|;]*\| jq [^;]*\| aws configure import --csv file:///dev/stdin >/dev/null$' ||
  fail "the new access key must be piped into 'aws configure import' and nowhere else"
[ "$(code "$create" | grep -c 'SecretAccessKey')" -eq 1 ] || fail "the secret must appear only in the jq filter"
for script in "${scripts[@]}"; do
  if code "$script" | grep -Eqi '(echo|printf)[^|]*\$\{?[a-z_]*(secret|session_token|access_key)'; then
    fail "$script prints a secret variable"
  fi
  if code "$script" | grep -Eqw 'tee|aws_secret_access_key|--debug'; then
    fail "$script may leak a secret"
  fi
done

# Refusals.
code "$create" | grep -qF 'aws configure list-profiles' || fail "$create must refuse an existing lab profile"
for script in "${scripts[@]}"; do
  code "$script" | grep -qF '*":user/$USER_NAME") die' || fail "$script must refuse the lab user as administrator"
done

# Tags on the user and on every policy.
grep -qxF 'TAG="Key=Project,Value=$PREFIX"' "$create" || fail "$create must define the project tag"
grep -qxF 'PREFIX=temporal-edi-cloud' "$create" || fail "$create must use the project prefix"
for call in 'aws iam create-policy ' 'aws iam create-user '; do
  code "$create" | grep -F "$call" | grep -qF -- '--tags "$TAG"' || fail "$create must tag: $call"
done
code "$create" | grep -F 'aws iam create-user ' | grep -qF -- '--permissions-boundary' ||
  fail "the user must be created with the boundary"

# Removal: refuses while deployed, removes only the lab profile, verifies.
roles_line="$(first_line "$remove" 'die "lab roles still exist')"
delete_line="$(first_line "$remove" 'aws iam (delete|detach)')"
[ -n "$roles_line" ] && [ -n "$delete_line" ] && [ "$roles_line" -lt "$delete_line" ] ||
  fail "$remove must refuse while lab roles exist, before deleting anything"
for call in delete-access-key delete-policy-version delete-policy delete-user-permissions-boundary delete-user; do
  code "$remove" | grep -qE "aws iam $call( |$)" || fail "$remove lacks: $call"
done
grep -qF 'remove_section "${AWS_SHARED_CREDENTIALS_FILE:-$HOME/.aws/credentials}" "$PROFILE"' "$remove" ||
  fail "$remove must remove the lab credentials"
grep -qF 'remove_section "${AWS_CONFIG_FILE:-$HOME/.aws/config}" "profile $PROFILE"' "$remove" ||
  fail "$remove must remove the lab configuration"
grep -qF '*NoSuchEntity*) return 1' "$remove" || fail "$remove must treat 'not found' as removed"
grep -qF 'echo "error: the removal is incomplete.' "$remove" || fail "$remove must report remainders"
[ "$(tail -n1 "$remove")" = 'exit 1' ] || fail "$remove must exit non-zero on a remainder"
for script in "${scripts[@]}"; do
  grep -qx 'shopt -s inherit_errexit' "$script" || fail "$script must stop on errors in substitutions"
  grep -qx 'umask 077' "$script" || fail "$script must set umask 077"
done
