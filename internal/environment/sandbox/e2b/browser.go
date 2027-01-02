package e2b

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
)

var _ execenv.Browser = (*world)(nil)

func browserStatFromEnvd(st envdEntryInfo) posix.BrowserStat {
	mode := st.fileMode()
	return posix.BrowserStat{
		IsSymlink:  st.IsSymlink || st.Type == "FILE_TYPE_SYMLINK",
		LinkTarget: st.SymlinkTarget,
		IsDir:      mode.IsDir(),
		IsRegular:  mode.IsRegular(),
		Size:       int64(st.Size),
		ModTime:    st.modTime(),
	}
}

// ListFiles lists direct children of requested (directories and regular files,
// links resolved) while unconditionally refusing /proc, /sys, and /dev.
func (w *world) ListFiles(ctx context.Context, requested string, scanLimit int) ([]execenv.BrowseEntry, bool, error) {
	clean, err := sandboxhelper.NormalizeBrowserPath(requested)
	if err != nil {
		return nil, false, err
	}
	conn, err := w.p.connFor(ctx, w.id)
	if err != nil {
		return nil, false, err
	}
	resolved, st, err := w.resolveBrowserPath(ctx, conn, clean)
	if err != nil {
		return nil, false, err
	}
	if !st.IsDir {
		return nil, false, fmt.Errorf("%w: %s is not a directory", execenv.ErrNotRegular, clean)
	}
	if scanLimit <= 0 {
		scanLimit = 10000
	}
	resolveChild := func(listed string) (posix.BrowserStat, error) {
		_, childStat, err := w.resolveBrowserPath(ctx, conn, listed)
		return childStat, err
	}
	if lsEntries, truncated, usedHelper, err := w.listHelperEntries(ctx, conn, resolved, scanLimit); err != nil {
		return nil, false, fmt.Errorf("e2b: list directory %s: %w", clean, err)
	} else if usedHelper {
		return posix.CollectHelperBrowserEntries(lsEntries, clean, resolved, resolveChild), truncated, nil
	}
	names, truncated, err := w.listEnvdChildNames(ctx, conn, resolved, scanLimit)
	if err != nil {
		return nil, false, fmt.Errorf("e2b: list directory %s: %w", clean, err)
	}
	return posix.CollectBrowserEntries(names, clean, resolved, resolveChild), truncated, nil
}

func (w *world) listHelperEntries(ctx context.Context, conn sandboxConn, resolved string, scanLimit int) ([]sandboxhelper.LSEntry, bool, bool, error) {
	hasHelper, err := w.p.ensureHelper(ctx, conn)
	if err != nil || !hasHelper {
		return nil, false, false, nil
	}
	r, err := w.p.execRun(ctx, conn, "", sandboxhelper.HelperBinPath, []string{"ls", resolved, strconv.Itoa(scanLimit)}, nil, w.p.cfg.MaxOutputBytes)
	if err != nil {
		return nil, false, false, err
	}
	if r.Code != 0 {
		return nil, false, false, nil
	}
	entries, truncated, derr := sandboxhelper.DecodeLSEntries(r.Stdout)
	if derr != nil {
		return nil, false, false, nil
	}
	return entries, truncated, true, nil
}

func (w *world) listEnvdChildNames(ctx context.Context, conn sandboxConn, resolved string, scanLimit int) ([]string, bool, error) {
	ents, err := w.p.envdListDir(ctx, conn, resolved, 1)
	if err != nil {
		return nil, false, err
	}
	truncated := len(ents) > scanLimit
	if truncated {
		ents = ents[:scanLimit]
	}
	names := make([]string, 0, len(ents))
	for _, e := range ents {
		if e.Name != "" {
			names = append(names, e.Name)
		}
	}
	return names, truncated, nil
}

// OpenFile streams a regular file out of the sandbox via envd GET /files.
func (w *world) OpenFile(ctx context.Context, requested string) (execenv.BrowseFile, error) {
	return w.OpenFileRange(ctx, requested, 0, -1)
}

// OpenFileRange opens a regular file starting at offset for at most length
// bytes (length < 0 reads to EOF). Bounded spans up to MaxSliceBytes use
// `mochy-helper slice` for an in-sandbox O(1) seek when available, falling
// back seamlessly to envd GET /files for full streams or when the helper is
// unavailable.
func (w *world) OpenFileRange(ctx context.Context, requested string, offset, length int64) (execenv.BrowseFile, error) {
	if offset < 0 {
		return execenv.BrowseFile{}, fmt.Errorf("e2b: negative offset %d", offset)
	}
	clean, err := sandboxhelper.NormalizeBrowserPath(requested)
	if err != nil {
		return execenv.BrowseFile{}, err
	}
	conn, err := w.p.connFor(ctx, w.id)
	if err != nil {
		return execenv.BrowseFile{}, err
	}
	resolved, st, err := w.resolveBrowserPath(ctx, conn, clean)
	if err != nil {
		return execenv.BrowseFile{}, err
	}
	if !st.IsRegular {
		return execenv.BrowseFile{}, fmt.Errorf("%w: %s is not a regular file", execenv.ErrNotRegular, clean)
	}
	entry := execenv.BrowseEntry{
		Name:      path.Base(clean),
		Path:      clean,
		IsRegular: true,
		Size:      st.Size,
		ModTime:   st.ModTime,
	}
	if length == 0 || offset >= st.Size {
		return execenv.BrowseFile{ReadCloser: io.NopCloser(bytes.NewReader(nil)), Entry: entry}, nil
	}
	if length >= 0 && length <= sandboxhelper.MaxSliceBytes {
		if bf, ok, serr := w.openFileSlice(ctx, conn, clean, resolved, st, offset, length); serr != nil {
			return execenv.BrowseFile{}, serr
		} else if ok {
			return bf, nil
		}
	}
	rc, err := w.p.envdReadFile(ctx, conn, resolved)
	if err != nil {
		return execenv.BrowseFile{}, err
	}
	if offset > 0 {
		if _, err := io.CopyN(io.Discard, rc, offset); err != nil && !errors.Is(err, io.EOF) {
			_ = rc.Close() // best-effort cleanup on seek discard error
			return execenv.BrowseFile{}, fmt.Errorf("e2b: seek %s to %d: %w", clean, offset, err)
		}
	}
	var reader io.Reader = rc
	if length >= 0 {
		reader = io.LimitReader(rc, length)
	}
	return execenv.BrowseFile{
		ReadCloser: sliceReadCloser{Reader: reader, Closer: rc},
		Entry:      entry,
	}, nil
}

type sliceReadCloser struct {
	io.Reader
	io.Closer
}

func (w *world) openFileSlice(ctx context.Context, conn sandboxConn, clean, resolved string, st posix.BrowserStat, offset, length int64) (execenv.BrowseFile, bool, error) {
	ws := w.p.stateOf(w.id)
	ws.Mu.Lock()
	noSlice := ws.NoSlice
	ws.Mu.Unlock()
	if noSlice {
		return execenv.BrowseFile{}, false, nil
	}
	hasHelper, err := w.p.ensureHelper(ctx, conn)
	if err != nil || !hasHelper {
		if ctx.Err() != nil {
			return execenv.BrowseFile{}, false, ctx.Err()
		}
		return execenv.BrowseFile{}, false, nil
	}
	args := []string{
		"slice", resolved,
		strconv.FormatInt(offset, 10), strconv.FormatInt(length, 10),
	}
	r, err := w.p.execRun(ctx, conn, "", sandboxhelper.HelperBinPath, args, nil, sandboxhelper.MaxSliceStdout)
	if err != nil {
		if ctx.Err() != nil {
			return execenv.BrowseFile{}, false, ctx.Err()
		}
		return execenv.BrowseFile{}, false, nil
	}
	if r.Code != 0 || r.Truncated {
		if sandboxhelper.IsUnsupportedSubcommand(r.Code, r.Stderr) {
			ws.Mu.Lock()
			ws.NoSlice = true
			ws.Mu.Unlock()
		}
		return execenv.BrowseFile{}, false, nil
	}
	return sandboxhelper.BuildSliceFile("e2b", r.Stdout, clean, st.Size, st.ModTime, offset, length)
}

func (w *world) resolveBrowserPath(ctx context.Context, conn sandboxConn, requested string) (string, posix.BrowserStat, error) {
	return posix.ResolveBrowserPath(requested, func(candidate string) (posix.BrowserStat, error) {
		st, err := w.p.envdStat(ctx, conn, candidate)
		if err != nil {
			return posix.BrowserStat{}, err
		}
		return browserStatFromEnvd(st), nil
	})
}
