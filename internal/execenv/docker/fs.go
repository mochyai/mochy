package docker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/sandboxhelper"
)

// fsys is a container's files, read through the daemon's archive API and
// written in place by a helper command. Paths are not confined: a relative
// path starts at the work dir, an absolute one is used as given.
type fsys struct{ w *world }

var _ execenv.Renamer = fsys{}

func (f fsys) Resolve(ctx context.Context, p string) (execenv.Target, error) {
	// The inspection makes an unreachable daemon or a removed container
	// fail here, as every other FS call would.
	if _, err := f.w.p.container(ctx, f.w.ref); err != nil {
		return execenv.Target{}, err
	}
	root, _, err := f.w.p.probe(ctx, f.w.id)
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

// statPath stats p, links resolved: a missing file is fs.ErrNotExist, a
// missing container ErrNotFound.
func (f fsys) statPath(ctx context.Context, p string) (container.PathStat, string, error) {
	res, err := f.w.p.cli.ContainerStatPath(ctx, f.w.id, client.ContainerStatPathOptions{Path: p})
	if err == nil && res.Stat.LinkTarget != "" {
		target := res.Stat.LinkTarget
		res, err = f.w.p.cli.ContainerStatPath(ctx, f.w.id, client.ContainerStatPathOptions{Path: target})
		p = target
	}
	if err != nil {
		return res.Stat, "", f.notExist(ctx, p, err)
	}
	return res.Stat, p, nil
}

// notExist tells a missing file from a missing container: the daemon
// answers not found for both.
func (f fsys) notExist(ctx context.Context, p string, err error) error {
	if !cerrdefs.IsNotFound(err) {
		return classify(err)
	}
	if _, cerr := f.w.p.container(ctx, f.w.ref); cerr != nil {
		return cerr
	}
	return fmt.Errorf("docker: %s: %w", p, fs.ErrNotExist)
}

// contentHashMax is the largest regular file hashed by content for Version;
// larger files use stat metadata so Stat, guards and ranged Reads stay O(1).
const contentHashMax = 256 << 10

func versionOf(b []byte) execenv.Version {
	sum := sha256.Sum256(b)
	return execenv.Version(hex.EncodeToString(sum[:16]))
}

func metaVersion(size int64, mtime time.Time) execenv.Version {
	return execenv.Version(fmt.Sprintf("m:%d:%d", size, mtime.UnixNano()))
}

// readArchive streams the regular file at real (resolved from p), capturing
// only bytes in [off, off+want). It derives the version strategy from
// CopyFromContainer's PathStat: files over contentHashMax use metadata Version
// with tar-header size validation and stop early once the slice is read;
// smaller files hash the full entry for an exact SHA-256 Version.
func (f fsys) readArchive(ctx context.Context, p, real string, off, want int64) ([]byte, execenv.Version, error) {
	res, err := f.w.p.cli.CopyFromContainer(ctx, f.w.id, client.CopyFromContainerOptions{SourcePath: real})
	if err != nil {
		return nil, "", f.notExist(ctx, real, err)
	}
	rc, pst := res.Content, res.Stat
	defer rc.Close()
	if pst.Mode.IsRegular() && pst.Size > contentHashMax {
		v := metaVersion(pst.Size, pst.Mtime)
		data, _, found, err := readTarFile(rc, path.Base(real), off, want, false, pst.Size)
		if err != nil {
			if cerr := ctx.Err(); cerr != nil {
				return nil, "", cerr
			}
			return nil, "", fmt.Errorf("docker: read %s: %w", p, err)
		}
		if !found {
			return nil, "", fmt.Errorf("docker: %s is not a regular file", p)
		}
		return data, v, nil
	}
	data, v, found, err := readTarFile(rc, path.Base(real), off, want, true, -1)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, "", cerr
		}
		return nil, "", fmt.Errorf("docker: read %s: %w", p, err)
	}
	if !found {
		return nil, "", fmt.Errorf("docker: %s is not a regular file", p)
	}
	return data, v, nil
}

func (f fsys) Stat(ctx context.Context, t execenv.Target) (execenv.Info, error) {
	st, real, err := f.statPath(ctx, t.Path)
	if err != nil {
		return execenv.Info{}, err
	}
	info := execenv.Info{Name: path.Base(t.Path), Size: st.Size, Mode: st.Mode, ModTime: st.Mtime, IsDir: st.Mode.IsDir()}
	if st.Mode.IsRegular() {
		if st.Size > contentHashMax {
			info.Version = metaVersion(st.Size, st.Mtime)
		} else {
			_, v, err := f.readArchive(ctx, t.Path, real, 0, 0)
			if err != nil {
				return execenv.Info{}, err
			}
			info.Version = v
		}
	}
	return info, nil
}

func (f fsys) Read(ctx context.Context, t execenv.Target, off, max int64) ([]byte, execenv.Version, error) {
	if off < 0 || max <= 0 {
		return nil, "", fmt.Errorf("docker: read off %d max %d", off, max)
	}
	st, real, err := f.statPath(ctx, t.Path)
	if err != nil {
		return nil, "", err
	}
	if st.Mode.IsDir() {
		return nil, "", fmt.Errorf("docker: %s is a directory", t.Path)
	}
	if st.Mode.IsRegular() && st.Size > contentHashMax && off >= st.Size {
		return nil, metaVersion(st.Size, st.Mtime), nil
	}
	return f.readArchive(ctx, t.Path, real, off, max)
}

// current is the version of the file at p, exists=false when there is none.
func (f fsys) current(ctx context.Context, p string) (execenv.Version, bool, error) {
	st, real, err := f.statPath(ctx, p)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if st.Mode.IsDir() {
		return "", false, fmt.Errorf("docker: %s is a directory", p)
	}
	if st.Mode.IsRegular() && st.Size > contentHashMax {
		return metaVersion(st.Size, st.Mtime), true, nil
	}
	_, v, err := f.readArchive(ctx, p, real, 0, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	return v, err == nil, err
}

func (f fsys) check(ctx context.Context, p string, g execenv.Guard) error {
	if g == execenv.Any() {
		return nil
	}
	cur, exists, err := f.current(ctx, p)
	if err != nil {
		return err
	}
	return g.Check(exists, cur)
}

func (f fsys) Write(ctx context.Context, t execenv.Target, data []byte, g execenv.Guard) (execenv.Version, error) {
	if err := f.check(ctx, t.Path, g); err != nil {
		return "", err
	}
	if data == nil {
		data = []byte{}
	}
	if err := execenv.CommitAround(ctx, func() error {
		r, err := f.w.p.sh(ctx, f.w.id, writeScript, data, t.Path)
		if err != nil {
			return err
		}
		if r.code != 0 {
			return fmt.Errorf("docker: write %s: %s", t.DisplayPath, bytes.TrimSpace(r.stderr))
		}
		return nil
	}); err != nil {
		return "", err
	}
	if int64(len(data)) > contentHashMax {
		st, _, err := f.statPath(ctx, t.Path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return "", fmt.Errorf("docker: write %s: file vanished before version stat", t.Path)
			}
			return "", err
		}
		return metaVersion(st.Size, st.Mtime), nil
	}
	return versionOf(data), nil
}

func (f fsys) Remove(ctx context.Context, t execenv.Target, g execenv.Guard) error {
	if g != execenv.Any() {
		if st, _, err := f.statPath(ctx, t.Path); err == nil && st.Mode.IsDir() {
			return fmt.Errorf("%w: a directory has no version", execenv.ErrVersionConflict)
		}
	}
	if err := f.check(ctx, t.Path, g); err != nil {
		return err
	}
	return execenv.CommitAround(ctx, func() error {
		r, err := f.w.p.sh(ctx, f.w.id, removeScript, nil, t.Path)
		if err != nil {
			return err
		}
		switch r.code {
		case 0:
			return nil
		case 3:
			return fmt.Errorf("docker: %s: %w", t.DisplayPath, fs.ErrNotExist)
		}
		return fmt.Errorf("docker: remove %s: %s", t.DisplayPath, bytes.TrimSpace(r.stderr))
	})
}

func (f fsys) Rename(ctx context.Context, src, dst execenv.Target, srcGuard, dstGuard execenv.Guard) error {
	_, srcRequireVer := srcGuard.Version()
	srcSt, _, err := f.statPath(ctx, src.Path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && srcRequireVer {
			return execenv.ErrVersionConflict
		}
		return err
	}
	if srcSt.Mode.IsDir() {
		if srcGuard != execenv.Any() {
			return fmt.Errorf("%w: a directory has no version", execenv.ErrVersionConflict)
		}
	} else if err := f.check(ctx, src.Path, srcGuard); err != nil {
		return err
	}
	if path.Clean(src.Path) == path.Clean(dst.Path) {
		if srcSt.Mode.IsDir() {
			if dstGuard != execenv.Any() {
				return execenv.ErrVersionConflict
			}
			return nil
		}
		return f.check(ctx, dst.Path, dstGuard)
	}
	if srcSt.Mode.IsDir() && strings.HasPrefix(path.Clean(dst.Path), path.Clean(src.Path)+"/") {
		return fmt.Errorf("docker: cannot rename directory %s into itself", src.DisplayPath)
	}
	if dstGuard != execenv.Any() {
		if dstSt, _, derr := f.statPath(ctx, dst.Path); derr == nil && dstSt.Mode.IsDir() {
			return execenv.ErrVersionConflict
		} else if derr != nil && !errors.Is(derr, fs.ErrNotExist) {
			return derr
		}
		if err := f.check(ctx, dst.Path, dstGuard); err != nil {
			return err
		}
	}
	noClobber := "0"
	if dstGuard == execenv.CreateIfAbsent() {
		noClobber = "1"
	}
	return execenv.CommitAround(ctx, func() error {
		r, err := f.w.p.sh(ctx, f.w.id, sandboxhelper.RenameScript, nil, src.Path, dst.Path, noClobber)
		if err != nil {
			return err
		}
		switch r.code {
		case 0:
			return nil
		case 3:
			return fmt.Errorf("docker: %s: %w", src.DisplayPath, fs.ErrNotExist)
		case 4:
			return execenv.ErrVersionConflict
		}
		return fmt.Errorf("docker: rename %s to %s: %s", src.DisplayPath, dst.DisplayPath, bytes.TrimSpace(r.stderr))
	})
}

func (f fsys) ReadDir(ctx context.Context, t execenv.Target) ([]execenv.Info, error) {
	r, err := f.w.p.sh(ctx, f.w.id, readDirScript, nil, t.Path)
	if err != nil {
		return nil, err
	}
	switch r.code {
	case 0:
	case 3:
		return nil, fmt.Errorf("docker: %s: %w", t.DisplayPath, fs.ErrNotExist)
	case 4:
		return nil, fmt.Errorf("docker: %s is not a directory", t.DisplayPath)
	default:
		return nil, fmt.Errorf("docker: list %s: %s", t.DisplayPath, bytes.TrimSpace(r.stderr))
	}
	if r.truncated {
		return nil, fmt.Errorf("docker: list %s: listing over %d bytes", t.DisplayPath, f.w.p.cfg.MaxOutputBytes)
	}
	var out []execenv.Info
	for rec := range bytes.SplitSeq(r.stdout, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		info, err := parseDirEntry(string(rec))
		if err != nil {
			return nil, fmt.Errorf("docker: list %s: %w", t.DisplayPath, err)
		}
		out = append(out, info)
	}
	slices.SortFunc(out, func(a, b execenv.Info) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// parseDirEntry reads "MODE SIZE MTIME NAME", MODE the raw hex st_mode.
func parseDirEntry(s string) (execenv.Info, error) {
	f := strings.SplitN(s, " ", 4)
	if len(f) != 4 {
		return execenv.Info{}, fmt.Errorf("entry %q", s)
	}
	raw, err1 := strconv.ParseUint(f[0], 16, 32)
	size, err2 := strconv.ParseInt(f[1], 10, 64)
	mtime, err3 := strconv.ParseInt(f[2], 10, 64)
	if err := errors.Join(err1, err2, err3); err != nil {
		return execenv.Info{}, fmt.Errorf("entry %q: %w", s, err)
	}
	mode := unixMode(uint32(raw))
	return execenv.Info{Name: f[3], Size: size, Mode: mode, ModTime: time.Unix(mtime, 0), IsDir: mode.IsDir()}, nil
}

// unixMode is a Linux st_mode as an fs.FileMode.
func unixMode(m uint32) fs.FileMode {
	mode := fs.FileMode(m & 0o777)
	switch m & 0o170000 {
	case 0o040000:
		mode |= fs.ModeDir
	case 0o120000:
		mode |= fs.ModeSymlink
	case 0o010000:
		mode |= fs.ModeNamedPipe
	case 0o140000:
		mode |= fs.ModeSocket
	case 0o020000:
		mode |= fs.ModeDevice | fs.ModeCharDevice
	case 0o060000:
		mode |= fs.ModeDevice
	}
	if m&0o4000 != 0 {
		mode |= fs.ModeSetuid
	}
	if m&0o2000 != 0 {
		mode |= fs.ModeSetgid
	}
	if m&0o1000 != 0 {
		mode |= fs.ModeSticky
	}
	return mode
}
