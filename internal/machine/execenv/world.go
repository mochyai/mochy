package execenv

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/machine/domain"
)

// world is an opened machine world. It holds only the handle, so it keeps
// working across holder moves and provider restarts.
type world struct {
	windows bool
	p       *Provider
	h       handle
	caps    execenv.Capabilities
	proto   domain.ProtocolVersion
}

func (w *world) Capabilities() execenv.Capabilities { return w.caps }
func (w *world) Ref() execenv.Ref                   { return w.h.ref() }

func (w *world) FS() execenv.FS {
	if !w.caps.FS {
		return unsupportedFS{}
	}
	return fsys{w}
}

func (w *world) Process() execenv.Process {
	if !w.caps.Process {
		return unsupportedProcess{}
	}
	return process{w}
}

func (w *world) call(ctx context.Context, kind string, req, out any, wait time.Duration) error {
	return w.p.call(ctx, w.h, kind, req, out, wait)
}

type fsys struct{ w *world }

// Resolve asks the machine, which follows the root's symlinks. Target.Path
// is the root-relative slash path the machine resolves again on every op.
func (f fsys) Resolve(ctx context.Context, p string) (execenv.Target, error) {
	var res resolveRes
	if err := f.w.call(ctx, opFSResolve, pathReq{World: f.w.h.world(), Path: p}, &res, 0); err != nil {
		return execenv.Target{}, err
	}
	return execenv.Target{Path: res.Path, DisplayPath: path.Clean(res.Path)}, nil
}

func infoOf(i info) execenv.Info {
	return execenv.Info{Name: i.Name, Size: i.Size, Mode: fs.FileMode(i.Mode), ModTime: time.Unix(0, i.ModUnix),
		IsDir: i.IsDir, Version: execenv.Version(i.Version)}
}

func (f fsys) Stat(ctx context.Context, t execenv.Target) (execenv.Info, error) {
	var res info
	if err := f.w.call(ctx, opFSStat, pathReq{World: f.w.h.world(), Path: t.Path}, &res, 0); err != nil {
		return execenv.Info{}, err
	}
	return infoOf(res), nil
}

func (f fsys) Read(ctx context.Context, t execenv.Target, off, max int64) ([]byte, execenv.Version, error) {
	if off < 0 || max <= 0 {
		return nil, "", fmt.Errorf("machine: read off %d max %d", off, max)
	}
	req := fsReadReq{World: f.w.h.world(), Path: t.Path, Off: off, Max: max}
	if max > defaultReadChunk {
		req.MaxChunk = min(max, maxReadChunk)
	}
	var res fsReadRes
	if err := f.w.call(ctx, opFSRead, req, &res, 0); err != nil {
		return nil, "", err
	}
	return res.Data, execenv.Version(res.Version), nil
}

// guardOf restates g for the wire; the far side runs the check.
func guardOf(g execenv.Guard) guard {
	if v, ok := g.Version(); ok {
		return guard{Kind: "version", Version: string(v)}
	}
	if g == execenv.CreateIfAbsent() {
		return guard{Kind: "absent"}
	}
	return guard{}
}

func (f fsys) Write(ctx context.Context, t execenv.Target, data []byte, g execenv.Guard) (execenv.Version, error) {
	var res fsWriteRes
	req := fsWriteReq{World: f.w.h.world(), Path: t.Path, Data: data, Guard: guardOf(g)}
	if err := f.w.call(ctx, opFSWrite, req, &res, 0); err != nil {
		return "", err
	}
	return execenv.Version(res.Version), nil
}

func (f fsys) Remove(ctx context.Context, t execenv.Target, g execenv.Guard) error {
	return f.w.call(ctx, opFSRemove, fsRemoveReq{World: f.w.h.world(), Path: t.Path, Guard: guardOf(g)}, nil, 0)
}

func (f fsys) ReadDir(ctx context.Context, t execenv.Target) ([]execenv.Info, error) {
	var res readDirRes
	if err := f.w.call(ctx, opFSReadDir, pathReq{World: f.w.h.world(), Path: t.Path}, &res, 0); err != nil {
		return nil, err
	}
	out := make([]execenv.Info, len(res.Entries))
	for i, e := range res.Entries {
		out[i] = infoOf(e)
	}
	return out, nil
}

// walkWait is how long one subtree walk may run on the machine; the host
// reserves a small margin before its deadline to return partial results
// with Truncated=true.
const walkWait = 5 * time.Minute

func (f fsys) Walk(ctx context.Context, t execenv.Target, spec execenv.WalkSpec) (execenv.WalkResult, error) {
	req := walkReq{
		World:            f.w.h.world(),
		Path:             t.Path,
		MatchRegex:       spec.MatchRegex,
		HashUpTo:         spec.HashUpTo,
		MaxMatches:       spec.MaxMatches,
		MaxBytes:         spec.MaxBytes,
		FailOnUnreadable: spec.FailOnUnreadable,
	}
	var res walkRes
	if err := f.w.call(ctx, opFSWalk, req, &res, walkWait); err != nil {
		return execenv.WalkResult{}, err
	}
	entries := make([]execenv.WalkEntry, len(res.Entries))
	for i, e := range res.Entries {
		entries[i] = execenv.WalkEntry{
			Rel:     e.Rel,
			Size:    e.Size,
			ModTime: time.Unix(0, e.ModUnix),
			SHA256:  e.SHA256,
		}
	}
	return execenv.WalkResult{Entries: entries, Truncated: res.Truncated}, nil
}

// grepWait is how long one search may run on the machine; a search the
// caller leaves is cancelled there.
const grepWait = 10 * time.Minute

var (
	_ execenv.Searcher = fsys{}
	_ execenv.Renamer  = fsys{}
)

func (f fsys) Extensions(context.Context) (execenv.FSExtensions, error) {
	ext := execenv.FSExtensions{Searcher: f, Renamer: f}
	if f.w.proto.AtLeast(domain.ProtoPut) {
		ext.Extractor = f
	}
	if f.w.proto.AtLeast(domain.ProtoGet) {
		ext.BatchReader = f
	}
	return ext, nil
}

// maxFallbackRenameBytes caps the file size moved via Read+Write+Remove when
// connected to a legacy daemon that predates fs.rename.
const maxFallbackRenameBytes int64 = 128 << 20

// Rename renames src to dst via fs.rename on daemons speaking protocol >= 1.5,
// and falls back to guarded Read + Write(dst, dstGuard) + Remove(src, srcGuard)
// on older daemons, cleaning up newly created dst if Remove fails.
func (f fsys) Rename(ctx context.Context, src, dst execenv.Target, srcGuard, dstGuard execenv.Guard) error {
	if f.w.proto.AtLeast(domain.ProtoRename) {
		req := fsRenameReq{
			World:    f.w.h.world(),
			Src:      src.Path,
			Dst:      dst.Path,
			SrcGuard: guardOf(srcGuard),
			DstGuard: guardOf(dstGuard),
		}
		return f.w.call(ctx, opFSRename, req, nil, 0)
	}
	return f.renameFallback(ctx, src, dst, srcGuard, dstGuard)
}

func (f fsys) renameFallback(ctx context.Context, src, dst execenv.Target, srcGuard, dstGuard execenv.Guard) error {
	_, srcRequireVer := srcGuard.Version()
	srcInfo, err := f.Stat(ctx, src)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && srcRequireVer {
			return execenv.ErrVersionConflict
		}
		return err
	}
	if path.Clean(src.Path) == path.Clean(dst.Path) {
		if srcInfo.IsDir {
			if srcGuard != execenv.Any() || dstGuard != execenv.Any() {
				return execenv.ErrVersionConflict
			}
			return nil
		}
		if err := srcGuard.Check(true, srcInfo.Version); err != nil {
			return err
		}
		return dstGuard.Check(true, srcInfo.Version)
	}
	if srcInfo.IsDir {
		if srcGuard != execenv.Any() {
			return execenv.ErrVersionConflict
		}
		return fmt.Errorf("%w: remote daemon predates fs.rename for directories", execenv.ErrUnsupported)
	}
	if err := srcGuard.Check(true, srcInfo.Version); err != nil {
		return err
	}
	dstInfo, derr := f.Stat(ctx, dst)
	dstExisted := false
	switch {
	case errors.Is(derr, fs.ErrNotExist):
		if gerr := dstGuard.Check(false, ""); gerr != nil {
			return gerr
		}
	case derr != nil:
		return derr
	case dstInfo.IsDir:
		if dstGuard != execenv.Any() {
			return execenv.ErrVersionConflict
		}
		return fmt.Errorf("machine: %s is a directory", dst.DisplayPath)
	default:
		dstExisted = true
		if gerr := dstGuard.Check(true, dstInfo.Version); gerr != nil {
			return gerr
		}
	}
	data, readVer, err := execenv.ReadFile(ctx, f, src, maxFallbackRenameBytes)
	if err != nil {
		return err
	}
	if int64(len(data)) > maxFallbackRenameBytes {
		return fmt.Errorf("machine: file %s exceeds legacy rename limit (%d bytes); upgrade daemon for fs.rename", src.DisplayPath, maxFallbackRenameBytes)
	}
	if err := srcGuard.Check(true, readVer); err != nil {
		return err
	}
	dstVer, err := f.Write(ctx, dst, data, dstGuard)
	if err != nil {
		return err
	}
	rmGuard := srcGuard
	if rmGuard == execenv.Any() {
		rmGuard = execenv.IfVersion(readVer)
	}
	if err := f.Remove(ctx, src, rmGuard); err != nil {
		if !dstExisted {
			cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if cerr := f.Remove(cleanCtx, dst, execenv.IfVersion(dstVer)); cerr != nil {
				slog.WarnContext(ctx, "machine: rename fallback failed to clean up destination copy",
					"dst", dst.DisplayPath, "err", cerr)
			}
		}
		return err
	}
	return nil
}

// Grep searches on the machine itself, never through its shell.
func (f fsys) Grep(ctx context.Context, q execenv.GrepQuery) (execenv.GrepResult, error) {
	req := grepReq{World: f.w.h.world(), Path: q.Path, Pattern: q.Pattern, Globs: q.Globs, Type: q.Type,
		Mode: string(q.Mode), IgnoreCase: q.IgnoreCase, Multiline: q.Multiline, LineNumbers: q.LineNumbers,
		Before: q.Before, After: q.After}
	var res grepRes
	if err := f.w.call(ctx, opFSGrep, req, &res, grepWait); err != nil {
		return execenv.GrepResult{}, err
	}
	return execenv.GrepResult{Output: string(res.Output), Truncated: res.Truncated}, nil
}

type unsupportedFS struct{}

func (unsupportedFS) Resolve(context.Context, string) (execenv.Target, error) {
	return execenv.Target{}, execenv.ErrUnsupported
}
func (unsupportedFS) Stat(context.Context, execenv.Target) (execenv.Info, error) {
	return execenv.Info{}, execenv.ErrUnsupported
}
func (unsupportedFS) Read(context.Context, execenv.Target, int64, int64) ([]byte, execenv.Version, error) {
	return nil, "", execenv.ErrUnsupported
}
func (unsupportedFS) Write(context.Context, execenv.Target, []byte, execenv.Guard) (execenv.Version, error) {
	return "", execenv.ErrUnsupported
}
func (unsupportedFS) Remove(context.Context, execenv.Target, execenv.Guard) error {
	return execenv.ErrUnsupported
}
func (unsupportedFS) ReadDir(context.Context, execenv.Target) ([]execenv.Info, error) {
	return nil, execenv.ErrUnsupported
}
func (unsupportedFS) Walk(context.Context, execenv.Target, execenv.WalkSpec) (execenv.WalkResult, error) {
	return execenv.WalkResult{}, execenv.ErrUnsupported
}
func (unsupportedFS) Extensions(context.Context) (execenv.FSExtensions, error) {
	return execenv.FSExtensions{}, nil
}
