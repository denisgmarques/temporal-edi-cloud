#!/usr/bin/env bash
# Checks of the secret scan. Every fake finding is assembled at run time from
# fragments, so that none is ever stored in a tracked file.
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
cd "$REPO_ROOT"

script=scripts/secrets.sh
config=.gitleaks.toml

# --- static checks -----------------------------------------------------------------
bash -n "$script" || fail "$script has a syntax error"
grep -qxF 'IMAGE=zricethezav/gitleaks:v8.30.1' "$script" || fail "$script must pin gitleaks v8.30.1"
grep -qF 'git ls-files -z --cached --others --exclude-standard' "$script" ||
  fail "$script must scan the tracked and unignored files"
grep -qF -- "--log-opts='--all -m'" "$script" || fail "$script must scan the history of all refs"
grep -qF -- '--redact' "$script" || fail "$script must redact the matched values"
grep -qF -- '--exit-code 1' "$script" || fail "$script must fail on a finding"
grep -qF 'die "required tool is missing: $tool"' "$script" || fail "$script must name a missing tool"
if grep -Eq 'set[[:space:]]+-[a-wyz]*x' "$script"; then
  fail "$script enables shell tracing"
fi
grep -qxF 'useDefault = true' "$config" || fail "$config must extend the default rules"
for rule in email-address aws-account-id-in-arn aws-account-id-labeled aws-access-key-id; do
  grep -qxF "id = \"$rule\"" "$config" || fail "$config lacks the rule $rule"
done

harness_init

# --- missing tools are named ----------------------------------------------------------
# missing TOOL: the script, in a harness that lacks the tool, names it and fails.
expect_missing() {
  local status=0 output
  output="$(harness_run bash "$REPO_ROOT/$script" 2>&1)" || status=$?
  [ "$status" -ne 0 ] || fail "$script must fail without $1"
  [[ "$output" == *"required tool is missing: $1"* ]] || fail "$script must name $1: $output"
}
expect_missing git
harness_link git
expect_missing docker

if ! command -v docker >/dev/null 2>&1 || ! docker info >/dev/null 2>&1; then
  echo "NOTICE: Docker is not available, the secret scans were skipped"
  exit 0
fi

# --- scans of temporary repositories ---------------------------------------------------
# The configuration of this machine (signing, hooks, ignores) must not interfere.
export GIT_CONFIG_GLOBAL=/dev/null
export GIT_CONFIG_SYSTEM=/dev/null

at='@'
author_email="author${at}lab-mail.net"
email="jane.roe${at}lab-mail.net"
account="$(printf '%s%s' 481516 234200)"
random="$(tr -dc 'A-Z2-7' </dev/urandom | head -c 16 || true)"
access_key="$(printf '%s%s' AK IA)$random"

# new_repo NAME: a repository holding the scan and one clean commit.
new_repo() {
  repo="$HARNESS_TMP/$1"
  mkdir -p "$repo/scripts"
  cp "$script" "$repo/scripts/"
  cp "$config" "$repo/"
  echo 'ignored.txt' >"$repo/.gitignore"
  echo 'nothing to see here' >"$repo/readme.txt"
  git -C "$repo" init -q -b main
  commit "initial commit"
}

commit() {
  git -C "$repo" add -A
  git -C "$repo" -c user.name=Author -c "user.email=$author_email" commit -q -m "$1"
}

# scan: runs the scan of the current temporary repository.
scan() {
  scan_status=0
  scan_output="$(bash "$repo/scripts/secrets.sh" 2>&1)" || scan_status=$?
}

expect_clean() {
  scan
  [ "$scan_status" -eq 0 ] || fail "$1: the scan should pass:"$'\n'"$scan_output"
}

# expect_finding CASE PART RULE VALUE: the scan fails in PART because of RULE and
# does not print the value.
expect_finding() {
  scan
  [ "$scan_status" -ne 0 ] || fail "$1: the scan should fail:"$'\n'"$scan_output"
  grep -Eq "^secret scan FAILED: .*$2" <<<"$scan_output" || fail "$1: expected a finding in the $2:"$'\n'"$scan_output"
  grep -Eq "^RuleID:[[:space:]]+$3\$" <<<"$scan_output" || fail "$1: expected the rule $3:"$'\n'"$scan_output"
  [[ "$scan_output" != *"$4"* ]] || fail "$1: the scan printed the value"
}

# A clean repository passes, although its commit metadata holds email addresses:
# the author, the committer and a trailer of a commit message.
new_repo clean
echo 'more text' >>"$repo/readme.txt"
commit "more text"$'\n\n'"Signed-off-by: Author <$author_email>"
expect_clean "clean repository"

# Ignored files are not part of the content.
echo "contact: $email" >"$repo/ignored.txt"
expect_clean "ignored file"

# Each rule, in a new file that is not committed yet.
new_repo content
echo "contact: $email" >"$repo/notes.txt"
expect_finding "email address" content email-address "$email"
echo "role = arn:aws:iam::$account:role/example" >"$repo/notes.txt"
expect_finding "account id in an ARN" content aws-account-id-in-arn "$account"
echo "AWS account id: $account" >"$repo/notes.txt"
expect_finding "labeled account id" content aws-account-id-labeled "$account"
echo "{\"accountId\": \"$account\"}" >"$repo/notes.txt"
expect_finding "account id in JSON" content aws-account-id-labeled "$account"
echo "key $access_key" >"$repo/notes.txt"
expect_finding "access key id" content aws-access-key-id "$access_key"

# A finding that was committed and then removed stays in the history.
new_repo history
echo "contact: $email" >"$repo/notes.txt"
commit "add notes"
rm "$repo/notes.txt"
commit "remove notes"
expect_finding "removed file" history email-address "$email"
if grep -Eq '^secret scan FAILED: .*content' <<<"$scan_output"; then
  fail "removed file: the content is clean"
fi

# Other branches are part of the history too.
new_repo branch
git -C "$repo" checkout -q -b side
echo "key $access_key" >"$repo/notes.txt"
commit "add a key"
git -C "$repo" checkout -q main
expect_finding "other branch" history aws-access-key-id "$access_key"

# --- this repository ----------------------------------------------------------------------
repo="$REPO_ROOT"
expect_clean "this repository"
