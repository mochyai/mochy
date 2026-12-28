package posix

import (
	"bytes"
	"encoding/hex"
	"errors"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
)

// WalkTimeout bounds one sandbox subtree walk; exceeding it returns collected
// entries with Truncated=true rather than failing.
const WalkTimeout = 5 * time.Minute

// ErrStopStream is returned by WalkCollector.Write when spec.MaxMatches or
// spec.MaxBytes is reached so streaming transports can stop early cleanly.
var ErrStopStream = errors.New("posix: stop stream")

// WalkStatScript $1=dir $2=strict ("1" propagates find errors; "" skips them)
// prints NUL-terminated "SIZE MTIME ./REL\0" per regular file without
// following symlinks. Missing dir exits 3; non-dir exits 4.
// Platform stat flag selection avoids falling through from GNU stat -c to GNU
// stat -f (which reports filesystem info).
const WalkStatScript = `[ -e "$1" ] || exit 3
[ -d "$1" ] || exit 4
cd -- "$1" 2>/dev/null || exit 1
if stat --printf='' . >/dev/null 2>&1; then
  if [ -n "$2" ]; then
    find . -type f -exec stat --printf='%s %Y %n\0' -- {} +
    exit $?
  fi
  find . -type f -exec stat --printf='%s %Y %n\0' -- {} + 2>/dev/null
elif [ -d /proc/1 ]; then
  if [ -n "$2" ]; then
    find . -type f -exec sh -c 'rc=0; for p; do st=$(stat -c "%s %Y" -- "$p") || { rc=1; continue; }; printf "%s %s\0" "$st" "$p"; done; exit $rc' sh {} +
    exit $?
  fi
  find . -type f -exec sh -c 'for p; do st=$(stat -c "%s %Y" -- "$p" 2>/dev/null) || continue; printf "%s %s\0" "$st" "$p"; done' sh {} + 2>/dev/null
else
  if [ -n "$2" ]; then
    find . -type f -exec sh -c 'rc=0; for p; do st=$(stat -f "%z %m" -- "$p") || { rc=1; continue; }; printf "%s %s\0" "$st" "$p"; done; exit $rc' sh {} +
    exit $?
  fi
  find . -type f -exec sh -c 'for p; do st=$(stat -f "%z %m" -- "$p" 2>/dev/null) || continue; printf "%s %s\0" "$st" "$p"; done' sh {} + 2>/dev/null
fi
exit 0
`

// WalkHashScript $1=dir hashes NUL-terminated relative paths from stdin (each
// prefixed with "./") and writes NUL-terminated "HEX  ./REL\0" records.
const WalkHashScript = `cd -- "$1" 2>/dev/null || exit 1
if command -v sha256sum >/dev/null 2>&1; then
  if sha256sum -z /dev/null >/dev/null 2>&1; then
    xargs -0 sha256sum -z -- 2>/dev/null
  else
    xargs -0 sh -c 'for p; do sum=$(sha256sum -- "$p" 2>/dev/null) || continue; h=${sum%% *}; printf "%s %s\0" "${h#\\}" "$p"; done' sh 2>/dev/null
  fi
elif command -v shasum >/dev/null 2>&1; then
  xargs -0 sh -c 'for p; do sum=$(shasum -a 256 -- "$p" 2>/dev/null) || continue; h=${sum%% *}; printf "%s %s\0" "${h#\\}" "$p"; done' sh 2>/dev/null
fi
exit 0
`

// WalkCollector parses NUL-terminated stat records as they arrive, filtering
// by matchers and enforcing maxMatches / maxBytes. Incomplete trailing bytes
// lacking a NUL terminator are discarded rather than accepted as partial paths.
type WalkCollector struct {
	matchers   []*regexp.Regexp
	maxMatches int
	maxBytes   int64
	usedBytes  int64
	entries    []execenv.WalkEntry
	truncated  bool
	pending    []byte
}

// NewWalkCollector creates a streaming collector for WalkStatScript output.
func NewWalkCollector(matchers []*regexp.Regexp, maxMatches int, maxBytes int64) *WalkCollector {
	return &WalkCollector{
		matchers:   matchers,
		maxMatches: maxMatches,
		maxBytes:   maxBytes,
	}
}

func (w *WalkCollector) Write(p []byte) (int, error) {
	w.pending = append(w.pending, p...)
	for {
		i := bytes.IndexByte(w.pending, 0)
		if i < 0 {
			break
		}
		rec := w.pending[:i]
		w.pending = w.pending[i+1:]
		e, ok := parseWalkStatRecord(rec)
		if !ok || !execenv.MatchWalkRegex(w.matchers, e.Rel) {
			continue
		}
		if w.maxMatches > 0 && len(w.entries) >= w.maxMatches {
			w.truncated = true
			return len(p), ErrStopStream
		}
		eb := execenv.WalkEntryBytes(e.Rel)
		if w.maxBytes > 0 && w.usedBytes+eb > w.maxBytes {
			w.truncated = true
			return len(p), ErrStopStream
		}
		w.usedBytes += eb
		w.entries = append(w.entries, e)
	}
	w.pending = compactPending(w.pending)
	return len(p), nil
}

// Finish sorts collected entries into deterministic name-sorted depth-first
// order and combines transportTruncated with budget truncation.
func (w *WalkCollector) Finish(transportTruncated bool) execenv.WalkResult {
	slices.SortFunc(w.entries, func(a, b execenv.WalkEntry) int {
		return compareDFSRel(a.Rel, b.Rel)
	})
	return execenv.WalkResult{
		Entries:   w.entries,
		Truncated: transportTruncated || w.truncated,
	}
}

// BuildHashStdin builds the NUL-terminated stdin payload for WalkHashScript
// from entries whose size does not exceed hashUpTo.
func BuildHashStdin(entries []execenv.WalkEntry, hashUpTo int64) []byte {
	var stdin bytes.Buffer
	for _, e := range entries {
		if e.Size > hashUpTo {
			continue
		}
		stdin.WriteString("./")
		stdin.WriteString(e.Rel)
		stdin.WriteByte(0)
	}
	return stdin.Bytes()
}

// HashCollector decodes NUL-terminated WalkHashScript records straight into
// the matched entries slice.
type HashCollector struct {
	entries []execenv.WalkEntry
	index   map[string]int
	pending []byte
}

// NewHashCollector creates a streaming collector for WalkHashScript output.
func NewHashCollector(entries []execenv.WalkEntry) *HashCollector {
	index := make(map[string]int, len(entries))
	for i, e := range entries {
		index[e.Rel] = i
	}
	return &HashCollector{entries: entries, index: index}
}

func (w *HashCollector) Write(p []byte) (int, error) {
	w.pending = append(w.pending, p...)
	for {
		i := bytes.IndexByte(w.pending, 0)
		if i < 0 {
			break
		}
		rec := w.pending[:i]
		w.pending = w.pending[i+1:]
		if rel, sum, ok := parseWalkHashRecord(rec); ok {
			if idx, found := w.index[rel]; found {
				w.entries[idx].SHA256 = sum
			}
		}
	}
	w.pending = compactPending(w.pending)
	return len(p), nil
}

func compareDFSRel(a, b string) int {
	for {
		as, ar, ahas := strings.Cut(a, "/")
		bs, br, bhas := strings.Cut(b, "/")
		if c := strings.Compare(as, bs); c != 0 {
			return c
		}
		if !ahas && !bhas {
			return 0
		}
		if !ahas {
			return -1
		}
		if !bhas {
			return 1
		}
		a, b = ar, br
	}
}

func compactPending(b []byte) []byte {
	if len(b) == 0 {
		return b[:0]
	}
	if cap(b) > 64<<10 && len(b) < cap(b)/2 {
		return append([]byte(nil), b...)
	}
	return b
}

func parseWalkStatRecord(rec []byte) (execenv.WalkEntry, bool) {
	if len(rec) == 0 {
		return execenv.WalkEntry{}, false
	}
	s := string(rec)
	sizeStr, rest, ok := strings.Cut(s, " ")
	if !ok {
		return execenv.WalkEntry{}, false
	}
	mtimeStr, name, ok := strings.Cut(rest, " ")
	if !ok {
		return execenv.WalkEntry{}, false
	}
	size, err1 := strconv.ParseInt(sizeStr, 10, 64)
	mtime, err2 := strconv.ParseInt(mtimeStr, 10, 64)
	rel, inside := walkRel(name)
	if err1 != nil || err2 != nil || !inside {
		return execenv.WalkEntry{}, false
	}
	return execenv.WalkEntry{Rel: rel, Size: size, ModTime: time.Unix(mtime, 0)}, true
}

func parseWalkHashRecord(rec []byte) (string, []byte, bool) {
	if len(rec) == 0 {
		return "", nil, false
	}
	s := string(rec)
	hexStr, rest, ok := strings.Cut(s, " ")
	hexStr = strings.TrimPrefix(hexStr, `\`)
	if !ok || len(hexStr) != 64 {
		return "", nil, false
	}
	name := rest
	if !strings.HasPrefix(name, "./") && len(name) > 1 && (name[0] == ' ' || name[0] == '*') {
		name = name[1:]
	}
	sum, err := hex.DecodeString(hexStr)
	rel, inside := walkRel(name)
	if err != nil || !inside {
		return "", nil, false
	}
	return rel, sum, true
}

// walkRel converts find's "./a/b" into a clean descendant relative path "a/b",
// rejecting "." or any parent-directory escape ("..").
func walkRel(name string) (string, bool) {
	rel, ok := strings.CutPrefix(name, "./")
	if !ok || rel == "" {
		return "", false
	}
	cleaned := path.Clean(rel)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", false
	}
	return cleaned, true
}
