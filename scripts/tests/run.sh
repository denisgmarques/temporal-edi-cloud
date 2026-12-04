#!/usr/bin/env bash
# Runs every scripts/tests/test_*.sh file and fails if any of them fails.
set -euo pipefail

tests_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

shopt -s nullglob
test_files=("$tests_dir"/test_*.sh)
if [ "${#test_files[@]}" -eq 0 ]; then
  echo "no script tests found in $tests_dir" >&2
  exit 1
fi

failed=()
for test_file in "${test_files[@]}"; do
  name="$(basename "$test_file")"
  echo "--- $name"
  if bash "$test_file"; then
    echo "ok   $name"
  else
    echo "FAIL $name"
    failed+=("$name")
  fi
done

if [ "${#failed[@]}" -gt 0 ]; then
  echo "failed script tests: ${failed[*]}" >&2
  exit 1
fi
