#!/usr/bin/env bash
# Hard shape guard for android/: runs root shape.sh --android and fails on any review crossing
# (>400 prod lines, >800 test lines, >25 non-test files in one directory).
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
out=$(bash "$here/../../../scripts/guard/shape.sh" --android "$@")
printf '%s\n' "$out"
if printf '%s\n' "$out" | grep -qE '^review '; then
  echo "shape (android): FAIL — hard review threshold crossed (zero-tolerance baseline)" >&2
  exit 1
fi
