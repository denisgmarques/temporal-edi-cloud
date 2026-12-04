#!/usr/bin/env bash
# Text analysis of the Terraform configuration: cost, exposure, lifetime, tagging
# and IAM rules, plus the coverage of every resource type by the IAM policies of
# the lab. Nothing is executed and nothing talks to AWS.
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
cd "$REPO_ROOT"

command -v jq >/dev/null 2>&1 || fail "required tool is missing: jq"

for name in versions providers variables network storage messaging iam lambda compute outputs; do
  [ -f "infra/$name.tf" ] || fail "required file is missing: infra/$name.tf"
done
files=(infra/*.tf)

# The whole configuration without comment lines.
config="$(cat "${files[@]}" | grep -Ev '^[[:space:]]*(#|//)')"
if grep -Eq '^[[:space:]]*/\*' <<<"$config"; then
  fail "use line comments only, so that this analysis can skip them"
fi

# block HEADER: the top level blocks that start with the header. `terraform fmt`
# (part of `make test`) keeps their closing brace in the first column.
block() {
  awk -v header="$1" '
    index($0, header) == 1 { inside = 1 }
    inside { print }
    inside && (/^[}]/ || /[{][}][[:space:]]*$/) { inside = 0 }
  ' <<<"$config"
}

# names TYPE: the names of the resources of a type.
names() {
  sed -nE "s/^resource \"$1\" \"([^\"]+)\".*/\1/p" <<<"$config"
}

# resource TYPE NAME: one resource block, which must exist.
resource() {
  local text
  text="$(block "resource \"$1\" \"$2\"")"
  [ -n "$text" ] || fail "missing resource $1.$2"
  printf '%s\n' "$text"
}

# has TEXT NAME VALUE: the text sets the attribute to the value (a regex).
has() {
  grep -Eq "^[[:space:]]*$2[[:space:]]*=[[:space:]]*$3[[:space:]]*$" <<<"$1" ||
    fail "expected '$2 = $3' in: $(head -n1 <<<"$1")"
}

# mentions TEXT STRING
mentions() {
  grep -qF -- "$2" <<<"$1" || fail "expected '$2' in: $(head -n1 <<<"$1")"
}

# absent REGEX MESSAGE: nothing in the configuration matches.
absent() {
  if grep -Eq -- "$1" <<<"$config"; then
    fail "$2: $(grep -E -m1 -- "$1" <<<"$config")"
  fi
}

# --- provider and state ---------------------------------------------------------
provider="$(block 'provider "aws"')"
has "$provider" region '"us-east-1"'
has "$provider" profile '"lab"'
mentions "$provider" 'default_tags {'
has "$provider" Project 'local\.project'
has "$(block locals)" project '"temporal-edi-cloud"'
[ "$(grep -c '^provider ' <<<"$config")" -eq 1 ] || fail "expected exactly one provider"
absent '^[[:space:]]*(backend|cloud)[[:space:]]+("[^"]*"[[:space:]]*)?\{' "the state must stay local"
absent '^[[:space:]]*(access_key|secret_key|token)[[:space:]]*=' "no credential in the configuration"
absent '^module ' "modules would hide resources from this analysis"

# --- cost: excluded services (RNF-02) -------------------------------------------------
absent '"aws_(nat_gateway|lb|alb|elb|lb_[a-z_]+|eks_[a-z_]+|rds_[a-z_]+|db_[a-z_]+|transfer_[a-z_]+)"' \
  "excluded service"
absent '"aws_(eip|autoscaling_group|launch_template|spot_instance_request|spot_fleet_request|ec2_fleet|key_pair)"' \
  "resource that adds instances, addresses or SSH keys"
absent 'vpc_endpoint_type[[:space:]]*=[[:space:]]*"(Interface|GatewayLoadBalancer)"' "paid VPC endpoint"
has "$(resource aws_vpc_endpoint s3)" vpc_endpoint_type '"Gateway"'
has "$(resource aws_vpc_endpoint s3)" route_table_ids '\[aws_route_table\.private\.id\]'

# --- network exposure (RNF-01) ------------------------------------------------------------
absent '"aws_(security_group_rule|default_security_group|network_acl[a-z_]*)"' \
  "use standalone security group rules only"
absent '^[[:space:]]*(dynamic[[:space:]]+"ingress"|ingress[[:space:]]*[={])' "inline ingress rule"
[ "$(names aws_security_group | sort | tr '\n' ' ')" = 'instance router ' ] ||
  fail "expected exactly the instance and router security groups"
[ "$(names aws_vpc_security_group_ingress_rule)" = temporal_from_router ] ||
  fail "expected exactly one ingress rule"
ingress="$(block 'resource "aws_vpc_security_group_ingress_rule"')"
if grep -Eq 'cidr_ipv[46]|prefix_list_id|0\.0\.0\.0/0|::/0' <<<"$ingress"; then
  fail "no ingress from an address range, least of all from the internet"
fi
has "$ingress" security_group_id 'aws_security_group\.instance\.id'
has "$ingress" referenced_security_group_id 'aws_security_group\.router\.id'
has "$ingress" from_port 'local\.temporal_port'
has "$ingress" to_port 'local\.temporal_port'
has "$(block locals)" temporal_port 7233
has "$(resource aws_vpc_security_group_egress_rule router_to_temporal)" referenced_security_group_id \
  'aws_security_group\.instance\.id'
has "$(resource aws_vpc_security_group_egress_rule router_to_s3)" prefix_list_id \
  'aws_vpc_endpoint\.s3\.prefix_list_id'
has "$(resource aws_vpc_security_group_egress_rule router_to_s3)" from_port 443
[ "$(names aws_route)" = public_internet ] || fail "only the public subnet may have a default route"
has "$(resource aws_route public_internet)" route_table_id 'aws_route_table\.public\.id'

# --- the single instance (RF-15, RF-20, RNF-03) --------------------------------------------------
[ "$(grep -c '^resource "aws_instance" ' <<<"$config")" -eq 1 ] || fail "expected exactly one aws_instance"
instance="$(block 'resource "aws_instance"')"
if grep -Eq '^  (count|for_each)[[:space:]]*=' <<<"$instance"; then
  fail "the instance must not use count or for_each"
fi
has "$instance" instance_type 'var\.instance_type'
has "$instance" instance_initiated_shutdown_behavior '"terminate"'
has "$instance" private_ip 'local\.instance_private_ip'
has "$(block locals)" instance_private_ip '"10\.20\.1\.10"'
has "$instance" user_data_replace_on_change true
mentions "$instance" 'templates/user_data.sh.tftpl'
has "$instance" http_tokens '"required"'
has "$instance" http_put_response_hop_limit 2
mentions "$instance" 'cpu_credits = credit_specification.value'
mentions "$instance" '["standard"]'
has "$instance" ignore_changes '\[ami\]'
mentions "$instance" 'aws_s3_object.bundle,'
mentions "$instance" 'aws_iam_role_policy.instance,'
absent '^[[:space:]]*(key_name|disable_api_termination|disable_api_stop)[[:space:]]*=' \
  "no SSH key and nothing that blocks the termination"

root="$(sed -n '/^  root_block_device {/,/^  }/p' <<<"$instance")"
[ -n "$root" ] || fail "the instance needs a root_block_device block"
has "$root" delete_on_termination true
has "$root" volume_size 16
has "$root" volume_type '"gp3"'
mentions "$root" 'tags = {'
has "$root" Project 'local\.project'
absent '"aws_ebs_volume"|^[[:space:]]*ebs_block_device[[:space:]]*\{' "no extra volume"

type_variable="$(block 'variable "instance_type"')"
has "$type_variable" default '"t3\.small"'
mentions "$type_variable" 'contains(["t3.small", "c7i-flex.large"], var.instance_type)'

# --- timer settings ---------------------------------------------------------------------------------
for setting in retailer_response_deadline_seconds:600 retailer_reminder_after_seconds:300 \
  supplier_decision_deadline_seconds:480 panel_refresh_seconds:3; do
  name="${setting%:*}"
  has "$(block "variable \"$name\"")" default "${setting#*:}"
  has "$instance" "$name" "var\.$name"
done

# --- storage and delivery (RF-11, RF-14, RF-19, CT-03) ------------------------------------------------
has "$(resource aws_s3_bucket lab)" force_destroy true
has "$(resource aws_s3_bucket lab)" bucket '"\$\{local\.project\}-\$\{local\.account_id\}"'
public_access="$(resource aws_s3_bucket_public_access_block lab)"
for setting in block_public_acls block_public_policy ignore_public_acls restrict_public_buckets; do
  has "$public_access" "$setting" true
done
resource aws_s3_bucket_server_side_encryption_configuration lab >/dev/null
has "$(resource aws_s3_object bundle)" key 'local\.bundle_key'
has "$(block locals)" bundle_key '"deploy/bundle\.tar\.gz"'

[ "$(names aws_sqs_queue | sort | tr '\n' ' ')" = 'dead_letter inbound ' ] || fail "expected the queue and its DLQ"
inbound="$(resource aws_sqs_queue inbound)"
has "$inbound" visibility_timeout_seconds 30
has "$inbound" maxReceiveCount 5
has "$inbound" deadLetterTargetArn 'aws_sqs_queue\.dead_letter\.arn'
has "$inbound" name '"\$\{local\.project\}-inbound"'
has "$(resource aws_sqs_queue dead_letter)" name '"\$\{local\.project\}-dlq"'
mentions "$(resource aws_sqs_queue_policy inbound)" '"aws:SourceArn" = aws_s3_bucket.lab.arn'

notification="$(resource aws_s3_bucket_notification edi)"
prefixes="$(sed -nE 's/^[[:space:]]*filter_prefix[[:space:]]*=[[:space:]]*"([^"]*)"/\1/p' <<<"$notification" | sort | tr '\n' ' ')"
[ "$prefixes" = 'to-retailer/ to-supplier/ ' ] || fail "notifications must cover exactly the two EDI prefixes: $prefixes"
[ "$(grep -cE '^  queue \{' <<<"$notification")" -eq 2 ] || fail "expected two queue notifications"

# --- router Lambda ----------------------------------------------------------------------------------------
group="$(resource aws_cloudwatch_log_group router)"
has "$group" name '"/aws/lambda/\$\{local\.function_name\}"'
has "$group" retention_in_days '[0-9]+'
has "$(block locals)" function_name '"\$\{local\.project\}-router"'
function="$(resource aws_lambda_function router)"
has "$function" function_name 'local\.function_name'
has "$function" runtime '"provided\.al2023"'
has "$function" handler '"bootstrap"'
has "$function" architectures '\["x86_64"\]'
has "$function" memory_size 256
has "$function" timeout 20
has "$function" subnet_ids '\[aws_subnet\.private\.id\]'
has "$function" security_group_ids '\[aws_security_group\.router\.id\]'
has "$function" TEMPORAL_ADDRESS '"\$\{local\.instance_private_ip\}:\$\{local\.temporal_port\}"'
mentions "$function" 'aws_cloudwatch_log_group.router,'
mentions "$function" 'aws_iam_role_policy.router,'
mentions "$(resource aws_security_group router)" 'depends_on = [aws_iam_role_policy.router]'
absent 'reserved_concurrent_executions' "no reserved concurrency"
mapping="$(resource aws_lambda_event_source_mapping inbound)"
has "$mapping" batch_size 5
has "$mapping" function_response_types '\["ReportBatchItemFailures"\]'
has "$mapping" event_source_arn 'aws_sqs_queue\.inbound\.arn'

# --- roles (RF-21, RF-22, RNF-04) -------------------------------------------------------------------------------
[ "$(names aws_iam_role | sort | tr '\n' ' ')" = 'instance router ' ] || fail "expected exactly two roles"
for role in $(names aws_iam_role); do
  has "$(resource aws_iam_role "$role")" permissions_boundary 'local\.permissions_boundary_arn'
done
mentions "$(block locals)" ':policy/${local.project}-boundary"'
absent '"aws_iam_(user[a-z_]*|access_key|group[a-z_]*|policy|policy_attachment|role_policy_attachment|role_policy_attachments_exclusive)"' \
  "only roles with inline policies are allowed"
absent 'managed_policy_arns' "no managed policy"
absent 'Action[[:space:]]*=[[:space:]]*"([a-z0-9]+:)?\*"|^[[:space:]]*"([a-z0-9]+:)?\*",?$|NotAction' \
  "a role grants a whole service or every action"
if grep -qF 'logs:CreateLogGroup' <<<"$config"; then
  fail "no role may create log groups"
fi
if grep -qF 'sqs:DeleteMessage' <<<"$(resource aws_iam_role_policy instance)"; then
  fail "the instance must not delete messages"
fi

# --- validation without dist/ (RF-28) ------------------------------------------------------------------------------
unguarded="$(grep -E '\bfile(md5|sha1|sha256|sha512|base64|base64sha256|base64sha512)?\(' <<<"$config" |
  grep -v 'fileexists(' || true)"
[ -z "$unguarded" ] || fail "file functions must be guarded with fileexists: $unguarded"
for artifact in bundle_path lambda_path; do
  grep -qE "fileexists\(local\.$artifact\) \?" <<<"$config" || fail "no guarded hash of local.$artifact"
done

# --- the lab user may create everything (RF-18) ------------------------------------------------------------------------------
# Terraform type -> the IAM action that creates it (for data sources: reads it).
declare -A create_action=(
  [aws_vpc]=ec2:CreateVpc
  [aws_subnet]=ec2:CreateSubnet
  [aws_internet_gateway]=ec2:CreateInternetGateway
  [aws_route_table]=ec2:CreateRouteTable
  [aws_route]=ec2:CreateRoute
  [aws_route_table_association]=ec2:AssociateRouteTable
  [aws_vpc_endpoint]=ec2:CreateVpcEndpoint
  [aws_security_group]=ec2:CreateSecurityGroup
  [aws_vpc_security_group_ingress_rule]=ec2:AuthorizeSecurityGroupIngress
  [aws_vpc_security_group_egress_rule]=ec2:AuthorizeSecurityGroupEgress
  [aws_instance]=ec2:RunInstances
  [aws_s3_bucket]=s3:CreateBucket
  [aws_s3_bucket_public_access_block]=s3:PutBucketPublicAccessBlock
  [aws_s3_bucket_server_side_encryption_configuration]=s3:PutEncryptionConfiguration
  [aws_s3_bucket_notification]=s3:PutBucketNotification
  [aws_s3_object]=s3:PutObject
  [aws_sqs_queue]=sqs:CreateQueue
  [aws_sqs_queue_policy]=sqs:SetQueueAttributes
  [aws_iam_role]=iam:CreateRole
  [aws_iam_role_policy]=iam:PutRolePolicy
  [aws_iam_instance_profile]=iam:CreateInstanceProfile
  [aws_cloudwatch_log_group]=logs:CreateLogGroup
  [aws_lambda_function]=lambda:CreateFunction
  [aws_lambda_event_source_mapping]=lambda:CreateEventSourceMapping
  # sts:GetCallerIdentity works without any permission.
  [data.aws_caller_identity]=none
  [data.aws_ssm_parameter]=ssm:GetParameter
)

# allows ACTION POLICY...: some statement allows the action and no unconditional
# statement denies it.
allows() {
  local action="$1"
  shift
  jq -se --arg action "$action" '
    def covers: [.Action] | flatten
      | any(. as $pattern | $action | test("^" + ($pattern | gsub("\\*"; ".*")) + "$"));
    [.[].Statement[]]
    | any(.Effect == "Allow" and covers)
      and (any(.Effect == "Deny" and (has("Condition") | not) and covers) | not)
  ' "$@" >/dev/null
}

shopt -s nullglob
operators=(scripts/iam/operator-*.json)
[ "${#operators[@]}" -gt 0 ] || fail "no operator policy found"
boundary=scripts/iam/boundary.json

# The check itself must be able to fail.
if allows iam:CreateUser "${operators[@]}" || allows iam:CreateUser "$boundary"; then
  fail "the policy coverage check is broken"
fi

used="$(sed -nE 's/^resource "(aws_[a-z0-9_]+)".*/\1/p; s/^data "(aws_[a-z0-9_]+)".*/data.\1/p' <<<"$config" | sort -u)"
[ -n "$used" ] || fail "no resource found"
for type in $used; do
  action="${create_action[$type]:-}"
  [ -n "$action" ] || fail "add the create action of $type to the table of this test"
  [ "$action" != none ] || continue
  allows "$action" "${operators[@]}" || fail "the operator policies do not allow $action ($type)"
  allows "$action" "$boundary" || fail "the boundary does not allow $action ($type)"
done

# The roles may not be granted more than the boundary lets through.
role_actions="$(block 'resource "aws_iam_role_policy"' |
  grep -oE '"(ec2|ec2messages|logs|s3|sqs|ssm|ssmmessages):[A-Za-z]+"' | tr -d '"' | sort -u)"
[ -n "$role_actions" ] || fail "no role permission found"
for action in $role_actions; do
  allows "$action" "$boundary" || fail "the boundary does not allow the role permission $action"
done
