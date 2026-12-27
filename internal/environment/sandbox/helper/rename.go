package helper

// RenameScript renames source to destination, optionally refusing overwrite.
const RenameScript = `[ -e "$1" ] || [ -L "$1" ] || exit 3
if [ "$3" = 1 ]; then
  if [ -e "$2" ] || [ -L "$2" ]; then exit 4; fi
fi
if [ -d "$2" ] && [ ! -L "$2" ]; then
  if [ -d "$1" ] && [ ! -L "$1" ]; then
    rmdir -- "$2" 2>/dev/null || { echo "destination directory is not empty" >&2; exit 1; }
  else
    echo "destination is a directory" >&2
    exit 1
  fi
fi
d=${2%/*}
[ -z "$d" ] || [ -d "$d" ] || mkdir -p -- "$d" || exit 1
if [ "$3" = 1 ] && [ -f "$1" ] && [ ! -L "$1" ]; then
  if ln -- "$1" "$2" 2>/dev/null; then
    rm -f -- "$1" && exit 0
    exit 1
  fi
  if [ -e "$2" ] || [ -L "$2" ]; then exit 4; fi
fi
mv -f -- "$1" "$2"
`
