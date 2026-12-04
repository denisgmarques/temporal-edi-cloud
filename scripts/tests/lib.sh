#!/usr/bin/env bash
# Isolated harness for script tests. Source it, do not execute it.
#
# A script under test runs with an empty environment, a temporary HOME and a PATH
# that holds only symlinks to basic tools plus fakes written by the test. The real
# `aws` and `terraform` binaries are therefore not reachable through PATH.
#
# Usage:
#   source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
#   harness_init
#   harness_fake aws <<'FAKE'
#   echo "fake aws $*"
#   FAKE
#   harness_run bash "$REPO_ROOT/scripts/some.sh"

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

# Tools that must never be linked into the harness: they can only be faked.
HARNESS_FORBIDDEN=(aws terraform)

# Basic tools linked into the harness PATH when the machine has them.
HARNESS_BASIC_TOOLS=(
  bash sh env cat grep sed awk cut tr sort uniq head tail wc tee diff
  mkdir mktemp rm rmdir cp mv ln ls find xargs chmod touch stat
  dirname basename readlink realpath date sleep seq sha256sum tar gzip
)

HARNESS_MARKER="# harness-fake"

fail() {
  echo "assertion failed: $*" >&2
  exit 1
}

harness_abort() {
  echo "harness abort: $*" >&2
  exit 99
}

harness_is_forbidden() {
  local forbidden
  for forbidden in "${HARNESS_FORBIDDEN[@]}"; do
    [ "$1" = "$forbidden" ] && return 0
  done
  return 1
}

# Creates the temporary HOME and PATH directories. They are removed on exit.
harness_init() {
  HARNESS_DIR="$(mktemp -d)" || harness_abort "cannot create a temporary directory"
  HARNESS_BIN="$HARNESS_DIR/bin"
  HARNESS_HOME="$HARNESS_DIR/home"
  HARNESS_TMP="$HARNESS_DIR/tmp"
  mkdir -p "$HARNESS_BIN" "$HARNESS_HOME" "$HARNESS_TMP"
  trap 'rm -rf "${HARNESS_DIR:?}"' EXIT

  local tool
  for tool in "${HARNESS_BASIC_TOOLS[@]}"; do
    if type -P "$tool" >/dev/null; then
      harness_link "$tool"
    fi
  done
  harness_assert_isolated
}

# harness_link NAME: makes one more real tool available inside the harness.
harness_link() {
  local name="$1" target
  if harness_is_forbidden "$name"; then
    harness_abort "the real '$name' must never be linked into the harness"
  fi
  target="$(type -P "$name")" || harness_abort "tool '$name' not found on this machine"
  ln -sf "$(realpath -s "$target")" "${HARNESS_BIN:?}/$name"
}

# harness_fake NAME: creates a fake tool whose bash body is read from stdin.
harness_fake() {
  local fake="${HARNESS_BIN:?}/${1:?}"
  # Remove first: writing through an existing symlink would overwrite the real tool.
  rm -f "${fake:?}"
  {
    echo '#!/usr/bin/env bash'
    echo "$HARNESS_MARKER"
    cat
  } >"$fake"
  chmod +x "$fake"
}

# harness_remove NAME: hides a tool, to simulate a machine that lacks it.
harness_remove() {
  rm -f "${HARNESS_BIN:?}/${1:?}"
}

# Runs a command inside the empty environment, without the safety check.
harness_env() {
  env -i \
    HOME="${HARNESS_HOME:?}" \
    TMPDIR="${HARNESS_TMP:?}" \
    PATH="${HARNESS_BIN:?}" \
    AWS_CONFIG_FILE=/dev/null \
    AWS_SHARED_CREDENTIALS_FILE=/dev/null \
    AWS_EC2_METADATA_DISABLED=true \
    "$@"
}

# Aborts unless `aws` and `terraform` resolve to a fake or to nothing.
harness_assert_isolated() {
  local name resolved
  for name in "${HARNESS_FORBIDDEN[@]}"; do
    resolved="$(harness_env "${HARNESS_BIN:?}/bash" -c 'command -v "$1"' _ "$name" || true)"
    [ -z "$resolved" ] && continue
    if [ "$resolved" != "$HARNESS_BIN/$name" ] || [ -L "$resolved" ] ||
      ! grep -qxF "$HARNESS_MARKER" "$resolved"; then
      harness_abort "'$name' resolves to '$resolved', which is not a fake"
    fi
  done
}

# harness_run COMMAND [ARGS...]: runs a command isolated from the real machine.
# Extra variables can be passed as `harness_run env NAME=value command`.
harness_run() {
  [ -n "${HARNESS_DIR:-}" ] || harness_abort "call harness_init first"
  harness_assert_isolated
  harness_env "$@"
}
