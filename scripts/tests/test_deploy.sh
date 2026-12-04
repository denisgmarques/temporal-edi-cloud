#!/usr/bin/env bash
# Checks of the build script, the shared helpers, the Compose file and the
# instance bootstrap. Nothing here talks to AWS: the helpers and the build run in
# the isolated harness, where `aws` is a fake or absent.
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
cd "$REPO_ROOT"

command -v jq >/dev/null 2>&1 || fail "required tool is missing: jq"

build=scripts/build.sh
helpers=scripts/lib.sh
compose=deploy/compose.yaml
template=infra/templates/user_data.sh.tftpl

for script in "$build" "$helpers"; do
  bash -n "$script" || fail "$script has a syntax error"
done

harness_init

# --- user data -------------------------------------------------------------------
# Rough rendering of templatefile(): dummy values for ${name}, "$$" escapes kept.
rendered="$HARNESS_TMP/user_data.sh"
sed -E 's/(^|[^$])\$\{[a-z0-9_]+\}/\1dummy/g; s/\$\$\{/${/g' "$template" >"$rendered"
bash -n "$rendered" || fail "$template does not render to valid bash"
if grep -q '%{' "$template"; then
  fail "$template holds an unintended template directive"
fi
[ "$(wc -c <"$template")" -lt 16000 ] || fail "$template is too close to the 16 KB user data limit"

variables="$(grep -oE '(^|[^$])\$\{[a-z0-9_]+\}' "$template" | grep -oE '\{[a-z0-9_]+\}' | tr -d '{}' | sort -u | tr '\n' ' ')"
expected='aws_region bucket bundle_key bundle_sha256 dlq_url panel_refresh_seconds retailer_reminder_after_seconds retailer_response_deadline_seconds supplier_decision_deadline_seconds '
[ "$variables" = "$expected" ] || fail "unexpected template variables: $variables"

# First line number, outside comments, that matches the pattern.
line_of() {
  grep -nE -- "$1" "$template" | grep -Ev '^[0-9]+:[[:space:]]*#' | head -n1 | cut -d: -f1 || true
}

# before FIRST SECOND: both exist and FIRST comes earlier.
before() {
  local first second
  first="$(line_of "$1")"
  second="$(line_of "$2")"
  [ -n "$first" ] || fail "$template lacks: $1"
  [ -n "$second" ] || fail "$template lacks: $2"
  [ "$first" -lt "$second" ] || fail "$template: '$1' must come before '$2'"
}

before '4 \* 3600' '^OnCalendar=\$deadline$'
before '^OnCalendar=\$deadline$' '^Persistent=true$'
before '^Persistent=true$' '^systemctl enable --now lab-terminate\.timer$'
before '^systemctl enable --now lab-terminate\.timer$' '^shutdown -P \+240$'
for later in '^set -euo pipefail$' 'mkswap' 'dnf install' 'curl ' 'aws s3 cp' 'docker compose'; do
  before '^shutdown -P \+240$' "$later"
done
before 'mkswap' 'dnf install -y docker'
before 'dnf install -y docker' 'sha256sum -c -'
before 'sha256sum -c -' 'tar -xzf /tmp/bundle\.tar\.gz'
before 'tar -xzf /tmp/bundle\.tar\.gz' '^instance_id="\$\(read_instance_id\)"$'
before '^instance_id="\$\(read_instance_id\)"$' '^docker compose up -d$'
before '^docker compose up -d$' 'retry upload_status ready'
grep -qF 'upload_status failed' "$template" || fail "$template must report a failed boot"
grep -qF 'deploy/status/$id.json' "$template" || fail "$template must write the status object"
grep -qF 'deploy/status/$id.log' "$template" || fail "$template must upload the log of a failed boot"
grep -qF 'X-aws-ec2-metadata-token' "$template" || fail "$template must use IMDSv2"
grep -qE '^compose_sha256=[0-9a-f]{64}$' "$template" || fail "$template must pin the Compose checksum"
grep -qF 'echo "$compose_sha256  /tmp/docker-compose" | sha256sum -c -' "$template" ||
  fail "$template must verify the Compose plugin"
grep -qF 'echo "$bundle_sha256  /tmp/bundle.tar.gz" | sha256sum -c -' "$template" ||
  fail "$template must verify the bundle"

# --- Compose file ------------------------------------------------------------------
if grep -Eq '^[[:space:]]*build:' "$compose"; then
  fail "$compose must not build anything"
fi
for port in 8080 8233; do
  grep -qF -- "\"127.0.0.1:$port:$port\"" "$compose" || fail "$compose must bind $port to the loopback"
done

if command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
  dummy=(env AWS_REGION=us-east-1 LAB_BUCKET=dummy-bucket LAB_INSTANCE_ID=i-dummy
    LAB_DLQ_URL=https://queue.invalid/dlq)
  "${dummy[@]}" docker compose -f "$compose" config -q || fail "$compose is invalid"
  config="$("${dummy[@]}" docker compose -f "$compose" config --format json)"
  [ "$(jq -r '.services | keys | join(" ")' <<<"$config")" = 'panel retailer supplier temporal' ] ||
    fail "$compose must define exactly temporal, retailer, supplier and panel"
  jq -e '.services | all(has("build") | not)' <<<"$config" >/dev/null || fail "$compose has a build section"
  jq -e '.services | all((.mem_limit // 0 | tonumber) > 0)' <<<"$config" >/dev/null ||
    fail "every service needs a memory limit"
  jq -e '[.services[].mem_limit | tonumber] | add < 1610612736' <<<"$config" >/dev/null ||
    fail "the memory limits do not fit a 2 GiB instance"
  jq -e '[.services | to_entries[] | .key as $name | .value.ports[]?
          | "\($name) \(.host_ip // "any") \(.published) \(.target)"] | sort == [
            "panel 127.0.0.1 8080 8080",
            "temporal 127.0.0.1 8233 8233",
            "temporal any 7233 7233"]' <<<"$config" >/dev/null || fail "unexpected published ports"
  jq -e '[.services[].image] | sort == ["alpine:3.23", "alpine:3.23",
          "eclipse-temurin:25-jre-noble", "temporalio/temporal:1.10.1"]' <<<"$config" >/dev/null ||
    fail "unexpected images"
else
  echo "NOTICE: Docker Compose is not available, 'docker compose config' checks skipped"
fi

# --- no credential in any file -------------------------------------------------------
for file in "$build" "$helpers" "$compose" "$template"; do
  if grep -Eq '(AKIA|ASIA)[A-Z0-9]{16}|aws_secret_access_key|AWS_(ACCESS_KEY_ID|SECRET_ACCESS_KEY|SESSION_TOKEN)[[:space:]]*[=:]' "$file"; then
    fail "$file holds a credential or a credential setting"
  fi
done

# --- shared helpers ----------------------------------------------------------------------
status=0
output="$(harness_run bash -c "source '$REPO_ROOT/$helpers'; require_tool no-such-tool; echo reached" 2>&1)" || status=$?
[ "$status" -ne 0 ] || fail "require_tool must fail for a missing tool"
[[ "$output" == *"required tool is missing: no-such-tool"* ]] || fail "require_tool must name the tool: $output"
[[ "$output" != *reached* ]] || fail "require_tool must stop the script"

status=0
output="$(harness_run bash -c "source '$REPO_ROOT/$helpers'; require_tool session-manager-plugin" 2>&1)" || status=$?
[ "$status" -ne 0 ] || fail "require_tool must fail without the Session Manager plugin"
[[ "$output" == *session-manager-plugin*README* ]] || fail "the plugin message must point to the README: $output"

harness_run bash -c "source '$REPO_ROOT/$helpers'; require_tool bash" || fail "require_tool rejects a present tool"

status=0
output="$(harness_run bash -c "source '$REPO_ROOT/$helpers'; require_tty; echo reached" </dev/null 2>&1)" || status=$?
[ "$status" -ne 0 ] && [[ "$output" != *reached* ]] || fail "require_tty must stop without a terminal"

harness_fake aws <<'FAKE'
echo "args: $*"
echo "key: ${AWS_ACCESS_KEY_ID:-unset} secret: ${AWS_SECRET_ACCESS_KEY:-unset} token: ${AWS_SESSION_TOKEN:-unset} profile: ${AWS_PROFILE:-unset}"
FAKE
output="$(harness_run env AWS_ACCESS_KEY_ID=placeholder AWS_SECRET_ACCESS_KEY=placeholder \
  AWS_SESSION_TOKEN=placeholder AWS_PROFILE=other \
  bash -c "source '$REPO_ROOT/$helpers'; lab_aws sts get-caller-identity")"
[ "$output" = $'args: --profile lab --region us-east-1 sts get-caller-identity\nkey: unset secret: unset token: unset profile: unset' ] ||
  fail "lab_aws must use only the lab profile: $output"
harness_remove aws

# --- deterministic build ------------------------------------------------------------------
# The build runs isolated, with the download caches of this machine.
for tool in go mvn java zip uname expr; do
  harness_link "$tool"
done
build_env=(env
  "GOPATH=$(go env GOPATH)" "GOCACHE=$(go env GOCACHE)" "GOMODCACHE=$(go env GOMODCACHE)"
  "MAVEN_OPTS=-Dmaven.repo.local=$HOME/.m2/repository")
[ -z "${JAVA_HOME:-}" ] || build_env+=("JAVA_HOME=$JAVA_HOME")

# run_build UMASK: builds and prints the checksums of both artifacts.
run_build() {
  if ! (umask "$1" && harness_run "${build_env[@]}" bash "$REPO_ROOT/$build") >"$HARNESS_TMP/build.log" 2>&1; then
    cat "$HARNESS_TMP/build.log" >&2
    fail "$build failed"
  fi
  sha256sum dist/bundle.tar.gz dist/lambda.zip
}

first="$(run_build 022)"
sleep 2
# A different umask and a later time must not change a byte.
second="$(run_build 077)"
[ "$first" = "$second" ] || fail "two builds differ:"$'\n'"$first"$'\n'"$second"

listing="$(tar -tzf dist/bundle.tar.gz | tr '\n' ' ')"
[ "$listing" = 'bin/ bin/panel bin/retailer compose.yaml supplier.jar ' ] || fail "unexpected bundle content: $listing"
grep -qa 'bootstrap' dist/lambda.zip || fail "dist/lambda.zip must hold the bootstrap binary"
if command -v unzip >/dev/null 2>&1; then
  [ "$(unzip -Z1 dist/lambda.zip)" = bootstrap ] || fail "dist/lambda.zip must hold only bootstrap"
fi
