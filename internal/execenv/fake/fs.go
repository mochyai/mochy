//go:build darwin || linux

package fake

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fsearch"
)

// view is an opened world; it holds only the Ref, so it works after the
// instance that opened it is gone.
type view struct {
	p   *Provisioner
	ref execenv.Ref
}

func (v *view) Capabilities() execenv.Capabilities {
	return execenv.Capabilities{FS: true, Process: true}
}
func (v *view) FS() execenv.FS           { return fsys{v} }
func (v *view) Process() execenv.Process { return process{v} }
func (v *view) Ref() execenv.Ref         { return v.ref }

type fsys struct{ v *view }

// root returns the world's root if the world is reachable.
func (f fsys) root() (string, error) {
	f.v.p.b.mu.Lock()
	defer f.v.p.b.mu.Unlock()
	w, err := f.v.p.b.lookup(f.v.ref)
	if err != nil {
		return "", err
	}
	return w.root, nil
}

func (f fsys) Resolve(ctx context.Context, path string) (execenv.Target, error) {
	root, err := f.root()
	if err != nil {
		return execenv.Target{}, err
	}
	return resolve(root, path)
}

// resolve joins a relative p to root and takes an absolute p as given, as
// the machine provider does; the OS follows symlinks. DisplayPath is
// relative inside the root and absolute outside it.
func resolve(root, p string) (execenv.Target, error) {
	full := filepath.Join(root, p)
	if filepath.IsAbs(p) {
		full = filepath.Clean(p)
	}
	if rel, err := filepath.Rel(root, full); err == nil && filepath.IsLocal(rel) {
		return execenv.Target{Path: full, DisplayPath: filepath.ToSlash(rel)}, nil
	}
	return execenv.Target{Path: full, DisplayPath: filepath.ToSlash(full)}, nil
}

// contentHashMax is the size ceiling for SHA-256 content versions, matching
// machine/hostexec. Regular files up to 256 KiB are hashed in full so
// same-size overwrites with restored mtime change version; larger files use
// an O(1) stat metadata version ("m:...") so Stat, guards, and sought Reads
// never scan the whole file. The "m:" prefix keeps the two version spaces
// disjoint.
const contentHashMax = 256 << 10

func versionOf(b []byte) execenv.Version {
	sum := sha256.Sum256(b)
	return execenv.Version(hex.EncodeToString(sum[:16]))
}

// metaVersion identifies a large regular file from its stat metadata without
// reading its bytes. Including ctime catches in-place same-size overwrites
// even when mtime is restored.
func metaVersion(fi fs.FileInfo) execenv.Version {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st != nil {
		return execenv.Version(fmt.Sprintf("m:%d:%d:%d:%d:%d",
			st.Dev, st.Ino, fi.Size(), fi.ModTime().UnixNano(), statCtimeNano(st)))
	}
	return execenv.Version(fmt.Sprintf("m:%d:%d", fi.Size(), fi.ModTime().UnixNano()))
}

// fileVersion returns the version of the file at path described by fi.
func fileVersion(path string, fi fs.FileInfo) (execenv.Version, error) {
	if fi.Mode().IsRegular() && fi.Size() > contentHashMax {
		return metaVersion(fi), nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return versionOf(b), nil
}

// current returns the version of the file at path, or exists=false.
func current(path string) (execenv.Version, bool, error) {
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	v, err := fileVersion(path, fi)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v, true, nil
}

func infoOf(fi fs.FileInfo) execenv.Info {
	return execenv.Info{Name: fi.Name(), Size: fi.Size(), Mode: fi.Mode(), ModTime: fi.ModTime(), IsDir: fi.IsDir()}
}

func (f fsys) Stat(ctx context.Context, t execenv.Target) (execenv.Info, error) {
	if _, err := f.root(); err != nil {
		return execenv.Info{}, err
	}
	fi, err := os.Stat(t.Path)
	if err != nil {
		return execenv.Info{}, err
	}
	info := infoOf(fi)
	if fi.Mode().IsRegular() {
		v, err := fileVersion(t.Path, fi)
		if err != nil {
			return execenv.Info{}, err
		}
		info.Version = v
	}
	return info, nil
}

func (f fsys) Read(ctx context.Context, t execenv.Target, off, max int64) ([]byte, execenv.Version, error) {
	if off < 0 || max <= 0 {
		return nil, "", fmt.Errorf("fake: read off %d max %d", off, max)
	}
	if _, err := f.root(); err != nil {
		return nil, "", err
	}
	file, err := os.Open(t.Path)
	if err != nil {
		return nil, "", err
	}
	defer file.Close()
	fi, err := file.Stat()
	if err != nil {
		return nil, "", err
	}
	if fi.Mode().IsRegular() && fi.Size() > contentHashMax {
		return readLarge(file, fi, off, min(max, readChunk))
	}
	b, err := io.ReadAll(file)
	if err != nil {
		return nil, "", err
	}
	v := versionOf(b)
	off = min(off, int64(len(b)))
	return b[off : off+min(max, readChunk, int64(len(b))-off)], v, nil
}

// readLarge serves a single bounded slice of a regular file over contentHashMax
// by reading directly at off and checking stat metadata before and after the
// read. If the file changes while the slice is read, it returns
// ErrVersionConflict rather than torn bytes.
func readLarge(f *os.File, fi fs.FileInfo, off, limit int64) ([]byte, execenv.Version, error) {
	v1 := metaVersion(fi)
	if off >= fi.Size() {
		return nil, v1, nil
	}
	want := min(limit, fi.Size()-off)
	buf := make([]byte, want)
	got, err := f.ReadAt(buf, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, "", err
	}
	fi2, err := f.Stat()
	if err != nil {
		return nil, "", err
	}
	v2 := metaVersion(fi2)
	if v2 != v1 || int64(got) != want {
		return nil, "", execenv.ErrVersionConflict
	}
	return buf[:got], v2, nil
}

// readChunk is the most one Read returns, as the machine provider's
// transfer chunk (machine/hostexec maxRead), so callers that read once
// instead of looping fail here too.
const readChunk = 128 << 10

// Write checks g and writes the file in place, as the machine provider
// does: through symlinks and hard links, keeping an existing file's mode.
func (f fsys) Write(ctx context.Context, t execenv.Target, data []byte, g execenv.Guard) (execenv.Version, error) {
	if _, err := f.root(); err != nil {
		return "", err
	}
	if err := checkGuard(t.Path, g); err != nil {
		return "", err
	}
	var ver execenv.Version
	if err := execenv.CommitAround(ctx, func() error {
		if err := os.MkdirAll(filepath.Dir(t.Path), 0o755); err != nil {
			return err
		}
		var err error
		ver, err = writeFile(t.Path, data)
		return err
	}); err != nil {
		return "", err
	}
	return ver, nil
}

func writeFile(path string, data []byte) (execenv.Version, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return "", err
	}
	var ver execenv.Version
	if int64(len(data)) <= contentHashMax {
		ver = versionOf(data)
	} else {
		fi, err := f.Stat()
		if err != nil {
			f.Close()
			return "", err
		}
		ver = metaVersion(fi)
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return ver, nil
}

func checkGuard(path string, g execenv.Guard) error {
	if g == execenv.Any() {
		return nil
	}
	cur, exists, err := current(path)
	if err != nil {
		return err
	}
	return g.Check(exists, cur)
}

// Remove deletes a file under g, or an empty directory under Any. A missing
// target under Any is an fs.ErrNotExist error.
func (f fsys) Remove(ctx context.Context, t execenv.Target, g execenv.Guard) error {
	if _, err := f.root(); err != nil {
		return err
	}
	fi, err := os.Lstat(t.Path)
	if err == nil && fi.IsDir() {
		if g != execenv.Any() {
			return execenv.ErrVersionConflict
		}
	} else if err := checkGuard(t.Path, g); err != nil {
		return err
	}
	return execenv.CommitAround(ctx, func() error {
		return os.Remove(t.Path)
	})
}

func (f fsys) ReadDir(ctx context.Context, t execenv.Target) ([]execenv.Info, error) {
	if _, err := f.root(); err != nil {
		return nil, err
	}
	ents, err := os.ReadDir(t.Path)
	if err != nil {
		return nil, err
	}
	out := make([]execenv.Info, 0, len(ents))
	for _, e := range ents {
		fi, err := e.Info()
		if err != nil {
			return nil, err
		}
		out = append(out, infoOf(fi))
	}
	return out, nil
}

var (
	_ execenv.Searcher = fsys{}
	_ execenv.Renamer  = fsys{}
)

func (f fsys) Rename(ctx context.Context, src, dst execenv.Target, srcGuard, dstGuard execenv.Guard) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := f.root(); err != nil {
		return err
	}
	_, srcRequireVer := srcGuard.Version()
	srcInfo, err := os.Lstat(src.Path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && srcRequireVer {
			return execenv.ErrVersionConflict
		}
		return err
	}
	if srcInfo.IsDir() {
		if srcGuard != execenv.Any() {
			return execenv.ErrVersionConflict
		}
	} else if err := checkGuard(src.Path, srcGuard); err != nil {
		return err
	}
	if filepath.Clean(src.Path) == filepath.Clean(dst.Path) {
		if srcInfo.IsDir() {
			if dstGuard != execenv.Any() {
				return execenv.ErrVersionConflict
			}
			return nil
		}
		return checkGuard(dst.Path, dstGuard)
	}
	if srcInfo.IsDir() {
		rel, rerr := filepath.Rel(src.Path, dst.Path)
		if rerr == nil && rel != "." && filepath.IsLocal(rel) {
			return fmt.Errorf("fake: cannot rename directory %s into itself", src.DisplayPath)
		}
	}
	dstInfo, err := os.Lstat(dst.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if gerr := dstGuard.Check(false, ""); gerr != nil {
			return gerr
		}
	case err != nil:
		return err
	case dstInfo.IsDir():
		if dstGuard != execenv.Any() {
			return execenv.ErrVersionConflict
		}
		if !srcInfo.IsDir() {
			return fmt.Errorf("fake: %s is a directory", dst.DisplayPath)
		}
	default:
		if srcInfo.IsDir() {
			if dstGuard != execenv.Any() {
				return execenv.ErrVersionConflict
			}
			return fmt.Errorf("fake: %s is not a directory", dst.DisplayPath)
		}
		if err := checkGuard(dst.Path, dstGuard); err != nil {
			return err
		}
	}
	return execenv.CommitAround(ctx, func() error {
		if err := os.MkdirAll(filepath.Dir(dst.Path), 0o755); err != nil {
			return err
		}
		if dstGuard == execenv.CreateIfAbsent() && !srcInfo.IsDir() {
			if err := os.Link(src.Path, dst.Path); err == nil {
				return os.Remove(src.Path)
			} else if errors.Is(err, fs.ErrExist) {
				return execenv.ErrVersionConflict
			}
		}
		return os.Rename(src.Path, dst.Path)
	})
}

const maxFakeGrepOutput = 2 << 20

func (f fsys) Grep(ctx context.Context, q execenv.GrepQuery) (execenv.GrepResult, error) {
	root, err := f.root()
	if err != nil {
		return execenv.GrepResult{}, err
	}
	targetPath := q.Path
	if targetPath == "" {
		targetPath = "."
	}
	t, err := resolve(root, targetPath)
	if err != nil {
		return execenv.GrepResult{}, err
	}
	display := filepath.ToSlash(filepath.Clean(targetPath))
	mode := fsearch.Mode(q.Mode)
	if mode == "" {
		mode = fsearch.ModeFiles
	}
	res, err := fsearch.Grep(ctx, fsearch.Query{
		Pattern:     q.Pattern,
		Root:        t.Path,
		Display:     display,
		Dir:         root,
		Globs:       q.Globs,
		Type:        q.Type,
		Mode:        mode,
		IgnoreCase:  q.IgnoreCase,
		Multiline:   q.Multiline,
		LineNumbers: q.LineNumbers,
		Before:      q.Before,
		After:       q.After,
	}, maxFakeGrepOutput)
	if err != nil {
		return execenv.GrepResult{}, err
	}
	return execenv.GrepResult{Output: res.Output, Truncated: res.Truncated}, nil
}
