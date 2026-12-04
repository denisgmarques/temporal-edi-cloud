#!/usr/bin/env bash
# Secret scan of the repository (`make secrets`), to run before every push. It
# runs gitleaks through Docker twice, with the rules of .gitleaks.toml:
#
#   1. content: the files git tracks plus the new files it does not ignore;
#   2. history: the changes of every commit of every ref. Only the changes are
#      read, so the email addresses in commit metadata are not findings.
#
# It exits non-zero on any finding. Matched values are redacted in the output.
set -euo pipefail

IMAGE=zricethezav/gitleaks:v8.30.1

die() {
  echo "error: $*" >&2
  exit 1
}

for tool in git docker; do
  command -v "$tool" >/dev/null 2>&1 || die "required tool is missing: $tool"
done

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"
[ "$(git rev-parse --show-toplevel)" = "$root" ] || die "$root is not the root of a git repository"
[ "$(git rev-parse --is-shallow-repository)" = false ] ||
  die "this is a shallow clone, its history is incomplete; run 'git fetch --unshallow' first"
[ -f .gitleaks.toml ] || die "the configuration .gitleaks.toml is missing"
docker info >/dev/null 2>&1 || die "docker is installed but its daemon does not answer"

work="$(mktemp -d)"
trap 'rm -rf "${work:?}"' EXIT
mkdir "$work/content"

# Copying the file list of git keeps ignored files, such as Terraform state, out
# of the scan. A tracked file that was deleted locally is only in the history.
git ls-files -z --cached --others --exclude-standard >"$work/files"
while IFS= read -r -d '' file; do
  [ -e "$file" ] || [ -L "$file" ] || continue
  mkdir -p "$work/content/$(dirname "./$file")"
  cp -P -- "$file" "$work/content/$file"
done <"$work/files"

# A bare copy holds all refs and no working files, wherever the git data lives.
git clone --quiet --mirror --no-hardlinks -- "$root" "$work/history.git"

cp .gitleaks.toml "$work/gitleaks.toml"

# gitleaks COMMAND PATH [OPTIONS...]: runs the scanner on the temporary directory,
# mounted read-only, without network access.
gitleaks() {
  docker run --rm --network none --user "$(id -u):$(id -g)" \
    --env HOME=/tmp \
    --env GIT_CONFIG_COUNT=1 --env GIT_CONFIG_KEY_0=safe.directory --env 'GIT_CONFIG_VALUE_0=*' \
    --volume "$work:/scan:ro" \
    "$IMAGE" "$@" --config /scan/gitleaks.toml --redact --no-banner --no-color --verbose --exit-code 1
}

failed=()

echo "==> scanning the content"
gitleaks dir /scan/content || failed+=(content)

echo "==> scanning the git history"
if git rev-parse --quiet --verify HEAD >/dev/null || [ -n "$(git for-each-ref --count=1)" ]; then
  # -m also shows what a merge commit itself changed.
  gitleaks git /scan/history.git --log-opts='--all -m' || failed+=(history)
else
  echo "no commit yet, nothing to scan"
fi

if [ "${#failed[@]}" -gt 0 ]; then
  echo "secret scan FAILED: ${failed[*]}" >&2
  exit 1
fi
echo "secret scan passed"
