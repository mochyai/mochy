#!/usr/bin/env bash
# Configure Linux host firewall DROP rules for Mochy's managed Docker sandbox
# bridge (br-mochy-sb) using either native nftables or atomic iptables-restore.
#
# Usage:
#   sudo scripts/sandbox/setup-firewall.sh [--iface br-mochy-sb] [--backend auto|iptables|nftables] [--blocked-cidrs "cidr1,cidr2"] [--remove]
#
# Every blocked destination uses DROP (never REJECT) so VerifyIsolation can
# distinguish active firewall enforcement (ETIMEDOUT) from an unfiltered port
# returning TCP RST (ECONNREFUSED).
set -euo pipefail

BRIDGE_IFACE="${MOCHY_BRIDGE_IFACE:-br-mochy-sb}"
BLOCKED_CIDRS="${MOCHY_BLOCKED_CIDRS:-}"
BACKEND="auto"
REMOVE=0

while [ "$#" -gt 0 ]; do
  case "$1" in
    --iface)
      [ "$#" -ge 2 ] || { echo "setup-firewall: --iface requires a value" >&2; exit 2; }
      BRIDGE_IFACE="$2"
      shift 2
      ;;
    --backend)
      [ "$#" -ge 2 ] || { echo "setup-firewall: --backend requires a value" >&2; exit 2; }
      BACKEND="$2"
      shift 2
      ;;
    --blocked-cidrs)
      [ "$#" -ge 2 ] || { echo "setup-firewall: --blocked-cidrs requires a value" >&2; exit 2; }
      BLOCKED_CIDRS="$2"
      shift 2
      ;;
    --remove)
      REMOVE=1
      shift
      ;;
    *)
      echo "setup-firewall: unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

validate_iface() {
  local iface="$1"
  if [[ ! "$iface" =~ ^[a-zA-Z0-9._-]{1,15}$ ]]; then
    echo "setup-firewall: invalid bridge interface name: $iface" >&2
    exit 2
  fi
}

validate_ipv4_cidr() {
  local cidr="$1"
  local ip prefix o1 o2 o3 o4
  if [[ ! "$cidr" =~ ^([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})(/([0-9]{1,2}))?$ ]]; then
    echo "setup-firewall: invalid IPv4 CIDR: $cidr" >&2
    exit 2
  fi
  o1="${BASH_REMATCH[1]}"
  o2="${BASH_REMATCH[2]}"
  o3="${BASH_REMATCH[3]}"
  o4="${BASH_REMATCH[4]}"
  prefix="${BASH_REMATCH[6]:-32}"
  for octet in "$o1" "$o2" "$o3" "$o4"; do
    if [ $((10#$octet)) -gt 255 ]; then
      echo "setup-firewall: invalid IPv4 octet in CIDR: $cidr" >&2
      exit 2
    fi
  done
  if [ $((10#$prefix)) -gt 32 ]; then
    echo "setup-firewall: invalid IPv4 prefix length in CIDR: $cidr" >&2
    exit 2
  fi
}

validate_iface "$BRIDGE_IFACE"

PRIVATE_CIDRS=(
  "0.0.0.0/8"
  "10.0.0.0/8"
  "172.16.0.0/12"
  "192.168.0.0/16"
  "100.64.0.0/10"
  "127.0.0.0/8"
  "169.254.0.0/16"
  "224.0.0.0/4"
  "240.0.0.0/4"
)

if [ -n "$BLOCKED_CIDRS" ]; then
  IFS=',' read -r -a EXTRA_CIDRS <<< "$BLOCKED_CIDRS"
  for cidr in "${EXTRA_CIDRS[@]}"; do
    trimmed="${cidr//[[:space:]]/}"
    if [ -n "$trimmed" ]; then
      validate_ipv4_cidr "$trimmed"
      PRIVATE_CIDRS+=("$trimmed")
    fi
  done
fi

for cidr in "${PRIVATE_CIDRS[@]}"; do
  validate_ipv4_cidr "$cidr"
done

remove_iptables() {
  if command -v iptables >/dev/null 2>&1; then
    iptables -D DOCKER-USER -i "$BRIDGE_IFACE" -j MOCHY-SANDBOX-FWD 2>/dev/null || true
    iptables -D INPUT -i "$BRIDGE_IFACE" -j MOCHY-SANDBOX-IN 2>/dev/null || true
    iptables -F MOCHY-SANDBOX-FWD 2>/dev/null || true
    iptables -X MOCHY-SANDBOX-FWD 2>/dev/null || true
    iptables -F MOCHY-SANDBOX-IN 2>/dev/null || true
    iptables -X MOCHY-SANDBOX-IN 2>/dev/null || true
  fi
  if command -v ip6tables >/dev/null 2>&1; then
    ip6tables -D DOCKER-USER -i "$BRIDGE_IFACE" -j MOCHY-SANDBOX-FWD6 2>/dev/null || true
    ip6tables -D INPUT -i "$BRIDGE_IFACE" -j MOCHY-SANDBOX-IN6 2>/dev/null || true
    ip6tables -D DOCKER-USER -i "$BRIDGE_IFACE" -j DROP 2>/dev/null || true
    ip6tables -D INPUT -i "$BRIDGE_IFACE" -j DROP 2>/dev/null || true
    ip6tables -F MOCHY-SANDBOX-FWD6 2>/dev/null || true
    ip6tables -X MOCHY-SANDBOX-FWD6 2>/dev/null || true
    ip6tables -F MOCHY-SANDBOX-IN6 2>/dev/null || true
    ip6tables -X MOCHY-SANDBOX-IN6 2>/dev/null || true
  fi
}

apply_iptables() {
  if ! command -v iptables >/dev/null 2>&1 || ! command -v iptables-restore >/dev/null 2>&1; then
    echo "setup-firewall: iptables and iptables-restore are required" >&2
    return 1
  fi

  iptables -N DOCKER-USER 2>/dev/null || true

  # Atomically replace Mochy's chains in one netfilter transaction so there is
  # never a fail-open window between flush and rule insertion.
  {
    echo "*filter"
    echo ":MOCHY-SANDBOX-IN - [0:0]"
    echo ":MOCHY-SANDBOX-FWD - [0:0]"
    echo "-F MOCHY-SANDBOX-IN"
    echo "-F MOCHY-SANDBOX-FWD"
    echo "-A MOCHY-SANDBOX-IN -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT"
    echo "-A MOCHY-SANDBOX-IN -j DROP"
    echo "-A MOCHY-SANDBOX-FWD -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT"
    for cidr in "${PRIVATE_CIDRS[@]}"; do
      echo "-A MOCHY-SANDBOX-FWD -d ${cidr} -j DROP"
    done
    echo "-A MOCHY-SANDBOX-FWD -j RETURN"
    echo "COMMIT"
  } | iptables-restore --noflush

  iptables -C INPUT -i "$BRIDGE_IFACE" -j MOCHY-SANDBOX-IN 2>/dev/null || \
    iptables -I INPUT 1 -i "$BRIDGE_IFACE" -j MOCHY-SANDBOX-IN
  iptables -C DOCKER-USER -i "$BRIDGE_IFACE" -j MOCHY-SANDBOX-FWD 2>/dev/null || \
    iptables -I DOCKER-USER 1 -i "$BRIDGE_IFACE" -j MOCHY-SANDBOX-FWD

  if command -v ip6tables >/dev/null 2>&1 && command -v ip6tables-restore >/dev/null 2>&1; then
    ip6tables -N DOCKER-USER 2>/dev/null || true
    {
      echo "*filter"
      echo ":MOCHY-SANDBOX-IN6 - [0:0]"
      echo ":MOCHY-SANDBOX-FWD6 - [0:0]"
      echo "-F MOCHY-SANDBOX-IN6"
      echo "-F MOCHY-SANDBOX-FWD6"
      echo "-A MOCHY-SANDBOX-IN6 -j DROP"
      echo "-A MOCHY-SANDBOX-FWD6 -j DROP"
      echo "COMMIT"
    } | ip6tables-restore --noflush

    ip6tables -C INPUT -i "$BRIDGE_IFACE" -j MOCHY-SANDBOX-IN6 2>/dev/null || \
      ip6tables -I INPUT 1 -i "$BRIDGE_IFACE" -j MOCHY-SANDBOX-IN6
    ip6tables -C DOCKER-USER -i "$BRIDGE_IFACE" -j MOCHY-SANDBOX-FWD6 2>/dev/null || \
      ip6tables -I DOCKER-USER 1 -i "$BRIDGE_IFACE" -j MOCHY-SANDBOX-FWD6
  fi
}

remove_nftables() {
  if command -v nft >/dev/null 2>&1; then
    nft delete table inet mochy_sandbox 2>/dev/null || true
  fi
}

apply_nftables() {
  if ! command -v nft >/dev/null 2>&1; then
    echo "setup-firewall: nft not found" >&2
    return 1
  fi
  validate_iface "$BRIDGE_IFACE"
  local cidr_list=""
  for cidr in "${PRIVATE_CIDRS[@]}"; do
    validate_ipv4_cidr "$cidr"
    if [ -n "$cidr_list" ]; then
      cidr_list="${cidr_list}, ${cidr}"
    else
      cidr_list="${cidr}"
    fi
  done

  nft -f - <<EOF
table inet mochy_sandbox
delete table inet mochy_sandbox

table inet mochy_sandbox {
  set blocked_v4 {
    type ipv4_addr
    flags interval
    elements = { ${cidr_list} }
  }

  chain input {
    type filter hook input priority -10; policy accept;
    iifname "${BRIDGE_IFACE}" ct state established,related accept
    iifname "${BRIDGE_IFACE}" drop
  }

  chain forward {
    type filter hook forward priority -10; policy accept;
    iifname "${BRIDGE_IFACE}" ct state established,related accept
    iifname "${BRIDGE_IFACE}" meta nfproto ipv6 drop
    iifname "${BRIDGE_IFACE}" ip daddr @blocked_v4 drop
  }
}
EOF
}

if [ "$REMOVE" -eq 1 ]; then
  case "$BACKEND" in
    iptables) remove_iptables ;;
    nftables) remove_nftables ;;
    auto)
      remove_iptables
      remove_nftables
      ;;
    *)
      echo "setup-firewall: unknown backend: $BACKEND" >&2
      exit 2
      ;;
  esac
  exit 0
fi

case "$BACKEND" in
  iptables)
    apply_iptables
    ;;
  nftables)
    apply_nftables
    ;;
  auto)
    # Select exactly one backend so nftables and iptables-nft never install
    # conflicting duplicate tables, falling back to iptables if nft fails.
    if command -v nft >/dev/null 2>&1 && apply_nftables; then
      :
    elif command -v iptables >/dev/null 2>&1 && command -v iptables-restore >/dev/null 2>&1; then
      remove_nftables
      apply_iptables
    else
      echo "setup-firewall: failed to apply nftables and iptables+iptables-restore unavailable" >&2
      exit 1
    fi
    ;;
  *)
    echo "setup-firewall: unknown backend: $BACKEND" >&2
    exit 2
    ;;
esac
