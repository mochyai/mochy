package docker

import "github.com/mochyai/mochy/internal/environment/sandbox/posix"

// recBase and systemPath alias the shared POSIX sandbox runtime paths.
const (
	recBase    = posix.RecBase
	systemPath = posix.SystemPath
)

// writeScript $1=path writes stdin to the file itself: the shell's
// redirection follows a symlink, keeps a hard link's inode and an existing
// file's mode; a new file is created by the default umask, with its
// missing parents.
const writeScript = `d=${1%/*}
[ -z "$d" ] || [ -d "$d" ] || mkdir -p -- "$d" || exit 1
cat > "$1"
`

// readDirScript $1=dir prints each child as "MODE SIZE MTIME NAME\0", MODE
// the raw st_mode in hex without following links; exit 3 when the dir is
// missing, 4 when it is not a directory.
const readDirScript = `[ -e "$1" ] || exit 3
[ -d "$1" ] || exit 4
cd -- "$1" || exit 1
for f in * .[!.]* ..?*; do
  [ -e "$f" ] || [ -L "$f" ] || continue
  st=$(stat -c '%f %s %Y' -- "$f" 2>/dev/null) || continue
  printf '%s %s\0' "$st" "$f"
done
exit 0
`
