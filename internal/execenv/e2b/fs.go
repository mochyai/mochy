package e2b

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/sandboxhelper"
)

const contentHashMax = 256 << 10

type fsys struct{ w *world }

var (
	_ execenv.FS      = fsys{}
	_ execenv.Renamer = fsys{}
)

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
	return execenv.Target{Path: full, DisplayPath: display}, nil
}

func versionOf(b []byte) execenv.Version {
	sum := sha256.Sum256(b)
	return execenv.Version(hex.EncodeToString(sum[:16]))
}

func metaVersion(size int64, mtime time.Time) execenv.Version {
	return execenv.Version(fmt.Sprintf("m:%d:%d", size, mtime.UnixNano()))
}

// statFollow resolves a symlink target when envd Stat returns a symlink entry.
func (f fsys) statFollow(ctx context.Context, conn sandboxConn, p string) (envdEntryInfo, string, error) {
	cur := p
	for range maxSymlinkHops + 1 {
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
		if info.Size > contentHashMax {
			info.Version = metaVersion(info.Size, info.ModTime)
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
	data, err := io.ReadAll(io.LimitReader(rc, contentHashMax+1))
	if err != nil {
		return "", err
	}
	return versionOf(data), nil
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
	if mode.IsRegular() && size > contentHashMax && off >= size {
		return nil, metaVersion(size, mtime), nil
	}
	rc, err := f.w.p.envdReadFile(ctx, conn, realPath)
	if err != nil {
		return nil, "", err
	}
	defer rc.Close()

	if size > contentHashMax {
		if off > 0 {
			if _, err := io.CopyN(io.Discard, rc, off); err != nil {
				if errors.Is(err, io.EOF) {
					return nil, metaVersion(size, mtime), nil
				}
				return nil, "", err
			}
		}
		chunk, err := io.ReadAll(io.LimitReader(rc, maxBytes))
		if err != nil {
			return nil, "", err
		}
		return chunk, metaVersion(size, mtime), nil
	}
	all, err := io.ReadAll(rc)
	if err != nil {
		return nil, "", err
	}
	v := versionOf(all)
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
	if int64(ent.Size) > contentHashMax {
		return metaVersion(int64(ent.Size), ent.modTime()), true, nil
	}
	v, err := f.hashFile(ctx, conn, realPath)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	return v, err == nil, err
}

func (f fsys) check(ctx context.Context, conn sandboxConn, p string, g execenv.Guard) error {
	if g == execenv.Any() {
		return nil
	}
	cur, exists, err := f.current(ctx, conn, p)
	if err != nil {
		return err
	}
	return g.Check(exists, cur)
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
	if err := execenv.CommitAround(ctx, func() error {
		tmpPath := recBase + "/w-" + randomHex(8)
		if _, err := f.w.p.sh(ctx, conn, `mkdir -p -- "$1"`, nil, recBase); err != nil {
			return err
		}
		if err := f.w.p.envdWriteFile(ctx, conn, tmpPath, bytes.NewReader(data)); err != nil {
			return err
		}
		r, err := f.w.p.sh(ctx, conn, writeInPlaceScript, nil, tmpPath, t.Path)
		if err != nil {
			return err
		}
		if r.code != 0 {
			return fmt.Errorf("e2b: write %s: %s", t.DisplayPath, bytes.TrimSpace(r.stderr))
		}
		return nil
	}); err != nil {
		return "", err
	}
	if int64(len(data)) > contentHashMax {
		ent, _, serr := f.statFollow(ctx, conn, t.Path)
		if serr != nil {
			return "", serr
		}
		return metaVersion(int64(ent.Size), ent.modTime()), nil
	}
	return versionOf(data), nil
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
	return execenv.CommitAround(ctx, func() error {
		r, err := f.w.p.sh(ctx, conn, removeScript, nil, t.Path)
		if err != nil {
			return err
		}
		switch r.code {
		case 0:
			return nil
		case 3:
			return fmt.Errorf("e2b: %s: %w", t.DisplayPath, fs.ErrNotExist)
		default:
			return fmt.Errorf("e2b: remove %s: %s", t.DisplayPath, bytes.TrimSpace(r.stderr))
		}
	})
}

func (f fsys) Rename(ctx context.Context, src, dst execenv.Target, srcGuard, dstGuard execenv.Guard) error {
	conn, err := f.w.p.connFor(ctx, f.w.id)
	if err != nil {
		return err
	}
	_, srcRequireVer := srcGuard.Version()
	srcEnt, _, err := f.statFollow(ctx, conn, src.Path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && srcRequireVer {
			return execenv.ErrVersionConflict
		}
		return err
	}
	if srcEnt.fileMode().IsDir() {
		if srcGuard != execenv.Any() {
			return fmt.Errorf("%w: a directory has no version", execenv.ErrVersionConflict)
		}
	} else if err := f.check(ctx, conn, src.Path, srcGuard); err != nil {
		return err
	}
	if path.Clean(src.Path) == path.Clean(dst.Path) {
		if srcEnt.fileMode().IsDir() {
			if dstGuard != execenv.Any() {
				return execenv.ErrVersionConflict
			}
			return nil
		}
		return f.check(ctx, conn, dst.Path, dstGuard)
	}
	if srcEnt.fileMode().IsDir() && strings.HasPrefix(path.Clean(dst.Path), path.Clean(src.Path)+"/") {
		return fmt.Errorf("e2b: cannot rename directory %s into itself", src.DisplayPath)
	}
	if dstGuard != execenv.Any() {
		if dstEnt, _, derr := f.statFollow(ctx, conn, dst.Path); derr == nil && dstEnt.fileMode().IsDir() {
			return execenv.ErrVersionConflict
		} else if derr != nil && !errors.Is(derr, fs.ErrNotExist) {
			return derr
		}
		if err := f.check(ctx, conn, dst.Path, dstGuard); err != nil {
			return err
		}
	}
	noClobber := "0"
	if dstGuard == execenv.CreateIfAbsent() {
		noClobber = "1"
	}
	return execenv.CommitAround(ctx, func() error {
		r, err := f.w.p.sh(ctx, conn, sandboxhelper.RenameScript, nil, src.Path, dst.Path, noClobber)
		if err != nil {
			return err
		}
		switch r.code {
		case 0:
			return nil
		case 3:
			return fmt.Errorf("e2b: %s: %w", src.DisplayPath, fs.ErrNotExist)
		case 4:
			return execenv.ErrVersionConflict
		default:
			return fmt.Errorf("e2b: rename %s to %s: %s", src.DisplayPath, dst.DisplayPath, bytes.TrimSpace(r.stderr))
		}
	})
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
