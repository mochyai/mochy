//go:build darwin || linux || windows

// Package dirworld exposes a localroot.Root as a confined, FS-only
// execenv.World for hidden maintenance runs. It uses named fields only and
// implements Browser and FS.Extensions explicitly with zero runtime type
// assertions or anonymous execenv embeddings.
package dirworld

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
	"github.com/mochyai/mochy/internal/toolrt"
)

// Binder creates per-run confined execenv.Worlds over one shared localroot.Root.
type Binder struct {
	root *localroot.Root
}

// NewBinder returns a Binder over root.
func NewBinder(root *localroot.Root) *Binder {
	return &Binder{root: root}
}

// Bind returns an FS-only execenv.World bound to (owner, scopeID, runID,
// expectedEpoch, gardener).
func (b *Binder) Bind(owner kernel.OwnerID, scopeID string, runID kernel.RunID, expectedEpoch int64, gardener bool) execenv.World {
	return Bind(b.root, owner, scopeID, runID, expectedEpoch, gardener)
}

// Bind returns an FS-only execenv.World confined to root whose writes and
// removals verify epoch, reset-busy, and active maintenance slot under root's
// exclusive lock.
func Bind(root *localroot.Root, owner kernel.OwnerID, scopeID string, runID kernel.RunID, expectedEpoch int64, gardener bool) execenv.World {
	fence := localroot.FenceCheck{
		Owner:         owner,
		ScopeID:       scopeID,
		ExpectedEpoch: expectedEpoch,
		RunID:         runID,
		Gardener:      gardener,
	}
	return &world{root: root, fsys: &fsys{root: root, fence: fence}}
}

type world struct {
	root *localroot.Root
	fsys *fsys
}

var _ execenv.World = (*world)(nil)

func (w *world) Capabilities() execenv.Capabilities {
	return execenv.Capabilities{FS: true, Process: false}
}
func (w *world) FS() execenv.FS           { return w.fsys }
func (w *world) Process() execenv.Process { return nil }
func (w *world) Browser(context.Context) (execenv.Browser, error) {
	return nil, nil
}
func (w *world) Ref() execenv.Ref { return execenv.Ref{} }

type fsys struct {
	root  *localroot.Root
	fence localroot.FenceCheck
}

var _ execenv.FS = (*fsys)(nil)

func (f *fsys) Extensions(context.Context) (execenv.FSExtensions, error) {
	return execenv.FSExtensions{}, nil
}

func (f *fsys) Resolve(_ context.Context, raw string) (execenv.Target, error) {
	rel, err := f.resolveRel(raw, true)
	if err != nil {
		return execenv.Target{}, err
	}
	full := f.root.Dir()
	disp := "."
	if rel != "" {
		full = filepath.Join(full, filepath.FromSlash(rel))
		disp = rel
	}
	return execenv.Target{Path: full, DisplayPath: disp}, nil
}

func (f *fsys) resolveRel(raw string, allowRoot bool) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", execenv.ErrOutsideRoot
	}
	if raw == "" || raw == "." || raw == "./" {
		if allowRoot {
			return "", nil
		}
		return "", execenv.ErrOutsideRoot
	}
	var rel string
	if filepath.IsAbs(raw) || strings.HasPrefix(raw, "/") || strings.Contains(raw, ":\\") || strings.Contains(raw, ":/") {
		sub, ok := toolrt.RelUnderRoot(toolrt.PathSpaceWorld, filepath.ToSlash(raw), filepath.ToSlash(f.root.Dir()), true)
		if !ok {
			return "", execenv.ErrOutsideRoot
		}
		rel = sub
	} else {
		c := path.Clean(strings.ReplaceAll(raw, `\`, "/"))
		if c == "." {
			if allowRoot {
				return "", nil
			}
			return "", execenv.ErrOutsideRoot
		}
		if c == ".." || strings.HasPrefix(c, "../") {
			return "", execenv.ErrOutsideRoot
		}
		rel = c
	}
	if rel == "" {
		if allowRoot {
			return "", nil
		}
		return "", execenv.ErrOutsideRoot
	}
	clean, err := localroot.ScopedPath(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fs.ErrNotExist
		}
		return "", execenv.ErrOutsideRoot
	}
	return clean, nil
}

func (f *fsys) Stat(_ context.Context, t execenv.Target) (execenv.Info, error) {
	rel, err := f.resolveRel(t.Path, true)
	if err != nil {
		return execenv.Info{}, err
	}
	var info execenv.Info
	err = f.root.ReadWithRoot(func(rt *os.Root, exists bool) error {
		if !exists {
			return fs.ErrNotExist
		}
		if rel == "" {
			fi, serr := rt.Stat(".")
			if serr != nil {
				return serr
			}
			info = execenv.Info{Name: filepath.Base(f.root.Dir()), Mode: fi.Mode(), ModTime: fi.ModTime(), IsDir: true}
			return nil
		}
		fi, lerr := rt.Lstat(rel)
		if lerr != nil {
			return lerr
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fs.ErrNotExist
		}
		info = execenv.Info{Name: fi.Name(), Size: fi.Size(), Mode: fi.Mode(), ModTime: fi.ModTime(), IsDir: fi.IsDir()}
		if fi.Mode().IsRegular() {
			data, rerr := readFileInRoot(rt, rel)
			if rerr != nil {
				return rerr
			}
			info.Version = execenv.Version(localroot.SHA256Hex(data))
		}
		return nil
	})
	return info, err
}

func (f *fsys) Read(_ context.Context, t execenv.Target, off, maxBytes int64) ([]byte, execenv.Version, error) {
	rel, err := f.resolveRel(t.Path, false)
	if err != nil {
		return nil, "", err
	}
	var (
		out []byte
		ver execenv.Version
	)
	err = f.root.ReadWithRoot(func(rt *os.Root, exists bool) error {
		if !exists {
			return fs.ErrNotExist
		}
		data, rerr := readFileInRoot(rt, rel)
		if rerr != nil {
			return rerr
		}
		ver = execenv.Version(localroot.SHA256Hex(data))
		if off < 0 {
			off = 0
		}
		if off >= int64(len(data)) {
			out = nil
			return nil
		}
		end := int64(len(data))
		if maxBytes > 0 && off+maxBytes < end {
			end = off + maxBytes
		}
		out = data[off:end]
		return nil
	})
	return out, ver, err
}

func (f *fsys) Write(ctx context.Context, t execenv.Target, data []byte, g execenv.Guard) (execenv.Version, error) {
	rel, err := f.resolveRel(t.Path, false)
	if err != nil {
		return "", err
	}
	_, hasVer := g.Version()
	createOnly := !hasVer && g.Check(false, "") == nil && g.Check(true, "") != nil
	err = f.root.WriteFencedAtomic(ctx, rel, data, f.fence, func(rt *os.Root, cleanRel string) (bool, error) {
		curBytes, rerr := readFileInRoot(rt, cleanRel)
		var (
			exists bool
			curVer execenv.Version
		)
		switch {
		case errors.Is(rerr, fs.ErrNotExist):
			exists = false
		case rerr != nil:
			return false, rerr
		default:
			exists = true
			curVer = execenv.Version(localroot.SHA256Hex(curBytes))
		}
		return createOnly, g.Check(exists, curVer)
	})
	if errors.Is(err, localroot.ErrConflict) || errors.Is(err, localroot.ErrResetBusy) {
		return "", execenv.ErrVersionConflict
	}
	if err != nil {
		return "", err
	}
	return execenv.Version(localroot.SHA256Hex(data)), nil
}

func (f *fsys) Remove(ctx context.Context, t execenv.Target, g execenv.Guard) error {
	rel, err := f.resolveRel(t.Path, false)
	if err != nil {
		return err
	}
	err = f.root.RemoveFencedAtomic(ctx, rel, f.fence, func(rt *os.Root, cleanRel string) error {
		fi, lerr := rt.Lstat(cleanRel)
		if lerr != nil {
			if errors.Is(lerr, fs.ErrNotExist) {
				return g.Check(false, "")
			}
			return lerr
		}
		if fi.IsDir() {
			return execenv.ErrOutsideRoot
		}
		curBytes, rerr := readFileInRoot(rt, cleanRel)
		if rerr != nil {
			return rerr
		}
		return g.Check(true, execenv.Version(localroot.SHA256Hex(curBytes)))
	})
	if errors.Is(err, fs.ErrNotExist) {
		return g.Check(false, "")
	}
	if errors.Is(err, localroot.ErrConflict) || errors.Is(err, localroot.ErrResetBusy) {
		return execenv.ErrVersionConflict
	}
	return err
}

func (f *fsys) ReadDir(_ context.Context, t execenv.Target) ([]execenv.Info, error) {
	rel, err := f.resolveRel(t.Path, true)
	if err != nil {
		return nil, err
	}
	openRel := rel
	if openRel == "" {
		openRel = "."
	}
	var out []execenv.Info
	err = f.root.ReadWithRoot(func(rt *os.Root, exists bool) error {
		if !exists {
			if rel == "" {
				return nil
			}
			return fs.ErrNotExist
		}
		dh, oerr := rt.Open(openRel)
		if oerr != nil {
			return oerr
		}
		entries, rerr := dh.ReadDir(-1)
		cerr := dh.Close()
		if rerr != nil {
			return rerr
		}
		if cerr != nil {
			return cerr
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, ent := range entries {
			if strings.HasPrefix(ent.Name(), ".") {
				continue
			}
			child := ent.Name()
			if rel != "" {
				child = rel + "/" + child
			}
			fi, lerr := rt.Lstat(child)
			if lerr != nil || fi.Mode()&os.ModeSymlink != 0 {
				continue
			}
			out = append(out, execenv.Info{Name: fi.Name(), Size: fi.Size(), Mode: fi.Mode(), ModTime: fi.ModTime(), IsDir: fi.IsDir()})
		}
		return nil
	})
	return out, err
}

func (f *fsys) Walk(ctx context.Context, t execenv.Target, spec execenv.WalkSpec) (execenv.WalkResult, error) {
	rel, err := f.resolveRel(t.Path, true)
	if err != nil {
		return execenv.WalkResult{}, err
	}
	var regexps []*regexp.Regexp
	for _, pat := range spec.MatchRegex {
		re, rerr := regexp.Compile(pat)
		if rerr != nil {
			return execenv.WalkResult{}, rerr
		}
		regexps = append(regexps, re)
	}
	var res execenv.WalkResult
	err = f.root.ReadWithRoot(func(rt *os.Root, exists bool) error {
		if !exists {
			if rel == "" {
				return nil
			}
			return fs.ErrNotExist
		}
		base := rel
		if base == "" {
			base = "."
		}
		var (
			usedBytes int64
			walk      func(cur string) error
		)
		walk = func(cur string) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			dh, oerr := rt.Open(cur)
			if oerr != nil {
				if spec.FailOnUnreadable || cur == base {
					return oerr
				}
				return nil
			}
			entries, rerr := dh.ReadDir(-1)
			cerr := dh.Close()
			if rerr != nil {
				if spec.FailOnUnreadable || cur == base {
					return rerr
				}
				return nil
			}
			if cerr != nil {
				return cerr
			}
			sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
			for _, ent := range entries {
				if strings.HasPrefix(ent.Name(), ".") {
					continue
				}
				child := ent.Name()
				if cur != "." {
					child = cur + "/" + child
				}
				fi, lerr := rt.Lstat(child)
				if lerr != nil || fi.Mode()&os.ModeSymlink != 0 {
					continue
				}
				if fi.IsDir() {
					if err := walk(child); err != nil {
						return err
					}
					if res.Truncated {
						return nil
					}
					continue
				}
				if !fi.Mode().IsRegular() {
					continue
				}
				entryRel := child
				if rel != "" {
					entryRel = strings.TrimPrefix(child, rel+"/")
				}
				if len(regexps) > 0 {
					matched := false
					for _, re := range regexps {
						if re.MatchString(entryRel) {
							matched = true
							break
						}
					}
					if !matched {
						continue
					}
				}
				est := int64(64 + len(entryRel))
				if (spec.MaxMatches > 0 && len(res.Entries) >= spec.MaxMatches) || (spec.MaxBytes > 0 && usedBytes+est > spec.MaxBytes) {
					res.Truncated = true
					return nil
				}
				usedBytes += est
				res.Entries = append(res.Entries, execenv.WalkEntry{Rel: entryRel, Size: fi.Size(), ModTime: fi.ModTime()})
			}
			return nil
		}
		return walk(base)
	})
	return res, err
}

func readFileInRoot(rt *os.Root, rel string) ([]byte, error) {
	fh, err := localroot.OpenFileNoFollow(rt, rel, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	fi, err := fh.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, execenv.ErrOutsideRoot
	}
	return io.ReadAll(fh)
}
