package e2b

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
)

type fsys struct{ w *world }

var (
	_ execenv.FS      = fsys{}
	_ execenv.Renamer = fsys{}
)

func (f fsys) Extensions(context.Context) (execenv.FSExtensions, error) {
	return execenv.FSExtensions{
		Searcher:  f,
		Renamer:   f,
		Archiver:  f,
		Extractor: f,
	}, nil
}

func (f fsys) Resolve(ctx context.Context, p string) (execenv.Target, error) {
	// Control-plane check ensures an unreachable API or paused/deleted sandbox
	// fails Resolve consistently with every other FS operation.
	detail, err := f.w.p.getSandbox(ctx, f.w.id)
	if err != nil {
		return execenv.Target{}, err
	}
	if detail.State != "running" {
		return execenv.Target{}, fmt.Errorf("%w: sandbox %s is %s", execenv.ErrUnavailable, f.w.id, detail.State)
	}
	conn := f.w.p.cacheFromDetail(detail)
	f.w.p.maybeExtendTTL(ctx, conn)
	root, _, err := f.w.p.probe(ctx, conn)
	if err != nil {
		return execenv.Target{}, err
	}
	return posix.ResolvePath(root, p), nil
}

// statFollow resolves a symlink target when envd Stat returns a symlink entry.
func (f fsys) statFollow(ctx context.Context, conn sandboxConn, p string) (envdEntryInfo, string, error) {
	cur := p
	for range posix.MaxSymlinkHops + 1 {
		ent, err := f.w.p.envdStat(ctx, conn, cur)
		if err != nil {
			return envdEntryInfo{}, "", err
		}
		if !ent.IsSymlink && ent.Type != "FILE_TYPE_SYMLINK" {
			return ent, cur, nil
		}
		if ent.SymlinkTarget == "" {
			return ent, cur, nil
		}
		target := ent.SymlinkTarget
		if !path.IsAbs(target) {
			target = path.Join(path.Dir(cur), target)
		}
		cur = path.Clean(target)
	}
	return envdEntryInfo{}, "", fmt.Errorf("e2b: too many symlinks resolving %s", p)
}

func (f fsys) Stat(ctx context.Context, t execenv.Target) (execenv.Info, error) {
	conn, err := f.w.p.connFor(ctx, f.w.id)
	if err != nil {
		return execenv.Info{}, err
	}
	ent, realPath, err := f.statFollow(ctx, conn, t.Path)
	if err != nil {
		return execenv.Info{}, err
	}
	mode := ent.fileMode()
	info := execenv.Info{
		Name:    path.Base(t.Path),
		Size:    int64(ent.Size),
		Mode:    mode,
		ModTime: ent.modTime(),
		IsDir:   mode.IsDir(),
	}
	if mode.IsRegular() {
		if info.Size > posix.ContentHashMax {
			info.Version = posix.MetaVersion(info.Size, info.ModTime)
		} else {
			v, err := f.hashFile(ctx, conn, realPath)
			if err != nil {
				return execenv.Info{}, err
			}
			info.Version = v
		}
	}
	return info, nil
}

func (f fsys) hashFile(ctx context.Context, conn sandboxConn, realPath string) (execenv.Version, error) {
	rc, err := f.w.p.envdReadFile(ctx, conn, realPath)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, posix.ContentHashMax+1))
	if err != nil {
		return "", err
	}
	return posix.VersionOf(data), nil
}

func (f fsys) Read(ctx context.Context, t execenv.Target, off, maxBytes int64) ([]byte, execenv.Version, error) {
	if off < 0 || maxBytes <= 0 {
		return nil, "", fmt.Errorf("e2b: read off %d max %d", off, maxBytes)
	}
	conn, err := f.w.p.connFor(ctx, f.w.id)
	if err != nil {
		return nil, "", err
	}
	ent, realPath, err := f.statFollow(ctx, conn, t.Path)
	if err != nil {
		return nil, "", err
	}
	mode := ent.fileMode()
	if mode.IsDir() {
		return nil, "", fmt.Errorf("e2b: %s is a directory", t.Path)
	}
	size := int64(ent.Size)
	mtime := ent.modTime()
	if mode.IsRegular() && size > posix.ContentHashMax && off >= size {
		return nil, posix.MetaVersion(size, mtime), nil
	}
	rc, err := f.w.p.envdReadFile(ctx, conn, realPath)
	if err != nil {
		return nil, "", err
	}
	defer rc.Close()

	if size > posix.ContentHashMax {
		if off > 0 {
			if _, err := io.CopyN(io.Discard, rc, off); err != nil {
				if errors.Is(err, io.EOF) {
					return nil, posix.MetaVersion(size, mtime), nil
				}
				return nil, "", err
			}
		}
		chunk, err := io.ReadAll(io.LimitReader(rc, maxBytes))
		if err != nil {
			return nil, "", err
		}
		return chunk, posix.MetaVersion(size, mtime), nil
	}
	all, err := io.ReadAll(rc)
	if err != nil {
		return nil, "", err
	}
	v := posix.VersionOf(all)
	if off >= int64(len(all)) {
		return nil, v, nil
	}
	end := min(off+maxBytes, int64(len(all)))
	return append([]byte(nil), all[off:end]...), v, nil
}

func (f fsys) current(ctx context.Context, conn sandboxConn, p string) (execenv.Version, bool, error) {
	ent, realPath, err := f.statFollow(ctx, conn, p)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if ent.fileMode().IsDir() {
		return "", false, fmt.Errorf("e2b: %s is a directory", p)
	}
	if int64(ent.Size) > posix.ContentHashMax {
		return posix.MetaVersion(int64(ent.Size), ent.modTime()), true, nil
	}
	v, err := f.hashFile(ctx, conn, realPath)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	return v, err == nil, err
}

func (f fsys) check(ctx context.Context, conn sandboxConn, p string, g execenv.Guard) error {
	return posix.CheckGuard(g, func() (execenv.Version, bool, error) {
		return f.current(ctx, conn, p)
	})
}

// Write updates t in place so symlinks are followed, hardlinks stay linked,
// and existing mode/owner are preserved per the execenv.FS contract.
func (f fsys) Write(ctx context.Context, t execenv.Target, data []byte, g execenv.Guard) (execenv.Version, error) {
	conn, err := f.w.p.connFor(ctx, f.w.id)
	if err != nil {
		return "", err
	}
	if err := f.check(ctx, conn, t.Path, g); err != nil {
		return "", err
	}
	if data == nil {
		data = []byte{}
	}
	tmpPath := recBase + "/w-" + randomHex(8)
	if _, err := f.w.p.sh(ctx, conn, `mkdir -p -- "$1"`, nil, recBase); err != nil {
		return "", err
	}
	if err := f.w.p.envdWriteFile(ctx, conn, tmpPath, bytes.NewReader(data)); err != nil {
		return "", err
	}
	r, err := f.w.p.sh(ctx, conn, writeInPlaceScript, nil, tmpPath, t.Path)
	if err != nil {
		return "", err
	}
	if r.Code != 0 {
		return "", fmt.Errorf("e2b: write %s: %s", t.DisplayPath, bytes.TrimSpace(r.Stderr))
	}
	if int64(len(data)) > posix.ContentHashMax {
		ent, _, serr := f.statFollow(ctx, conn, t.Path)
		if serr != nil {
			return "", serr
		}
		return posix.MetaVersion(int64(ent.Size), ent.modTime()), nil
	}
	return posix.VersionOf(data), nil
}

func (f fsys) Remove(ctx context.Context, t execenv.Target, g execenv.Guard) error {
	conn, err := f.w.p.connFor(ctx, f.w.id)
	if err != nil {
		return err
	}
	if g != execenv.Any() {
		if ent, err := f.w.p.envdStat(ctx, conn, t.Path); err == nil && ent.fileMode().IsDir() {
			return fmt.Errorf("%w: a directory has no version", execenv.ErrVersionConflict)
		}
	}
	if err := f.check(ctx, conn, t.Path, g); err != nil {
		return err
	}
	r, err := f.w.p.sh(ctx, conn, posix.RemoveScript, nil, t.Path)
	if err != nil {
		return err
	}
	switch r.Code {
	case 0:
		return nil
	case 3:
		return fmt.Errorf("e2b: %s: %w", t.DisplayPath, fs.ErrNotExist)
	default:
		return fmt.Errorf("e2b: remove %s: %s", t.DisplayPath, bytes.TrimSpace(r.Stderr))
	}
}

func (f fsys) Rename(ctx context.Context, src, dst execenv.Target, srcGuard, dstGuard execenv.Guard) error {
	conn, err := f.w.p.connFor(ctx, f.w.id)
	if err != nil {
		return err
	}
	return posix.Rename("e2b", src, dst, srcGuard, dstGuard,
		func(p string) (bool, error) {
			ent, _, err := f.statFollow(ctx, conn, p)
			return ent.fileMode().IsDir(), err
		},
		func(p string, g execenv.Guard) error { return f.check(ctx, conn, p, g) },
		func(srcPath, dstPath, noClobber string) (posix.ExecResult, error) {
			return f.w.p.sh(ctx, conn, sandboxhelper.RenameScript, nil, srcPath, dstPath, noClobber)
		},
	)
}

func (f fsys) ReadDir(ctx context.Context, t execenv.Target) ([]execenv.Info, error) {
	conn, err := f.w.p.connFor(ctx, f.w.id)
	if err != nil {
		return nil, err
	}
	ents, err := f.w.p.envdListDir(ctx, conn, t.Path, 1)
	if err != nil {
		return nil, err
	}
	out := make([]execenv.Info, 0, len(ents))
	for _, e := range ents {
		if e.Name == "" || e.Name == "." || e.Name == ".." {
			continue
		}
		mode := e.fileMode()
		out = append(out, execenv.Info{
			Name:    e.Name,
			Size:    int64(e.Size),
			Mode:    mode,
			ModTime: e.modTime(),
			IsDir:   mode.IsDir() && mode&fs.ModeSymlink == 0,
		})
	}
	slices.SortFunc(out, func(a, b execenv.Info) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}
