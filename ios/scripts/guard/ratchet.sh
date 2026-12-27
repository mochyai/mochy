#!/usr/bin/env bash
# Ratchet guard: per-file counts of patterns we are paying down may only go down.
#
#   ios/scripts/guard/ratchet.sh                   check every rule; exit 1 on any increase
#   ios/scripts/guard/ratchet.sh RULE...           check only these rules
#   ios/scripts/guard/ratchet.sh --quick           check the fast rules (RATCHET_QUICK; the pre-commit hook)
#   ios/scripts/guard/ratchet.sh --baseline RULE   print RULE's current per-file counts
#
# Rules are shell functions in ratchet.conf next to this script; each prints "<file> <count>"
# for every file with at least one hit, paths relative to RATCHET_ROOT. Each rule's recorded
# counts live in ratchet/<rule>.txt. A file not listed may have no hits; a listed file may not
# gain any, and must be removed once it reaches zero. An empty or missing list means the rule
# is a plain ban. A rule whose command fails fails the check.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=/dev/null
. "$here/ratchet.conf"
cd "$here/$RATCHET_ROOT"

case "${1:-}" in
  --baseline) "rule_${2:?--baseline needs a rule name}" | sort; exit 0 ;;
  --quick) rules=$RATCHET_QUICK ;;
  "") rules=$RATCHET_RULES ;;
  *) rules="$*" ;;
esac
for rule in $rules; do
  case " $RATCHET_RULES " in *" $rule "*) ;; *) echo "ratchet: no rule $rule (rules: $RATCHET_RULES)" >&2; exit 2 ;; esac
done

bad=0
for rule in $rules; do
  list="$here/ratchet/$rule.txt"
  [ -f "$list" ] || : > "$list"
  out=$("rule_$rule" | RULE="$rule" LIST="$list" HINT="$(eval echo "\${hint_$rule:-}")" awk '
    BEGIN { r = ENVIRON["RULE"]; while ((getline l < ENVIRON["LIST"]) > 0) if (l !~ /^[[:space:]]*(#|$)/) { split(l, p, " "); base[p[1]] = p[2] + 0 } }
    NF == 2 {
      seen[$1] = 1; n = $2 + 0
      if (!($1 in base))     { printf "FAIL [%s] %s: %d hit(s). %s\n", r, $1, n, ENVIRON["HINT"]; bad++ }
      else if (n > base[$1]) { printf "FAIL [%s] %s: %d hit(s), recorded %d\n", r, $1, n, base[$1]; bad++ }
      else if (n < base[$1]) { printf "note [%s] %s: %d hit(s); lower its count from %d\n", r, $1, n, base[$1] }
    }
    END {
      for (f in base) if (!(f in seen)) { printf "FAIL [%s] %s: no hits left; delete it from ratchet/%s.txt\n", r, f, r; bad++ }
      exit bad > 0
    }') && status=0 || status=$?
  [ -n "$out" ] && printf '%s\n' "$out"
  [ "$status" -ne 0 ] && bad=$((bad + 1))
done

if [ "$bad" -gt 0 ]; then echo "ratchet: $bad rule(s) failed"; exit 1; fi
echo "ratchet: ok ($rules)"
