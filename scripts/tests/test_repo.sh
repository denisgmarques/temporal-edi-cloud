#!/usr/bin/env bash
# Static checks of the repository layout and of the offline test entry point,
# plus a self-test of the isolated harness.
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
cd "$REPO_ROOT"

# --- required paths -----------------------------------------------------------
required_paths=(
  Makefile go.mod go.sum .gitignore README.md
  apps/retailer/main.go
  apps/panel/main.go apps/panel/web/index.html
  apps/lambda/main.go
  apps/supplier/pom.xml
  apps/supplier/src/main/java/lab/supplier/Main.java
  apps/supplier/src/test/java/lab/supplier/SmokeTest.java
  infra/versions.tf infra/.terraform.lock.hcl
  scripts/test.sh scripts/tests/run.sh scripts/tests/lib.sh scripts/tests/test_repo.sh
)
for path in "${required_paths[@]}"; do
  [ -f "$path" ] || fail "required file is missing: $path"
done

# --- .gitignore ---------------------------------------------------------------
ignore_entries=(
  '*.tfstate' '*.tfstate.*' '*.tfvars' '*.tfvars.json'
  '.terraform/' '.cache/' '.phases/' 'dist/' 'target/' '.env'
)
for entry in "${ignore_entries[@]}"; do
  grep -qxF -- "$entry" .gitignore || fail ".gitignore lacks the entry: $entry"
done

# --- panel: one HTML page, no frontend framework ------------------------------
html_count="$(find apps/panel -type f -iname '*.html' | wc -l)"
[ "$html_count" -eq 1 ] || fail "apps/panel must hold exactly one HTML file, found $html_count"

package_json="$(find . \( -name .git -o -name .cache \) -prune -o -name package.json -print)"
[ -z "$package_json" ] || fail "no package.json is allowed, found: $package_json"

# --- Makefile targets ---------------------------------------------------------
for target in test build up panel destroy check secrets; do
  recipe="$(sed -n "/^$target:/{n;p;}" Makefile)"
  [ "$recipe" = $'\t'"bash scripts/$target.sh" ] ||
    fail "Makefile target '$target' must delegate to scripts/$target.sh"
done

# --- toolchain versions -------------------------------------------------------
grep -qxF 'module temporal-edi-cloud' go.mod || fail "unexpected Go module name"
grep -qxF 'go 1.26.0' go.mod || fail "go.mod must declare go 1.26.0"
grep -qxF 'toolchain go1.26.11' go.mod || fail "go.mod must declare toolchain go1.26.11"
grep -qF '<maven.compiler.release>25</maven.compiler.release>' apps/supplier/pom.xml ||
  fail "the supplier pom must target release 25"

# --- offline test entry point -------------------------------------------------
test_script_lines=(
  'export AWS_CONFIG_FILE=/dev/null'
  'export AWS_SHARED_CREDENTIALS_FILE=/dev/null'
  'export AWS_EC2_METADATA_DISABLED=true'
  'go vet ./...'
  'go test ./...'
  'mvn -B -q -f apps/supplier/pom.xml verify'
  'export TF_DATA_DIR="$root/.cache/terraform"'
  'terraform -chdir=infra init -backend=false -input=false'
  'terraform -chdir=infra validate'
  'terraform fmt -check -recursive infra'
  'bash scripts/tests/run.sh'
)
for line in "${test_script_lines[@]}"; do
  grep -qxF -- "$line" scripts/test.sh || fail "scripts/test.sh lacks the line: $line"
done
for variable in AWS_PROFILE AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AWS_SESSION_TOKEN \
  AWS_WEB_IDENTITY_TOKEN_FILE AWS_CONTAINER_CREDENTIALS_RELATIVE_URI \
  AWS_CONTAINER_CREDENTIALS_FULL_URI; do
  grep -Eq "^unset .*\b$variable\b" scripts/test.sh || fail "scripts/test.sh must unset $variable"
done

# --- no test or build script runs Terraform against real infrastructure -------
forbidden_call='terraform([[:space:]]+-[^[:space:]]+)*[[:space:]]+(plan|apply|destroy)'

# Succeeds when the file invokes a forbidden command outside of comments.
invokes_forbidden() {
  sed -e ':join' -e '/\\$/{N;s/\\\n/ /;b join' -e '}' "$1" |
    grep -Ev '^[[:space:]]*#' |
    grep -E "$forbidden_call" >/dev/null
}

scanned=(Makefile scripts/test.sh scripts/tests/*.sh)
[ ! -f scripts/build.sh ] || scanned+=(scripts/build.sh)
for file in "${scanned[@]}"; do
  if invokes_forbidden "$file"; then
    fail "$file invokes a forbidden Terraform command"
  fi
done

# --- harness self-test --------------------------------------------------------
harness_init

# The detector above must catch a real invocation, also when split over lines.
verb=apply
printf 'terraform -chdir=infra \\\n  %s\n' "$verb" >"$HARNESS_TMP/sample.sh"
invokes_forbidden "$HARNESS_TMP/sample.sh" || fail "the forbidden command detector is broken"

for tool in aws terraform; do
  if harness_run bash -c "command -v $tool" >/dev/null; then
    fail "$tool must not be reachable in a fresh harness"
  fi
done

inherited="$(AWS_ACCESS_KEY_ID=placeholder harness_run bash -c 'echo "${AWS_ACCESS_KEY_ID:-unset}"')"
[ "$inherited" = unset ] || fail "the harness leaks the caller environment"
[ "$(harness_run bash -c 'echo "$HOME"')" = "$HARNESS_HOME" ] || fail "the harness HOME is not temporary"

harness_fake aws <<'FAKE'
echo "fake aws $*"
FAKE
[ "$(harness_run aws sts)" = "fake aws sts" ] || fail "the fake aws was not used"

# Linking a real forbidden tool must abort.
if (harness_link terraform) 2>/dev/null; then
  fail "the harness allowed linking terraform"
fi

# A symlink slipped into the harness PATH must abort the run.
ln -s "$(type -P true)" "$HARNESS_BIN/terraform"
status=0
(harness_run bash -c true) 2>/dev/null || status=$?
[ "$status" -eq 99 ] || fail "the harness did not abort on a non-fake terraform (status $status)"
harness_remove terraform
