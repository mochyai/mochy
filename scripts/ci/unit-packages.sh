#!/usr/bin/env bash
# Partition non-archtest Go packages for `make verify-unit` into balanced CI
# shards (or emit all non-archtest packages when shard is empty or "all"),
# ordering heavy packages first in staggered LPT priority order.
# Completeness and disjointness across shards 1..3 are enforced by
# TestUnitShardsPartitionAllPackages in internal/archtest.
set -euo pipefail

shard="${1:-all}"
if [ -z "$shard" ]; then
  shard="all"
fi

case "$shard" in
  all|1|2|3) ;;
  *)
    echo "unit-packages: unknown shard '$shard' (want all, 1, 2, or 3)" >&2
    exit 2
    ;;
esac

# Heavy packages started first in staggered LPT order so long-running suites
# saturate all slots early without trailing on a single core at the end.
early_pkgs=(
  github.com/mochyai/mochy/internal/run/app
  github.com/mochyai/mochy/internal/host/wire
  github.com/mochyai/mochy/internal/run/app/loop
  github.com/mochyai/mochy/internal/machine/ws
  github.com/mochyai/mochy/internal/host/wiretest
  github.com/mochyai/mochy/internal/tools/app
  github.com/mochyai/mochy/cmd/server
  github.com/mochyai/mochy/internal/execenv/docker
  github.com/mochyai/mochy/internal/work/data
  github.com/mochyai/mochy/internal/blob/s3
  github.com/mochyai/mochy/internal/memory/data
  github.com/mochyai/mochy/internal/model/app
  github.com/mochyai/mochy/internal/execution/data
  github.com/mochyai/mochy/cmd/desktop
  github.com/mochyai/mochy/internal/files/app
  github.com/mochyai/mochy/internal/store/sqlite
  github.com/mochyai/mochy/internal/store/storetest/matrix
)

shard1_re='^github\.com/mochyai/mochy/internal/(run|execution|work|tools|memory)(/|$)'
shard2_re='^github\.com/mochyai/mochy/(cmd|internal/host|internal/machine|internal/execenv)(/|$)'

matches_shard() {
  local pkg="$1"
  case "$shard" in
    all) return 0 ;;
    1) [[ "$pkg" =~ $shard1_re ]] ;;
    2) [[ "$pkg" =~ $shard2_re ]] ;;
    3) ! [[ "$pkg" =~ $shard1_re ]] && ! [[ "$pkg" =~ $shard2_re ]] ;;
  esac
}

is_early() {
  local pkg="$1"
  local e
  for e in "${early_pkgs[@]}"; do
    if [ "$pkg" = "$e" ]; then
      return 0
    fi
  done
  return 1
}

all_pkgs=()
while IFS= read -r pkg; do
  [ -n "$pkg" ] && all_pkgs+=("$pkg")
done < <(go list -f '{{if ne .ImportPath "github.com/mochyai/mochy/internal/archtest"}}{{.ImportPath}}{{end}}' ./...)

selected=()
for e in "${early_pkgs[@]}"; do
  if matches_shard "$e"; then
    for pkg in "${all_pkgs[@]}"; do
      if [ "$pkg" = "$e" ]; then
        selected+=("$pkg")
        break
      fi
    done
  fi
done

for pkg in "${all_pkgs[@]}"; do
  if matches_shard "$pkg" && ! is_early "$pkg"; then
    selected+=("$pkg")
  fi
done

if [ "${#selected[@]}" -eq 0 ]; then
  echo "unit-packages: shard '$shard' matched zero packages" >&2
  exit 1
fi

printf '%s\n' "${selected[@]}"
