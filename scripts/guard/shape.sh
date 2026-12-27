#!/usr/bin/env bash
# Report every review threshold crossing. Use --all to expand early notices too.
# Measurement failures still fail the guard.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
script=scripts/guard/shape.sh
if [[ "${1:-}" =~ ^--([a-z0-9][a-z0-9._-]*)$ ]] && [ -f "$here/../../${BASH_REMATCH[1]}/scripts/guard/shape.conf" ]; then
  sub="${BASH_REMATCH[1]}"
  script="$sub/$script"
  here="$here/../../$sub/scripts/guard"
  shift
fi
# shellcheck source=/dev/null
. "$here/shape.conf"
cd "$here/${SHAPE_ROOT:?}"
: "${SHAPE_TEST:?}"

for value in "$FILE_SOFT" "$FILE_REVIEW" "$TEST_REVIEW" "$DIR_WARN" "$DIR_REVIEW"; do
  [[ $value =~ ^[1-9][0-9]*$ ]] || { echo "shape: invalid threshold in $here/shape.conf" >&2; exit 1; }
done

# Keep git and the counters fail-closed, including a missing tracked file.
files=$(git -c core.quotePath=false ls-files -- .)
files=$(printf '%s\n' "$files" | grep -E "$SHAPE_INCLUDE" | grep -Ev "$SHAPE_EXCLUDE") || {
  echo "shape: no files matched or invalid filter" >&2
  exit 1
}
counts=$(printf '%s\n' "$files" | tr '\n' '\0' | xargs -0 wc -l)
# The PR checkout is a merge commit. Its first parent is the target branch.
base=HEAD
if [ -n "${GITHUB_ACTIONS:-}" ]; then base=HEAD^; fi
changed=
if git rev-parse --verify -q "$base" >/dev/null; then
  changed=$(git -c core.quotePath=false diff --relative --name-only "$base" -- .)
fi
export SHAPE_TEST changed
printf '%s\n' "$counts" | awk -v mode="${1:-}" -v script="$script" \
  -v soft="$FILE_SOFT" -v review="$FILE_REVIEW" -v test_review="$TEST_REVIEW" \
  -v dir_warn="$DIR_WARN" -v dir_review="$DIR_REVIEW" '
  BEGIN {
    count = split(ENVIRON["changed"], paths, "\n")
    for (i = 1; i <= count; i++) {
      touched[paths[i]] = 1
      touched[parent(paths[i])] = 1
    }
  }
  function parent(path) {
    sub(/[^\/]+$/, "", path)
    return path == "" ? "./" : path
  }
  function report(path, n, unit, early, threshold, mark) {
    mark = (path in touched) ? " [changed]" : ""
    if (n > threshold) {
      printf "review %s: %d %s, reference %d%s\n", path, n, unit, threshold, mark
      reviews++
    } else if (n > early) {
      if (mark || !notes || mode == "--all") printf "note %s: %d %s, reference %d%s\n", path, n, unit, early, mark
      else hidden++
      notes++
    }
  }
  {
    n = $1 + 0
    sub(/^[[:space:]]*[0-9]+[[:space:]]+/, "")
    if ($0 == "total") next
    if ($0 ~ ENVIRON["SHAPE_TEST"]) {
      report($0, n, "lines", test_review, test_review)
    } else {
      report($0, n, "lines", soft, review)
      dirs[parent($0)]++
    }
  }
  END {
    for (d in dirs) report(d, dirs[d], "files", dir_warn, dir_review)
    if (hidden) printf "shape: %d more early notices. From repo root: %s --all\n", hidden, script
    if (reviews || notes)
      print "【必须检查项目卫生】一起审视新旧代码的职责、重复和结构。收益明确就当次优化，禁止为凑数牺牲可读性。见 AGENTS.md。"
    else print "shape: ok"
  }
'
