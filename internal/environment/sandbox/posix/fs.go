package posix

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
	"github.com/mochyai/mochy/internal/execenv"
)

// ContentHashMax is the largest regular file hashed by content for Version;
// larger files use stat metadata so Stat, guards and ranged Reads stay O(1).
const ContentHashMax = 256 << 10

// VersionOf returns the content Version for a small file (first 16 SHA-256 bytes).
func VersionOf(b []byte) execenv.Version {
	sum := sha256.Sum256(b)
	return execenv.Version(hex.EncodeToString(sum[:16]))
}

// MetaVersion returns the metadata Version for a file larger than ContentHashMax.
func MetaVersion(size int64, mtime time.Time) execenv.Version {
	return execenv.Version(fmt.Sprintf("m:%d:%d", size, mtime.UnixNano()))
}

// ResolvePath normalizes p relative to root and builds its DisplayPath.
func ResolvePath(root, p string) execenv.Target {
	full := path.Clean(p)
	if !path.IsAbs(p) {
		full = path.Join(root, p)
	}
	display := full
	if root == "/" {
		display = strings.TrimPrefix(full, "/")
	} else if rel, ok := strings.CutPrefix(full, root+"/"); ok {
		display = rel
	} else if full == root {
		display = "."
	}
	if display == "" {
		display = "."
	}
	return execenv.Target{Path: full, DisplayPath: display}
}

// CheckGuard verifies g using current, skipping the lookup for execenv.Any().
func CheckGuard(g execenv.Guard, current func() (execenv.Version, bool, error)) error {
	if g == execenv.Any() {
		return nil
	}
	cur, exists, err := current()
	if err != nil {
		return err
	}
	return g.Check(exists, cur)
}

// ExecResult is one helper command's buffered outcome.
type ExecResult struct {
	Stdout    []byte
	Stderr    []byte
	Truncated bool
	Code      int
}

// Rename validates src/dst guards and directory constraints, then executes
// sandboxhelper.RenameScript via runRename.
func Rename(
	provider string,
	src, dst execenv.Target,
	srcGuard, dstGuard execenv.Guard,
	statDir func(p string) (isDir bool, err error),
	check func(p string, g execenv.Guard) error,
	runRename func(srcPath, dstPath, noClobber string) (ExecResult, error),
) error {
	_, srcRequireVer := srcGuard.Version()
	srcIsDir, err := statDir(src.Path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && srcRequireVer {
			return execenv.ErrVersionConflict
		}
		return err
	}
	if srcIsDir {
		if srcGuard != execenv.Any() {
			return fmt.Errorf("%w: a directory has no version", execenv.ErrVersionConflict)
		}
	} else if err := check(src.Path, srcGuard); err != nil {
		return err
	}
	if path.Clean(src.Path) == path.Clean(dst.Path) {
		if srcIsDir {
			if dstGuard != execenv.Any() {
				return execenv.ErrVersionConflict
			}
			return nil
		}
		return check(dst.Path, dstGuard)
	}
	if srcIsDir && strings.HasPrefix(path.Clean(dst.Path), path.Clean(src.Path)+"/") {
		return fmt.Errorf("%s: cannot rename directory %s into itself", provider, src.DisplayPath)
	}
	if dstGuard != execenv.Any() {
		if dstIsDir, derr := statDir(dst.Path); derr == nil && dstIsDir {
			return execenv.ErrVersionConflict
		} else if derr != nil && !errors.Is(derr, fs.ErrNotExist) {
			return derr
		}
		if err := check(dst.Path, dstGuard); err != nil {
			return err
		}
	}
	noClobber := "0"
	if dstGuard == execenv.CreateIfAbsent() {
		noClobber = "1"
	}
	r, err := runRename(src.Path, dst.Path, noClobber)
	if err != nil {
		return err
	}
	switch r.Code {
	case 0:
		return nil
	case 3:
		return fmt.Errorf("%s: %s: %w", provider, src.DisplayPath, fs.ErrNotExist)
	case 4:
		return execenv.ErrVersionConflict
	default:
		return fmt.Errorf("%s: rename %s to %s: %s", provider, src.DisplayPath, dst.DisplayPath, bytes.TrimSpace(r.Stderr))
	}
}

// LimitedWriter caps the bytes kept in memory while always honoring io.Writer
// by returning len(p), nil.
type LimitedWriter struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

// NewLimitedWriter returns a LimitedWriter keeping at most max bytes.
func NewLimitedWriter(max int) *LimitedWriter { return &LimitedWriter{max: max} }

func (w *LimitedWriter) Write(p []byte) (int, error) {
	n := len(p)
	remaining := w.max - w.buf.Len()
	if remaining <= 0 {
		if n > 0 {
			w.truncated = true
		}
		return n, nil
	}
	if n > remaining {
		w.truncated = true
		p = p[:remaining]
	}
	w.buf.Write(p)
	return n, nil
}

// Bytes returns the retained bytes.
func (w *LimitedWriter) Bytes() []byte { return w.buf.Bytes() }

// Truncated reports whether any written bytes were discarded.
func (w *LimitedWriter) Truncated() bool { return w.truncated }

// String returns retained UTF-8 text; when truncated, it trims any trailing
// partial UTF-8 rune and appends a truncation marker.
func (w *LimitedWriter) String() string {
	if !w.truncated {
		return w.buf.String()
	}
	data := w.buf.Bytes()
	if len(data) > 0 {
		start := len(data) - 1
		for start > 0 && !utf8.RuneStart(data[start]) {
			start--
		}
		if !utf8.FullRune(data[start:]) {
			data = data[:start]
		}
	}
	return string(data) + "\n... [output truncated]"
}

// WorldState caches per-world probe results, rg availability, and helper
// staging status under a per-world mutex.
type WorldState struct {
	Mu            sync.Mutex
	Probed        bool
	WorkDir       string
	Shell         string
	Search        sandboxhelper.SearchCache
	HelperChecked bool
	HasHelper     bool
	NoSlice       bool
}

// ParseProbeOutput parses ProbeScript stdout into (home, shell).
func ParseProbeOutput(stdout []byte) (home, shell string) {
	lines := strings.Split(strings.TrimRight(string(stdout), "\n"), "\n")
	for len(lines) < 2 {
		lines = append(lines, "")
	}
	home, defShell, found := strings.TrimSpace(lines[0]), lines[1], lines[2:]
	order := []string{"bash", "zsh", "sh"}
	if strings.Contains(defShell, "zsh") {
		order = []string{"zsh", "bash", "sh"}
	}
	for _, sh := range order {
		if slices.Contains(found, sh) {
			shell = sh
			break
		}
	}
	return home, shell
}
