package e2b

import (
	"context"
	"fmt"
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
	rc, err := w.p.envdReadFile(ctx, conn, resolved)
	if err != nil {
		return execenv.BrowseFile{}, err
	}
	return execenv.BrowseFile{
		ReadCloser: rc,
		Entry: execenv.BrowseEntry{
			Name:      path.Base(clean),
			Path:      clean,
			IsRegular: true,
			Size:      st.Size,
			ModTime:   st.ModTime,
		},
	}, nil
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
