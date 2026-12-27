package docker

import (
	"bytes"
	"context"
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

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
)

// fsys is a container's files, read through the daemon's archive API and
// written in place by a helper command. Paths are not confined: a relative
// path starts at the work dir, an absolute one is used as given.
type fsys struct{ w *world }

var _ execenv.Renamer = fsys{}

func (f fsys) Extensions(context.Context) (execenv.FSExtensions, error) {
	return execenv.FSExtensions{
		Searcher:  f,
		Renamer:   f,
		Archiver:  f,
		Extractor: f,
	}, nil
}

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
	return posix.ResolvePath(root, p), nil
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

// readArchive streams the regular file at real (resolved from p), capturing
// only bytes in [off, off+want). It derives the version strategy from
// CopyFromContainer's PathStat: files over posix.ContentHashMax use metadata
// Version with tar-header size validation and stop early once the slice is
// read; smaller files hash the full entry for an exact SHA-256 Version.
func (f fsys) readArchive(ctx context.Context, p, real string, off, want int64) ([]byte, execenv.Version, error) {
	res, err := f.w.p.cli.CopyFromContainer(ctx, f.w.id, client.CopyFromContainerOptions{SourcePath: real})
	if err != nil {
		return nil, "", f.notExist(ctx, real, err)
	}
	rc, pst := res.Content, res.Stat
	defer rc.Close()
	if pst.Mode.IsRegular() && pst.Size > posix.ContentHashMax {
		v := posix.MetaVersion(pst.Size, pst.Mtime)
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
		if st.Size > posix.ContentHashMax {
			info.Version = posix.MetaVersion(st.Size, st.Mtime)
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

func (f fsys) Read(ctx context.Context, t execenv.Target, off, maxBytes int64) ([]byte, execenv.Version, error) {
	if off < 0 || maxBytes <= 0 {
		return nil, "", fmt.Errorf("docker: read off %d max %d", off, maxBytes)
	}
	st, real, err := f.statPath(ctx, t.Path)
	if err != nil {
		return nil, "", err
	}
	if st.Mode.IsDir() {
		return nil, "", fmt.Errorf("docker: %s is a directory", t.Path)
	}
	if st.Mode.IsRegular() && st.Size > posix.ContentHashMax && off >= st.Size {
		return nil, posix.MetaVersion(st.Size, st.Mtime), nil
	}
	return f.readArchive(ctx, t.Path, real, off, maxBytes)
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
	if st.Mode.IsRegular() && st.Size > posix.ContentHashMax {
		return posix.MetaVersion(st.Size, st.Mtime), true, nil
	}
	_, v, err := f.readArchive(ctx, p, real, 0, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	return v, err == nil, err
}

func (f fsys) check(ctx context.Context, p string, g execenv.Guard) error {
	return posix.CheckGuard(g, func() (execenv.Version, bool, error) {
		return f.current(ctx, p)
	})
}

func (f fsys) Write(ctx context.Context, t execenv.Target, data []byte, g execenv.Guard) (execenv.Version, error) {
	if err := f.check(ctx, t.Path, g); err != nil {
		return "", err
	}
	if data == nil {
		data = []byte{}
	}
	r, err := f.w.p.sh(ctx, f.w.id, writeScript, data, t.Path)
	if err != nil {
		return "", err
	}
	if r.Code != 0 {
		return "", fmt.Errorf("docker: write %s: %s", t.DisplayPath, bytes.TrimSpace(r.Stderr))
	}
	if int64(len(data)) > posix.ContentHashMax {
		st, _, err := f.statPath(ctx, t.Path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return "", fmt.Errorf("docker: write %s: file vanished before version stat", t.Path)
			}
			return "", err
		}
		return posix.MetaVersion(st.Size, st.Mtime), nil
	}
	return posix.VersionOf(data), nil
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
	r, err := f.w.p.sh(ctx, f.w.id, posix.RemoveScript, nil, t.Path)
	if err != nil {
		return err
	}
	switch r.Code {
	case 0:
		return nil
	case 3:
		return fmt.Errorf("docker: %s: %w", t.DisplayPath, fs.ErrNotExist)
	}
	return fmt.Errorf("docker: remove %s: %s", t.DisplayPath, bytes.TrimSpace(r.Stderr))
}

func (f fsys) Rename(ctx context.Context, src, dst execenv.Target, srcGuard, dstGuard execenv.Guard) error {
	return posix.Rename("docker", src, dst, srcGuard, dstGuard,
		func(p string) (bool, error) {
			st, _, err := f.statPath(ctx, p)
			return st.Mode.IsDir(), err
		},
		func(p string, g execenv.Guard) error { return f.check(ctx, p, g) },
		func(srcPath, dstPath, noClobber string) (posix.ExecResult, error) {
			return f.w.p.sh(ctx, f.w.id, sandboxhelper.RenameScript, nil, srcPath, dstPath, noClobber)
		},
	)
}

func (f fsys) ReadDir(ctx context.Context, t execenv.Target) ([]execenv.Info, error) {
	r, err := f.w.p.sh(ctx, f.w.id, readDirScript, nil, t.Path)
	if err != nil {
		return nil, err
	}
	switch r.Code {
	case 0:
	case 3:
		return nil, fmt.Errorf("docker: %s: %w", t.DisplayPath, fs.ErrNotExist)
	case 4:
		return nil, fmt.Errorf("docker: %s is not a directory", t.DisplayPath)
	default:
		return nil, fmt.Errorf("docker: list %s: %s", t.DisplayPath, bytes.TrimSpace(r.Stderr))
	}
	if r.Truncated {
		return nil, fmt.Errorf("docker: list %s: listing over %d bytes", t.DisplayPath, f.w.p.cfg.MaxOutputBytes)
	}
	var out []execenv.Info
	for rec := range bytes.SplitSeq(r.Stdout, []byte{0}) {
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
