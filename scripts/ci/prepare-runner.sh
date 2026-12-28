#!/usr/bin/env bash
# Prepare a Linux backend test runner by overlapping PostgreSQL startup,
# container image pre-pulls, and pinned ripgrep installation with buffered logs
# and fail-closed PID wait checks.
set -euo pipefail

start_pg_flag=0
install_rg_flag=0
install_gtk_flag=0
pull_images=()

while [ "$#" -gt 0 ]; do
  case "$1" in
    --pg)
      start_pg_flag=1
      shift
      ;;
    --rg)
      install_rg_flag=1
      shift
      ;;
    --gtk)
      install_gtk_flag=1
      shift
      ;;
    --pull)
      if [ "$#" -lt 2 ] || [ -z "$2" ]; then
        echo "prepare-runner: --pull requires an image name" >&2
        exit 2
      fi
      pull_images+=("$2")
      shift 2
      ;;
    *)
      echo "prepare-runner: unknown option: $1" >&2
      exit 2
      ;;
  esac
done

if [ "$start_pg_flag" -eq 0 ] && [ "$install_rg_flag" -eq 0 ] && [ "$install_gtk_flag" -eq 0 ] && [ "${#pull_images[@]}" -eq 0 ]; then
  echo "prepare-runner: specify at least one of --pg, --rg, --gtk, or --pull IMAGE" >&2
  exit 2
fi

if [ "$install_rg_flag" -eq 1 ]; then
  : "${RG_VERSION:?RG_VERSION must be set with --rg}"
  : "${RG_SHA256:?RG_SHA256 must be set with --rg}"
fi

logdir=$(mktemp -d)
trap 'rm -rf "$logdir"' EXIT

pull_image() {
  local img="$1"
  for _ in 1 2 3; do
    if docker pull "$img"; then
      return 0
    fi
    sleep 10
  done
  return 1
}

start_pg() {
  pull_image "postgres:17"
  docker run -d --name mochy-test-pg -p 127.0.0.1:5432:5432 --tmpfs /var/lib/postgresql/data \
    -e POSTGRES_USER=test -e POSTGRES_PASSWORD=test -e POSTGRES_DB=mochy \
    postgres:17 -c fsync=off -c max_connections=300
  for _ in $(seq 60); do
    docker exec mochy-test-pg pg_isready -U test -d mochy -h 127.0.0.1 && return 0
    sleep 1
  done
  docker logs mochy-test-pg || true
  return 1
}

install_rg() {
  local tmp="$logdir/rg"
  mkdir -p "$tmp"
  curl -fsSLo "$tmp/rg.tgz" \
    "https://github.com/BurntSushi/ripgrep/releases/download/${RG_VERSION}/ripgrep-${RG_VERSION}-x86_64-unknown-linux-musl.tar.gz"
  echo "${RG_SHA256}  $tmp/rg.tgz" | sha256sum -c -
  tar -xzf "$tmp/rg.tgz" -C "$tmp"
  sudo install "$tmp/ripgrep-${RG_VERSION}-x86_64-unknown-linux-musl/rg" /usr/local/bin/rg
}

install_gtk() {
  if pkg-config --exists gtk4 webkitgtk-6.0 2>/dev/null; then
    echo "gtk4 and webkitgtk-6.0 headers already installed"
    return 0
  fi
  sudo apt-get update
  sudo apt-get install -y --no-install-recommends libgtk-4-dev libwebkitgtk-6.0-dev
}

names=()
pids=()
run_bg() {
  local name="$1"
  shift
  local idx="${#names[@]}"
  names+=("$name")
  ( "$@" ) >"$logdir/$idx.log" 2>&1 &
  pids+=("$!")
}

if [ "$start_pg_flag" -eq 1 ]; then
  run_bg "start postgres:17" start_pg
fi
if [ "${#pull_images[@]}" -gt 0 ]; then
  for img in "${pull_images[@]}"; do
    run_bg "pull ${img}" pull_image "$img"
  done
fi
if [ "$install_rg_flag" -eq 1 ]; then
  run_bg "install ripgrep ${RG_VERSION}" install_rg
fi
if [ "$install_gtk_flag" -eq 1 ]; then
  run_bg "install gtk4/webkitgtk headers" install_gtk
fi

failed=0
for i in "${!pids[@]}"; do
  status=0
  wait "${pids[$i]}" || status=$?
  echo "::group::${names[$i]} (exit ${status})"
  cat "$logdir/$i.log"
  echo "::endgroup::"
  if [ "$status" -ne 0 ]; then
    echo "::error::${names[$i]} failed with exit code ${status}"
    failed=1
  fi
done

exit "$failed"
