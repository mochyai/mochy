#!/usr/bin/env bash
# Commit hygiene: what this change adds must not leak private data or carry build output.
#
#   scripts/guard/hygiene.sh --staged            the index (pre-commit)
#   scripts/guard/hygiene.sh --range BASE..HEAD  a commit range (CI)
#   scripts/guard/hygiene.sh                     merge-base with origin/main .. HEAD
#
# Scope is the module this script belongs to (two levels up), minus any nested module listed
# in hygiene.conf that runs its own copy. Only added lines and added or modified files are
# checked, so existing history never blocks a change.
#
# Secrets are gitleaks' job (gitleaks.toml: its default rules, made-up test keys allowed by rule and value); it must be
# installed. The rules below cover what gitleaks does not: paths and names from our machines.
# An untracked hygiene-private.txt beside this script adds the official deployment's hosts and our
# own network; the list itself exposes the deployment, so it is never committed. hygiene-allow.txt exempts
# "<rule> <path regex> [<line regex>]", paths relative to the module root; a line carrying the
# marker "hygiene:allow" is exempt from the content rules.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
module=$(cd "$here/../.." && pwd)
prefix=$(cd "$module" && git rev-parse --show-prefix)
cd "$(git rev-parse --show-toplevel)"

exclude=()
if [ -f "$here/hygiene.conf" ]; then
  # shellcheck source=/dev/null
  . "$here/hygiene.conf"
  for d in ${HYGIENE_NESTED_MODULES:-}; do exclude+=(":(exclude)$prefix$d/"); done
fi
paths=(-- "${prefix:-.}" ${exclude[@]+"${exclude[@]}"})

case "${1:-}" in
  --staged) diff=(--cached); range="" ;;
  --range) range="${2:?--range needs BASE..HEAD}"; diff=("$range") ;;
  "") range="$(git merge-base HEAD origin/main)..HEAD"; diff=("$range") ;;
  *) echo "usage: $0 [--staged | --range BASE..HEAD]" >&2; exit 2 ;;
esac

# name<TAB>extended regex<TAB>comment, matched by grep -E against each added line. The
# trailing marker keeps this script from flagging itself.
rules=$(cat <<'EOF'
home-path	/Users/[A-Za-z0-9._-]+/|/private/var/folders/|/private/tmp/claude	# hygiene:allow
session-path	[.]claude/projects/-	# hygiene:allow
tailnet	[A-Za-z0-9-]+[.]ts[.]net([^A-Za-z0-9-]|$)	# hygiene:allow
EOF
)
[ -f "$here/hygiene-private.txt" ] && rules="$rules"$'\n'"$(grep -Ev '^[[:space:]]*(#|$)' "$here/hygiene-private.txt" || true)"
allow=$( [ -f "$here/hygiene-allow.txt" ] && grep -Ev '^[[:space:]]*(#|$)' "$here/hygiene-allow.txt" || true)

bad=0
fail() { echo "FAIL $*"; bad=$((bad + 1)); }
allowed() { # rule path [line]: an entry is "<rule> <path regex> [<line regex>]"
  local p=${2#"$prefix"} rule re line
  while read -r rule re line; do
    [ "$rule" = "$1" ] || continue
    printf '%s\n' "$p" | grep -qE -- "$re" || continue
    [ -z "$line" ] || printf '%s\n' "${3:-}" | grep -qE -- "$line" || continue
    return 0
  done <<< "$allow"
  return 1
}

# Added lines. awk only splits the diff (no regex intervals, which old mawk ignores); each rule's
# regex runs in grep over the added text, one line per added line, so grep -n maps back to it.
added=$(mktemp)
git diff "${diff[@]}" -U0 --no-color --no-renames --diff-filter=ACMR "${paths[@]}" | awk '
  /^\+\+\+ / { path = substr($0, 7); next }
  /^@@ / { split($3, h, ","); ln = substr(h[1], 2) + 0; next }
  /^\+/ { t = substr($0, 2); gsub(/\t/, " ", t); printf "%s\t%d\t%s\n", path, ln, t; ln++ }' > "$added"
while IFS=$'\t' read -r name re _; do
  [ -n "$re" ] || continue
  while IFS=: read -r n _; do
    IFS=$'\t' read -r path line text < <(sed -n "${n}p" "$added")
    case "$text" in *hygiene:allow*) continue ;; esac
    [ ${#text} -gt 100 ] && text="${text:0:100}..."
    allowed "$name" "$path" "$text" || fail "$path:$line [$name] $text"
  done < <(cut -f3- "$added" | grep -n -E -- "$re" || true)
done <<< "$rules"
rm -f "$added"

# Added or modified files: credential files by name, build output, size.
while read -r _ _ _ blob status path; do
  base=${path##*/}
  case "$base" in
    .env | .env.* | *.pem | *.key | id_rsa* | *.p12)
      case "$base" in *.example | *.sample) ;; *) [ "$status" = A ] && ! allowed secret-file "$path" && fail "$path [secret-file] do not commit credential files" ;; esac ;;
  esac
  [ "$blob" = 0000000000000000000000000000000000000000 ] && continue
  size=$(git cat-file -s "$blob")
  if [ "$size" -gt 1048576 ] && ! allowed size "$path"; then fail "$path [size] $((size / 1024)) KiB, over 1 MiB"; fi
  magic=$(set +o pipefail; git cat-file -p "$blob" | head -c 4 | od -An -tx1 | tr -d ' \n')
  case "$magic" in
    7f454c46 | cffaedfe | cefaedfe | feedfacf | feedface | cafebabe | 4d5a*)
      allowed binary "$path" || fail "$path [binary] compiled executable" ;;
  esac
done < <(git diff "${diff[@]}" --raw --no-abbrev --no-renames --diff-filter=ACMR "${paths[@]}" | sed 's/^://' | tr '\t' ' ')

# Secrets. A range goes through git history with the same paths; the index has no history,
# so its added and modified files are copied out and scanned as a directory.
if ! command -v gitleaks >/dev/null 2>&1; then
  fail "gitleaks is not installed (brew install gitleaks, or the pinned release CI uses)"
elif [ -n "$range" ]; then
  gitleaks git --config "$here/gitleaks.toml" --log-opts="$range ${paths[*]}" --no-banner --redact >/dev/null 2>&1 ||
    fail "gitleaks reported a secret; run: gitleaks git --config $here/gitleaks.toml --log-opts='$range ${paths[*]}' --no-banner --redact"
else
  stage=$(mktemp -d)
  trap 'rm -rf "$stage"' EXIT
  git diff --cached --name-only --no-renames --diff-filter=ACMR -z "${paths[@]}" | while IFS= read -r -d '' f; do
    mkdir -p "$stage/$(dirname "$f")" && git show ":$f" > "$stage/$f"
  done
  gitleaks dir "$stage" --config "$here/gitleaks.toml" --no-banner --redact >/dev/null 2>&1 ||
    fail "gitleaks reported a secret in the staged files; run: gitleaks git --staged --no-banner --redact"
fi

if [ "$bad" -gt 0 ]; then echo "hygiene: $bad problem(s)"; exit 1; fi
echo "hygiene: ok"
