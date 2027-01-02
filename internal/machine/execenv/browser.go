package execenv

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/mochyai/mochy/internal/execenv"
)

func isRefusedVirtualPath(clean string) bool {
	top, _, _ := strings.Cut(strings.TrimPrefix(clean, "/"), "/")
	switch top {
	case "proc", "sys", "dev":
		return true
	}
	return false
}

// The browser uses slash paths on every client. A Windows drive is shown
// as /C:/... in the navigation hierarchy, but sent to the device as C:/....
func (w *world) browserTarget(ctx context.Context, name string) (execenv.Target, error) {
	if !path.IsAbs(name) || strings.ContainsRune(name, 0) {
		return execenv.Target{}, execenv.ErrPathRefused
	}
	name = path.Clean(name)
	if isRefusedVirtualPath(name) {
		return execenv.Target{}, execenv.ErrPathRefused
	}
	top, _, _ := strings.Cut(strings.TrimPrefix(name, "/"), "/")
	if w.windows && len(top) == 2 && top[1] == ':' {
		name = strings.TrimPrefix(name, "/")
		if name == top {
			name += "/"
		}
	}
	if !w.caps.FS {
		return execenv.Target{}, execenv.ErrUnsupported
	}
	var res resolveRes
	if err := w.call(ctx, opFSResolve, pathReq{World: w.h.world(), Path: name}, &res, 0); err != nil {
		return execenv.Target{}, err
	}
	if res.RealPath != "" && isRefusedVirtualPath(path.Clean(res.RealPath)) {
		return execenv.Target{}, execenv.ErrPathRefused
	}
	return execenv.Target{Path: res.Path, DisplayPath: path.Clean(res.Path)}, nil
}

func browserEntry(p string, i execenv.Info) execenv.BrowseEntry {
	return execenv.BrowseEntry{Name: path.Base(p), Path: p, IsDir: i.IsDir, IsRegular: i.Mode.IsRegular(), Size: i.Size, ModTime: i.ModTime}
}

func (w *world) Browser(context.Context) (execenv.Browser, error) {
	if !w.caps.FS {
		return nil, nil
	}
	return w, nil
}

func (w *world) ListFiles(ctx context.Context, name string, limit int) ([]execenv.BrowseEntry, bool, error) {
	target, err := w.browserTarget(ctx, name)
	if err != nil {
		return nil, false, err
	}
	entries, err := w.FS().ReadDir(ctx, target)
	if err != nil {
		return nil, false, err
	}
	truncated := len(entries) > limit
	if truncated {
		entries = entries[:limit]
	}
	out := make([]execenv.BrowseEntry, 0, len(entries))
	for _, i := range entries {
		if !i.IsDir && !i.Mode.IsRegular() {
			continue
		}
		out = append(out, browserEntry(path.Join(name, i.Name), i))
	}
	return out, truncated, nil
}

func (w *world) OpenFile(ctx context.Context, name string) (execenv.BrowseFile, error) {
	return w.OpenFileRange(ctx, name, 0, -1)
}

func (w *world) OpenFileRange(ctx context.Context, name string, offset, length int64) (execenv.BrowseFile, error) {
	if offset < 0 {
		return execenv.BrowseFile{}, fmt.Errorf("machine: negative offset %d", offset)
	}
	t, err := w.browserTarget(ctx, name)
	if err != nil {
		return execenv.BrowseFile{}, err
	}
	f := w.FS()
	i, err := f.Stat(ctx, t)
	if err != nil {
		return execenv.BrowseFile{}, err
	}
	if !i.Mode.IsRegular() {
		return execenv.BrowseFile{}, execenv.ErrNotRegular
	}
	if length == 0 || offset >= i.Size {
		return execenv.BrowseFile{ReadCloser: io.NopCloser(bytes.NewReader(nil)), Entry: browserEntry(name, i)}, nil
	}
	reader, version, err := execenv.NewRangeReader(ctx, f, t, offset, length)
	if err != nil {
		return execenv.BrowseFile{}, err
	}
	if version != i.Version {
		return execenv.BrowseFile{}, execenv.ErrVersionConflict
	}
	return execenv.BrowseFile{ReadCloser: io.NopCloser(reader), Entry: browserEntry(name, i)}, nil
}
