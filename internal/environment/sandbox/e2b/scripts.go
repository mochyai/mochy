package e2b

import "github.com/mochyai/mochy/internal/environment/sandbox/posix"

// recBase aliases the shared POSIX sandbox runtime record base path.
const recBase = posix.RecBase

// writeInPlaceScript $1=tmpFile $2=dstPath writes tmpFile into dstPath in place
// (following symlinks and preserving hardlinks/mode), then removes tmpFile.
const writeInPlaceScript = `d=${2%/*}
[ -z "$d" ] || [ -d "$d" ] || mkdir -p -- "$d" || { rm -f -- "$1"; exit 1; }
cat "$1" > "$2"
rc=$?
rm -f -- "$1"
exit $rc
`
