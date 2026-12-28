#!/usr/bin/env bash
# Rebuild the pre-release integration branch (default: dev) from main plus active topic branches.
#
#   scripts/dev-sync.sh [--list | --dry-run] [--fetch] [--push] [--base REF] [--target BRANCH] [+TOPIC | -TOPIC ...]
#
# Active topics are read directly from BASE..TARGET's first-parent merge commits (zero manifest file).
# Never commit feature work directly onto dev; fix on the topic branch and re-run dev-sync.sh.
set -euo pipefail
unset GIT_DIR GIT_WORK_TREE

usage() {
  cat <<'EOF'
Usage: scripts/dev-sync.sh [options] [+TOPIC | -TOPIC ...]

Options:
  --list           Show active topic branches recorded on target branch and exit
  --dry-run        Test-merge into a temporary worktree without updating target ref
  --fetch          Fetch origin before rebuilding
  --push           Force-with-lease push target branch only (never pushes topic branches)
  --base REF       Base ref (default: origin/main if present, else main)
  --target BRANCH  Target integration branch (default: dev)
  -h, --help       Show this help

Modifiers:
  +TOPIC           Ensure TOPIC is included in the integration branch
  -TOPIC           Remove TOPIC from the integration branch
EOF
}

list_only=0
dry_run=0
do_fetch=0
do_push=0
base=""
target="dev"
adds=()
removes=()

while [ "$#" -gt 0 ]; do
  case "$1" in
    --list) list_only=1 ;;
    --dry-run) dry_run=1 ;;
    --fetch) do_fetch=1 ;;
    --push) do_push=1 ;;
    --base) base="${2:?--base needs a ref}"; shift ;;
    --target) target="${2:?--target needs a branch name}"; shift ;;
    -h|--help) usage; exit 0 ;;
    --*|+|-|-) echo "dev-sync: invalid option '$1' (run with --help)" >&2; exit 2 ;;
    +?*) adds+=("${1#+}") ;;
    -?*) removes+=("${1#-}") ;;
    *) echo "dev-sync: unexpected argument '$1' (use +TOPIC or -TOPIC)" >&2; exit 2 ;;
  esac
  shift
done

git rev-parse --git-dir >/dev/null 2>&1 || { echo "dev-sync: not inside a git repository" >&2; exit 2; }

if [ "$do_fetch" -eq 1 ] && git remote get-url origin >/dev/null 2>&1; then
  git fetch --no-tags --prune origin
fi

if [ -z "$base" ]; then
  if git rev-parse --verify -q "refs/remotes/origin/main^{commit}" >/dev/null; then
    base="origin/main"
  else
    base="main"
  fi
fi
git rev-parse --verify -q "${base}^{commit}" >/dev/null || { echo "dev-sync: base ref '$base' not found" >&2; exit 1; }
base_tree=$(git rev-parse "${base}^{tree}")

# Discover current ordered topics directly from existing target's first-parent merges above base.
topics=()
ref=""
if git rev-parse --verify -q "refs/heads/$target^{commit}" >/dev/null; then
  ref="refs/heads/$target"
elif git rev-parse --verify -q "refs/remotes/origin/$target^{commit}" >/dev/null; then
  ref="refs/remotes/origin/$target"
fi

add_unique() {
  local item="$1" existing
  for existing in "${topics[@]+"${topics[@]}"}"; do
    [ "$existing" = "$item" ] && return 0
  done
  topics+=("$item")
}

if [ -n "$ref" ]; then
  while IFS= read -r subject; do
    if [[ "$subject" =~ ^Merge\ branch\ \'([^\']+)\'\ into\  ]] || [[ "$subject" =~ ^Merge\ remote-tracking\ branch\ \'origin/([^\']+)\'\ into\  ]]; then
      add_unique "${BASH_REMATCH[1]}"
    fi
  done < <(git log --first-parent --reverse --merges --format=%s "$base..$ref")
fi

is_explicit_add() {
  local item="$1" a
  for a in "${adds[@]+"${adds[@]}"}"; do
    [ "$a" = "$item" ] && return 0
  done
  return 1
}

is_removed() {
  local item="$1" r
  for r in "${removes[@]+"${removes[@]}"}"; do
    [ "$r" = "$item" ] && return 0
  done
  return 1
}

for a in "${adds[@]+"${adds[@]}"}"; do
  add_unique "$a"
done

active_topics=()
active_tips=()

for t in "${topics[@]+"${topics[@]}"}"; do
  if is_removed "$t"; then
    echo "dev-sync: remove $t" >&2
    continue
  fi
  has_local=0
  has_remote=0
  git rev-parse --verify -q "refs/heads/$t^{commit}" >/dev/null && has_local=1
  git rev-parse --verify -q "refs/remotes/origin/$t^{commit}" >/dev/null && has_remote=1

  if [ "$has_local" -eq 1 ] && [ "$has_remote" -eq 1 ]; then
    local_sha=$(git rev-parse "refs/heads/$t")
    remote_sha=$(git rev-parse "refs/remotes/origin/$t")
    if [ "$local_sha" != "$remote_sha" ] && git merge-base --is-ancestor "$local_sha" "$remote_sha"; then
      echo "dev-sync: using newer origin/$t over stale local $t" >&2
      tip="refs/remotes/origin/$t"
    else
      tip="refs/heads/$t"
    fi
  elif [ "$has_local" -eq 1 ]; then
    tip="refs/heads/$t"
  elif [ "$has_remote" -eq 1 ]; then
    tip="refs/remotes/origin/$t"
  else
    if is_explicit_add "$t"; then
      echo "dev-sync: branch '$t' not found locally or on origin" >&2
      exit 1
    fi
    echo "dev-sync: drop $t (branch removed)" >&2
    continue
  fi

  if git merge-base --is-ancestor "$tip" "$base"; then
    echo "dev-sync: drop $t (already in $base)" >&2
    continue
  fi
  if merged_tree=$(git merge-tree --write-tree "$base" "$tip" 2>/dev/null) && [ "$merged_tree" = "$base_tree" ]; then
    echo "dev-sync: drop $t (already in $base)" >&2
    continue
  fi
  active_topics+=("$t")
  active_tips+=("$tip")
done

if [ "$list_only" -eq 1 ]; then
  for i in "${!active_topics[@]}"; do
    sha=$(git rev-parse --short "${active_tips[$i]}")
    subj=$(git log -1 --format=%s "${active_tips[$i]}")
    printf '%s\t%s\t%s\n' "${active_topics[$i]}" "$sha" "$subj"
  done
  exit 0
fi

# Find if target is currently checked out in any worktree (check cleanliness upfront).
checked_wt=""
cur_wt=""
while IFS= read -r line; do
  case "$line" in
    worktree\ *) cur_wt="${line#worktree }" ;;
    branch\ refs/heads/"$target") checked_wt="$cur_wt" ;;
    "") cur_wt="" ;;
  esac
done < <(git worktree list --porcelain)

if [ "$dry_run" -eq 0 ] && [ -n "$checked_wt" ] && [ -n "$(git -C "$checked_wt" status --porcelain)" ]; then
  echo "dev-sync: target branch '$target' is checked out with uncommitted changes in $checked_wt" >&2
  exit 1
fi

# Always assemble atomically inside a detached temporary worktree so conflicts never corrupt target.
tmp_wt=$(mktemp -d "${TMPDIR:-/tmp}/mochy-dev-sync.XXXXXX")
cleanup() {
  git worktree remove --force "$tmp_wt" >/dev/null 2>&1 || rm -rf "$tmp_wt"
}
trap cleanup EXIT
git worktree add --detach -q "$tmp_wt" "$base"

for i in "${!active_topics[@]}"; do
  t="${active_topics[$i]}"
  tip="${active_tips[$i]}"
  if ! merge_out=$(git -C "$tmp_wt" merge --no-ff --no-edit -m "Merge branch '$t' into $target" "$tip" 2>&1); then
    unmerged=$(git -C "$tmp_wt" diff --name-only --diff-filter=U 2>/dev/null || true)
    if [ -n "$unmerged" ]; then
      echo "dev-sync: conflict while merging '$t' into $target:" >&2
      printf '%s\n' "$unmerged" >&2
      git -C "$tmp_wt" merge --abort >/dev/null 2>&1 || true
      echo "dev-sync: resolve by rebasing '$t' onto $base (or remove with -$t)" >&2
    else
      echo "dev-sync: failed to merge '$t' into $target:" >&2
      printf '%s\n' "$merge_out" >&2
      git -C "$tmp_wt" merge --abort >/dev/null 2>&1 || true
    fi
    exit 1
  fi
done

new_sha=$(git -C "$tmp_wt" rev-parse HEAD)
if [ "$dry_run" -eq 1 ]; then
  echo "dev-sync: dry-run ok ($target -> ${new_sha:0:10}, $base + ${#active_topics[@]} topic(s))"
  exit 0
fi

if [ -n "$checked_wt" ]; then
  git -C "$checked_wt" reset --hard -q "$new_sha"
else
  git update-ref -m "dev-sync: rebuild $target from $base" "refs/heads/$target" "$new_sha"
fi

echo "dev-sync: $target -> ${new_sha:0:10} ($base + ${#active_topics[@]} topic(s))"

if [ "$do_push" -eq 1 ]; then
  git push -u --force-with-lease origin "refs/heads/$target:refs/heads/$target"
fi
