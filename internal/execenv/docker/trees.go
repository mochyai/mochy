package docker

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/client"

	"github.com/mochyai/mochy/internal/execenv"
)

var _ execenv.Trees = fsys{}

// Archive is the daemon's archive of t, rooted at t's base name.
func (f fsys) Archive(ctx context.Context, t execenv.Target) (io.ReadCloser, error) {
	res, err := f.w.p.cli.CopyFromContainer(ctx, f.w.id, client.CopyFromContainerOptions{SourcePath: t.Path})
	if err != nil {
		return nil, f.notExist(ctx, t.Path, err)
	}
	return res.Content, nil
}

// Extract makes t and hands the archive to the daemon, which unpacks it
// there.
func (f fsys) Extract(ctx context.Context, t execenv.Target, r io.Reader) error {
	res, err := f.w.p.sh(ctx, f.w.id, mkdirScript, nil, t.Path)
	if err != nil {
		return err
	}
	if res.code != 0 {
		return fmt.Errorf("docker: create %s: %s", t.DisplayPath, bytes.TrimSpace(res.stderr))
	}
	if _, err := f.w.p.cli.CopyToContainer(ctx, f.w.id, client.CopyToContainerOptions{DestinationPath: t.Path, Content: r}); err != nil {
		return fmt.Errorf("docker: copy into %s: %w", t.DisplayPath, classify(err))
	}
	return nil
}

// walkTimeout bounds one container subtree walk; exceeding it returns the
// records collected so far with Truncated=true rather than failing.
const walkTimeout = 5 * time.Minute

// Walk lists regular files below t by streaming NUL-terminated stat records
// out of the container, filtering by spec.MatchRegex on the fly so unmatched
// files (such as node_modules) never consume the output budget, and stopping
// early on spec.MaxMatches / spec.MaxBytes. When spec.HashUpTo > 0, only the
// matched entries at or below HashUpTo are hashed in a second streaming call.
func (f fsys) Walk(ctx context.Context, t execenv.Target, spec execenv.WalkSpec) (execenv.WalkResult, error) {
	matchers, err := execenv.CompileWalkRegex(spec.MatchRegex)
	if err != nil {
		return execenv.WalkResult{}, err
	}
	maxBytes := spec.MaxBytes
	if maxBytes <= 0 {
		maxBytes = int64(f.w.p.cfg.MaxOutputBytes)
	}
	strictArg := ""
	if spec.FailOnUnreadable {
		strictArg = "1"
	}
	w := &walkStreamWriter{
		matchers:   matchers,
		maxMatches: spec.MaxMatches,
		maxBytes:   maxBytes,
	}
	stderr, code, truncated, err := f.w.p.shStream(ctx, f.w.id, walkStatScript, walkTimeout, nil, w, t.Path, strictArg)
	if err != nil {
		return execenv.WalkResult{}, err
	}
	switch code {
	case 0:
	case 3:
		return execenv.WalkResult{}, fmt.Errorf("docker: %s: %w", t.DisplayPath, fs.ErrNotExist)
	case 4:
		return execenv.WalkResult{}, fmt.Errorf("docker: %s is not a directory", t.DisplayPath)
	default:
		return execenv.WalkResult{}, fmt.Errorf("docker: list %s: %s", t.DisplayPath, bytes.TrimSpace(stderr))
	}
	slices.SortFunc(w.entries, func(a, b execenv.WalkEntry) int {
		return compareDFSRel(a.Rel, b.Rel)
	})
	out := execenv.WalkResult{Entries: w.entries, Truncated: truncated || w.truncated}
	if spec.HashUpTo > 0 && len(out.Entries) > 0 {
		hashTrunc, herr := f.hashMatched(ctx, t.Path, out.Entries, spec.HashUpTo)
		if herr != nil {
			return execenv.WalkResult{}, herr
		}
		if hashTrunc {
			out.Truncated = true
		}
	}
	return out, nil
}

func (f fsys) hashMatched(ctx context.Context, dir string, entries []execenv.WalkEntry, hashUpTo int64) (bool, error) {
	index := make(map[string]int)
	var stdin bytes.Buffer
	for i, e := range entries {
		if e.Size > hashUpTo {
			continue
		}
		index[e.Rel] = i
		stdin.WriteString("./")
		stdin.WriteString(e.Rel)
		stdin.WriteByte(0)
	}
	if stdin.Len() == 0 {
		return false, nil
	}
	hw := &hashStreamWriter{entries: entries, index: index}
	_, _, truncated, err := f.w.p.shStream(ctx, f.w.id, walkHashScript, walkTimeout, stdin.Bytes(), hw, dir)
	if err != nil {
		return false, err
	}
	return truncated, nil
}

// compareDFSRel orders two slash-separated relative paths in the same
// name-sorted depth-first order as recursive os.ReadDir.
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

// mkdirScript $1=dir creates dir and its parents.
const mkdirScript = `mkdir -p -- "$1"`

// walkStatScript $1=dir $2=strict ("1" propagates find errors such as
// unreadable subdirectories; "" skips them) prints NUL-terminated
// "SIZE MTIME ./REL\0" per regular file without following symlinks.
// Missing dir exits 3; non-dir exits 4.
const walkStatScript = `[ -e "$1" ] || exit 3
[ -d "$1" ] || exit 4
cd -- "$1" 2>/dev/null || exit 1
if stat --printf='' . >/dev/null 2>&1; then
  if [ -n "$2" ]; then
    find . -type f -exec stat --printf='%s %Y %n\0' -- {} +
    exit $?
  fi
  find . -type f -exec stat --printf='%s %Y %n\0' -- {} + 2>/dev/null
else
  if [ -n "$2" ]; then
    find . -type f -exec sh -c 'for p; do st=$(stat -c "%s %Y" -- "$p" 2>/dev/null) || continue; printf "%s %s\0" "$st" "$p"; done' sh {} +
    exit $?
  fi
  find . -type f -exec sh -c 'for p; do st=$(stat -c "%s %Y" -- "$p" 2>/dev/null) || continue; printf "%s %s\0" "$st" "$p"; done' sh {} + 2>/dev/null
fi
exit 0
`

// walkHashScript $1=dir hashes the NUL-terminated relative paths read from
// stdin (each prefixed with "./") and writes NUL-terminated "HEX  ./REL\0"
// records. Missing sha256sum exits 0 so callers fall back cleanly.
const walkHashScript = `cd -- "$1" 2>/dev/null || exit 1
command -v sha256sum >/dev/null 2>&1 || exit 0
if sha256sum -z /dev/null >/dev/null 2>&1; then
  xargs -0 sha256sum -z -- 2>/dev/null
else
  xargs -0 sh -c 'for p; do sum=$(sha256sum -- "$p" 2>/dev/null) || continue; h=${sum%% *}; printf "%s %s\0" "${h#\\}" "$p"; done' sh 2>/dev/null
fi
exit 0
`

// walkStreamWriter filters NUL-terminated stat records as they arrive so
// unmatched entries never accumulate in memory.
type walkStreamWriter struct {
	matchers   []*regexp.Regexp
	maxMatches int
	maxBytes   int64
	usedBytes  int64
	entries    []execenv.WalkEntry
	truncated  bool
	pending    []byte
}

func (w *walkStreamWriter) Write(p []byte) (int, error) {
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
			return len(p), errStopStream
		}
		eb := execenv.WalkEntryBytes(e.Rel)
		if w.maxBytes > 0 && w.usedBytes+eb > w.maxBytes {
			w.truncated = true
			return len(p), errStopStream
		}
		w.usedBytes += eb
		w.entries = append(w.entries, e)
	}
	w.pending = compactPending(w.pending)
	return len(p), nil
}

// hashStreamWriter decodes NUL-terminated sha256sum records straight into
// the matched entries slice.
type hashStreamWriter struct {
	entries []execenv.WalkEntry
	index   map[string]int
	pending []byte
}

func (w *hashStreamWriter) Write(p []byte) (int, error) {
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
	// sha256sum -z prints "HEX  ./rel" (or "HEX *./rel"); the POSIX fallback
	// prints "HEX ./rel". Strip at most one mode/space character before "./"
	// so a filename that itself begins with a space is preserved intact.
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

// walkRel is find's "./a/b" as "a/b".
func walkRel(name string) (string, bool) {
	rel, ok := strings.CutPrefix(name, "./")
	if !ok || rel == "" {
		return "", false
	}
	return path.Clean(rel), true
}
