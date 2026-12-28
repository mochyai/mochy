// Package posix holds the shared POSIX container/microVM runtime plumbing used
// by sandbox providers (Docker containers and E2B microVMs): process shim
// scripts and reply parsing, bounded append-only PTY output buffers, deferred
// release queues, guarded filesystem helpers, streaming tree walks, browser
// symlink resolution, and rg/mochy-helper grep orchestration.
package posix

import sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"

// RecBase is where process records and staged helpers live inside the sandbox.
const RecBase = sandboxhelper.RecBase

// SystemPath is the PATH the runner and helper scripts run their own commands
// with, independent of the user's PATH.
const SystemPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// Prelude defines process-shim helpers shared across sandbox providers.
// On Linux (all real Docker containers and E2B microVMs, where /proc/1 exists),
// it reads /proc directly and uses GNU/busybox stat -c. On non-/proc hosts
// (such as macOS mock tests), it selects BSD stat -f and POSIX ps explicitly
// instead of falling through from GNU stat -c to GNU stat -f (which inspects
// filesystems rather than files).
const Prelude = `
birth_of() {
  if [ -d /proc/1 ]; then
    { read -r s < "/proc/$1/stat"; } 2>/dev/null || return 1
    set -- ${s##*) }; shift 19; echo "$1"
    return 0
  fi
  kill -0 "$1" 2>/dev/null || return 1
  b=$(PATH=/usr/bin:/bin ps -o lstart= -p "$1" 2>/dev/null | PATH=/usr/bin:/bin tr -s ' ' '_')
  [ -n "$b" ] && printf '%s\n' "$b"
}
alive() {
  if [ -d /proc/1 ]; then
    { read -r stat < "/proc/$1/stat"; } 2>/dev/null || return 1
    set -- ${stat##*) }; [ "$1" != Z ] && [ "$1" != X ]
    return $?
  fi
  kill -0 "$1" 2>/dev/null || return 1
  st=$(PATH=/usr/bin:/bin ps -o state= -p "$1" 2>/dev/null)
  case "$st" in ''|Z*|X*) return 1;; esac
  return 0
}
size_of() {
  if [ -d /proc/1 ]; then
    stat -c %s "$1" 2>/dev/null || { n=$( { wc -c < "$1"; } 2>/dev/null) && echo $((n)); }
  else
    stat -f %z "$1" 2>/dev/null || { n=$( { wc -c < "$1"; } 2>/dev/null) && echo $((n)); }
  fi
}
mtime_of() {
  if [ -d /proc/1 ]; then
    stat -c %Y "$1" 2>/dev/null || date +%s
  else
    stat -f %m "$1" 2>/dev/null || date +%s
  fi
}
out_size() {
  while :; do
    last=0
    for f in "$1"/out.*; do
      s=${f##*/out.}
      case $s in ''|*[!0-9]*) continue;; esac
      [ "$s" -gt "$last" ] && last=$s
    done
    f=$1/out; [ "$last" = 0 ] || f=$1/out.$last
    n=$(size_of "$f") && { echo $((last + n)); return 0; }
    if [ "$last" = 0 ]; then
      has=
      for f in "$1"/out.*; do [ -e "$f" ] && { has=1; break; }; done
      [ -z "$has" ] && { echo 0; return 0; }
    fi
  done
}
nap() { sleep "$1" 2>/dev/null || sleep 1; }
children_of() {
  if [ -d /proc/1 ]; then
    for status in /proc/[0-9]*/status; do
      child=""; owner=""
      while IFS=':' read -r key value; do
        case "$key" in
          Pid) child=${value##*[!0-9]} ;;
          PPid) owner=${value##*[!0-9]} ;;
        esac
      done < "$status" 2>/dev/null
      [ "$owner" = "$1" ] && printf '%s\n' "$child"
    done
    return 0
  fi
  PATH=/usr/bin:/bin ps -eo pid=,ppid= 2>/dev/null | PATH=/usr/bin:/bin awk -v p="$1" '$2 == p { print $1 }'
}
seal() { t="$1/.x.$$"; printf '%s\n' "$2" > "$t" 2>/dev/null && ln "$t" "$1/exit" 2>/dev/null; rm -f "$t"; }
`

// ClaimScript $1=rec $2=tty(0|1) $3=stdin(0|1) $4=keep $5=segment claims the
// record: "new" when created, "dup" when it already existed.
const ClaimScript = `umask 077
mkdir -p "${1%/*}" 2>/dev/null
if mkdir "$1" 2>/dev/null; then
  : > "$1/out" || exit 1
  [ "$4" -gt 0 ] && { printf '%s %s\n' "$4" "$5" > "$1/keep" || exit 1; }
  [ "$2" = 1 ] && { : > "$1/tty" || exit 1; }
  [ "$3" = 1 ] && { cat > "$1/in" || exit 1; }
  echo new
elif [ -d "$1" ]; then echo dup
else echo "cannot create $1" >&2; exit 1
fi
`

// SetExecScript $1=rec $2=exec-id records the runner's exec ID or PID.
const SetExecScript = `printf '%s\n' "$2" > "$1/exec.t" && mv -f "$1/exec.t" "$1/exec"`

// FailScript $1=rec $2=message seals a record whose runner could not start as
// exit 127 after writing the message to output.
const FailScript = Prelude + `mkdir "$1/go" 2>/dev/null || exit 0
printf '%s\n' "$2" >> "$1/out"
seal "$1" "x 127 $(size_of "$1/out")"
`

// RootScript $1=rec $2...=argv records the command's PID and birth time, then
// execs the command with fd 3 restored as stderr.
const RootScript = Prelude + `exec 2>&3 3>&-
printf '%s %s\n' "$$" "$(birth_of $$)" > "$1/root" || exit 127
shift
exec "$@"
`

// RunnerScript $1=rec $2=rootScript $3...=argv is the process runner shim.
const RunnerScript = Prelude + `umask 077
has_path=${PATH+1} user_path=$PATH
PATH=` + SystemPath + `
rec=$1 root=$2; shift 2
keep=0 seg=0; [ -e "$rec/keep" ] && read -r keep seg < "$rec/keep"
run_root() {
  if [ -n "$has_path" ]; then
    PATH=$user_path /bin/sh -c "$root" sh "$rec" "$@"
  else
    unset PATH; /bin/sh -c "$root" sh "$rec" "$@"
  fi
}
rotate() {
  at=0 low=0 f=$rec/out
  bs=$((seg / 8)); [ "$bs" -gt 65536 ] && bs=65536
  while :; do
    n=0
    while [ "$n" -lt "$seg" ]; do
      was=$n
      if [ -d /proc/1 ]; then
        c=$(( (seg - n) / bs )); [ "$c" -lt 1 ] && c=1
        dd bs="$bs" count="$c" >&4 2>/dev/null
        read -r key n < /proc/self/fdinfo/4 && [ "$key" = pos: ] || n=$(size_of "$f") || return 0
      else
        rem=$((seg - n)); [ "$rem" -gt 65536 ] && rem=65536
        dd bs="$rem" count=1 >&4 2>/dev/null
        n=$(size_of "$f") || return 0
      fi
      [ "$n" -gt "$was" ] || return 0
    done 4>> "$f" || return 0
    at=$((at + n)); f=$rec/out.$at
    set -- "$@" "$at"
    while [ "$#" -gt 0 ] && [ "$1" -le $((at - keep)) ]; do
      g=$rec/out.$low; [ "$low" = 0 ] && g=$rec/out
      rm -f "$g" || break
      low=$1
      shift
    done
  done
}
mkdir "$rec/go" 2>/dev/null || exit 0
printf '%s %s\n' "$$" "$(birth_of $$)" > "$rec/shim.t" && mv -f "$rec/shim.t" "$rec/shim" || exit 1
trap : INT
if [ -e "$rec/tty" ]; then
  (run_root "$@") 3>&2 2>/dev/null
  rc=$?
else
  mkfifo "$rec/pipe" || exit 1
  if [ "$keep" -gt 0 ]; then
    rotate < "$rec/pipe" 2>/dev/null &
  else
    cat < "$rec/pipe" >> "$rec/out" 2>/dev/null &
  fi
  writer=$!
  exec 3>"$rec/pipe"
  rm -f "$rec/pipe"
  if [ -e "$rec/in" ]; then
    (run_root "$@") < "$rec/in" >&3 2>/dev/null
  else
    (run_root "$@") < /dev/null >&3 2>/dev/null
  fi
  rc=$?
  exec 3>&-
  waited=0 cs=1
  while alive "$writer" && [ "$waited" -lt 200 ]; do
    rem=$((200 - waited)); [ "$cs" -gt "$rem" ] && cs=$rem
    nap "0.$((cs / 10))$((cs % 10))"
    waited=$((waited + cs))
    cs=$((cs * 2)); [ "$cs" -gt 20 ] && cs=20
  done
  if alive "$writer"; then
    kill -STOP "$writer" 2>/dev/null
    for pid in $(children_of "$writer"); do kill -KILL "$pid" 2>/dev/null; done
  fi
  kill -KILL "$writer" 2>/dev/null
  wait "$writer" 2>/dev/null
fi
seal "$rec" "x $rc $(out_size "$rec")"
`

// PollScript $1=rec $2=off $3=max $4=wait-ms $5=pending-limit-s reads a process
// record, waiting up to wait-ms for output past off or the seal.
//
// Once `< "$f"` opens the segment on stdin, advancing and reading must stay on
// that open file descriptor (via dd skip + head -c) rather than invoking tail:
// some tail implementations resolve /proc/self/fd/0 and re-open by pathname,
// which races with rotate() unlinking the segment and fails with ENOENT after
// the header has already been emitted.
const PollScript = Prelude + `rec=$1 off=$2 max=$3 wait=$4 limit=$5
shim_alive() {
  read -r sp sb < "$rec/shim" 2>/dev/null || return 1
  if [ -d /proc/1 ]; then
    { read -r s < "/proc/$sp/stat"; } 2>/dev/null || return 1
    set -- ${s##*) }; [ "$1" != Z ] && [ "$1" != X ] || return 1
    shift 19; [ "$1" = "$sb" ]
    return $?
  fi
  alive "$sp" || return 1
  [ "$(birth_of "$sp")" = "$sb" ]
}
locate() {
  from=$1 at= nx=$sz lo=
  for f in "$rec/out" "$rec"/out.*; do
    s=${f##*/out}; s=${s#.}
    case $s in *[!0-9]*) continue;; esac
    [ -e "$f" ] || continue
    s=${s:-0}
    if [ -z "$lo" ] || [ "$s" -lt "$lo" ]; then lo=$s; fi
    if [ "$s" -le "$from" ]; then
      if [ -z "$at" ] || [ "$s" -gt "$at" ]; then at=$s; fi
    elif [ "$s" -lt "$nx" ]; then nx=$s
    fi
  done
  if [ -z "$at" ] && [ -n "$lo" ]; then locate "$lo"; fi
}
waited=0 cs=2 k=w c=0 sz=0
while :; do
  [ -d "$rec" ] || { echo gone; exit 0; }
  if [ -e "$rec/exit" ]; then read -r k c sz < "$rec/exit"; break; fi
  if [ -e "$rec/shim" ]; then
    if ! shim_alive; then seal "$rec" "l 0 $(out_size "$rec")"; continue; fi
    if [ "$max" -gt 0 ] && [ ! -e "$rec/tty" ]; then
      sz=$(out_size "$rec")
      [ "$sz" -gt "$off" ] && { k=r; break; }
    fi
  else
    age=$(( $(date +%s) - $(mtime_of "$rec/out") ))
    if [ "$age" -ge "$limit" ] && mkdir "$rec/go" 2>/dev/null; then seal "$rec" "l 0 0"; continue; fi
  fi
  [ "$waited" -ge "$wait" ] && break
  nap "0.$((cs / 10))$((cs % 10))"; waited=$((waited + cs * 10)); cs=$((cs * 2)); [ "$cs" -gt 20 ] && cs=20
done
[ "$off" -gt "$sz" ] && { echo "bad $sz"; exit 0; }
ex=-; [ -e "$rec/exec" ] && read -r ex < "$rec/exec"
opened=
while :; do
  locate "$off"
  [ "$from" -gt "$sz" ] && from=$sz
  end=$sz; [ "$nx" -lt "$end" ] && end=$nx
  n=$((end - from)); [ "$n" -gt "$max" ] && n=$max
  if [ -z "$at" ] || [ "$n" -le 0 ]; then echo "$k $c $sz $ex 0 $from"; exit 0; fi
  f=$rec/out; [ "$at" -gt 0 ] && f=$rec/out.$at
  {
    opened=1
    skip=$((from - at))
    if [ "$skip" -gt 0 ]; then
      dd bs=1 skip="$skip" count=0 || exit 1
    fi
    echo "$k $c $sz $ex $n $from"
    head -c "$n"
  } 2>/dev/null < "$f"
  rc=$?
  [ -n "$opened" ] && exit "$rc"
  [ -e "$f" ] && { echo "cannot read $f" >&2; exit 1; }
done
`

// TreePrelude validates the recorded root PID and birth marker (strict numeric
// check on Linux /proc, non-empty non-zero check on non-/proc mock hosts) and
// defines top-down tree freeze.
const TreePrelude = Prelude + `rec=$1 mode=$4
sealed() { [ "$mode" != release ] && [ -e "$rec/exit" ]; }
i=0
while [ ! -s "$rec/root" ] && ! sealed && [ "$i" -lt "$2" ]; do nap 0.1; i=$((i+1)); done
sealed && { echo done; exit 0; }
read -r root birth < "$rec/root" 2>/dev/null || { echo none; exit 0; }
case "$root" in (''|0*|*[!0-9]*) echo none; exit 0;; esac
if [ -d /proc/1 ]; then
  case "$birth" in (''|0*|*[!0-9]*) echo none; exit 0;; esac
else
  [ -n "$birth" ] && [ "$birth" != 0 ] || { echo none; exit 0; }
fi
[ "$(birth_of "$root")" = "$birth" ] || { echo none; exit 0; }
freeze() {
  kill -STOP "$1" 2>/dev/null || return 0
  printf '%s\n' "$1"
  for child in $(children_of "$1"); do freeze "$child"; done
}
`

// KillScript $1=rec $2=wait-tenths $3=grace-tenths fences or kills the command
// tree (TERM, wait grace, KILL).
const KillScript = `umask 077
mkdir -p "${1%/*}" 2>/dev/null
mkdir "$1" 2>/dev/null && : > "$1/out"
if mkdir "$1/go" 2>/dev/null; then
  t="$1/.x.$$"; printf 'a 0 0\n' > "$t" && ln "$t" "$1/exit" 2>/dev/null; rm -f "$t"
  echo fenced; exit 0
fi
` + TreePrelude + `
alive "$root" || { echo done; exit 0; }
tree=$(freeze "$root")
for pid in $tree; do kill -TERM "$pid" 2>/dev/null; kill -CONT "$pid" 2>/dev/null; done
tick=0
while :; do
  left=""
  for pid in $tree; do alive "$pid" && left="$left $pid"; done
  [ -z "$left" ] && break
  [ "$tick" -ge "$3" ] && break
  nap 0.1; tick=$((tick+1))
done
for pid in $left; do
  for member in $(freeze "$pid"); do kill -KILL "$member" 2>/dev/null; done
done
echo killed
`

// InterruptScript $1=rec $2=wait-tenths sends SIGINT leaves-first to the tree.
const InterruptScript = `[ -d "$1" ] || { echo gone; exit 0; }
` + TreePrelude + `
interrupt_tree() {
  for child in $(children_of "$1"); do interrupt_tree "$child"; done
  kill -INT "$1" 2>/dev/null || true
}
interrupt_tree "$root"
echo sent
`

// ReleaseScript $1=rec kills what still runs and removes the record atomically.
const ReleaseScript = Prelude + `[ -d "$1" ] || { echo gone; exit 0; }
if ! mkdir "$1/go" 2>/dev/null && [ ! -e "$1/exit" ]; then
  if read -r sp sb < "$1/shim" 2>/dev/null; then
    valid_shim=1
    case "$sp" in (''|0*|*[!0-9]*) valid_shim=0;; esac
    if [ -d /proc/1 ]; then
      case "$sb" in (''|0*|*[!0-9]*) valid_shim=0;; esac
    else
      [ -n "$sb" ] && [ "$sb" != 0 ] || valid_shim=0
    fi
    [ "$valid_shim" = 1 ] && [ "$(birth_of "$sp")" = "$sb" ] && kill -KILL "$sp" 2>/dev/null
  fi
  (set -- "$1" 10 0 release
` + TreePrelude + `
  for pid in $(freeze "$root"); do kill -KILL "$pid" 2>/dev/null; done)
fi
t="$1.gone.$$"
mv "$1" "$t" 2>/dev/null || { [ -d "$1" ] && exit 1; echo gone; exit 0; }
rm -rf "$t"
echo released
`

// StdinScript $1=rec classifies a process record for Process.Write.
const StdinScript = `[ -d "$1" ] || { echo gone; exit 0; }
[ -e "$1/exit" ] && { echo sealed; exit 0; }
[ -e "$1/tty" ] && echo tty || echo pipe
`

// ProbeScript prints $HOME, $SHELL, then each of bash, zsh and sh found.
const ProbeScript = `printf '%s\n%s\n' "$HOME" "$SHELL"
for s in bash zsh sh; do command -v "$s" >/dev/null 2>&1 && printf '%s\n' "$s"; done
exit 0
`

// RemoveScript $1=path removes a file or empty directory; exits 3 if missing.
const RemoveScript = `if [ -d "$1" ] && [ ! -L "$1" ]; then rmdir -- "$1"
elif [ -e "$1" ] || [ -L "$1" ]; then rm -f -- "$1"
else exit 3
fi
`
