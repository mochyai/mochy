#!/bin/sh
# Detect effective logical CPU cores for adaptive test concurrency.
# Respects GOMAXPROCS when explicitly set, and clamps host CPU count to Linux
# cgroup v2/v1 CPU quotas so containers on large hosts (e.g. 4c on a 64c node)
# never oversubscribe.
set -eu

is_pos_int() {
  case "${1:-}" in
    ''|0|*[!0-9]*) return 1 ;;
    *) return 0 ;;
  esac
}

if is_pos_int "${GOMAXPROCS:-}"; then
  printf '%s\n' "$GOMAXPROCS"
  exit 0
fi

host=""
for probe in \
  "getconf _NPROCESSORS_ONLN" \
  "nproc" \
  "sysctl -n hw.logicalcpu"
do
  if out=$(sh -c "$probe" 2>/dev/null) && is_pos_int "$out"; then
    host="$out"
    break
  fi
done

if [ -z "$host" ] && is_pos_int "${NUMBER_OF_PROCESSORS:-}"; then
  host="$NUMBER_OF_PROCESSORS"
fi
if [ -z "$host" ]; then
  host=4
fi

cgroup_root="${CGROUP_ROOT:-/sys/fs/cgroup}"
cg=""

if [ -r "$cgroup_root/cpu.max" ]; then
  read -r quota period _ < "$cgroup_root/cpu.max" || true
  if [ "${quota:-}" != "max" ] && is_pos_int "${quota:-}" && is_pos_int "${period:-}"; then
    cg=$(( (quota + period - 1) / period ))
  fi
elif [ -r "$cgroup_root/cpu/cpu.cfs_quota_us" ] && [ -r "$cgroup_root/cpu/cpu.cfs_period_us" ]; then
  read -r quota _ < "$cgroup_root/cpu/cpu.cfs_quota_us" || true
  read -r period _ < "$cgroup_root/cpu/cpu.cfs_period_us" || true
  if is_pos_int "${quota:-}" && is_pos_int "${period:-}"; then
    cg=$(( (quota + period - 1) / period ))
  fi
fi

cores="$host"
if is_pos_int "$cg"; then
  if [ "$cg" -lt 1 ]; then
    cg=1
  fi
  if [ "$cg" -lt "$cores" ]; then
    cores="$cg"
  fi
fi

printf '%s\n' "$cores"
