package fstool

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// Names of the file tools, as Claude Code names them.
const (
	ToolReadFile   = domain.ToolRead
	ToolWriteFile  = domain.ToolWrite
	ToolDeleteFile = domain.ToolDelete
	ToolEditFile   = domain.ToolEdit
)

// errNotNativePath refuses a resource reference where a tool takes only a
// native path of the environment.
var (
	errNotNativePath  = errors.New("this takes a native path of the environment, not a space:/ or attachment:/ reference")
	errNativeFSDenied = errors.New("this run does not have access to native environment paths; only space:/ or attachment:/ references are allowed")
	errSpaceFSDenied  = errors.New("this run does not have access to space:/ files")
)

// FSPerms returns the caller's effective filesystem permissions.
func FSPerms(sc toolrt.Scope, space toolbase.CloudSpace) domain.FSPerms {
	return domain.FSPermissions(sc.Selection, space != nil)
}

// ReadWorldImageBytes opens and reads a world-hosted reference image file
// under sc's path policy, enforcing maxBytes on both stat and read.
func ReadWorldImageBytes(ctx context.Context, sc toolrt.Scope, ref, path string, maxBytes int64) ([]byte, error) {
	f, unlock, err := openWorldFile(ctx, sc, path, toolrt.PathRead)
	if err != nil {
		return nil, fmt.Errorf("open reference image %q: %w", ref, err)
	}
	defer unlock()
	info, exists, err := f.stat(ctx)
	switch {
	case err != nil:
		return nil, fmt.Errorf("stat reference image %q: %w", ref, err)
	case !exists:
		return nil, f.notExist(ctx)
	case info.IsDir:
		return nil, domain.ReadDirError(f.t.DisplayPath)
	case info.Size > maxBytes:
		return nil, fmt.Errorf("reference image %q exceeds maximum size of %s", ref, toolbase.FormatBytes(maxBytes))
	}
	b, _, exists, err := f.readRaw(ctx)
	switch {
	case err != nil:
		return nil, fmt.Errorf("read reference image %q: %w", ref, err)
	case !exists:
		return nil, f.notExist(ctx)
	case int64(len(b)) > maxBytes:
		return nil, fmt.Errorf("reference image %q exceeds maximum size of %s", ref, toolbase.FormatBytes(maxBytes))
	}
	return b, nil
}

// worldPath is path as a native path of the World.
func worldPath(path string) (string, error) {
	p, err := resourceuri.Parse(path)
	switch {
	case err != nil:
		return "", err
	case p.Kind != resourceuri.KindPath:
		return "", errNotNativePath
	}
	return p.Path, nil
}

func worldFS(sc toolrt.Scope) (execenv.FS, error) {
	if !sc.PathPolicy.AllowsSpace(toolrt.PathSpaceWorld) {
		return nil, fmt.Errorf("%w: environment path access denied by run policy", toolrt.ErrPathDenied)
	}
	if !toolbase.HasWorld(sc.World) {
		return nil, domain.ErrNeedsWorld
	}
	return sc.World.FS(), nil
}

// worldFile is a resolved path of the call's World and the world's key.
type worldFile struct {
	owner      kernel.OwnerID
	fs         execenv.FS
	t          execenv.Target
	world      string
	policy     *toolrt.PathPolicy
	memRoot    *localroot.Root
	writeFence toolrt.WriteFenceToken
}

// openWorldFile resolves path, checks the run's PathPolicy for opKind, and
// takes its operation lock; the caller calls unlock. The key is read after
// Resolve, which opens a lazy world.
func openWorldFile(ctx context.Context, sc toolrt.Scope, path string, opKind toolrt.PathOp) (worldFile, func(), error) {
	fsys, err := worldFS(sc)
	if err != nil {
		return worldFile{}, nil, err
	}
	t, err := fsys.Resolve(ctx, path)
	if err != nil {
		return worldFile{}, nil, err
	}
	world := toolbase.WorldKey(sc.World)
	if err := sc.PathPolicy.CheckWorld(world, opKind, t.Path); err != nil {
		return worldFile{}, nil, err
	}
	f := worldFile{owner: sc.Owner, fs: fsys, t: t, world: world, policy: sc.PathPolicy}
	return f, lockFile(f.world, t.Path), nil
}

func (f worldFile) validateWrite(ctx context.Context, oldExists bool, oldSize int64, oldData, newData []byte) (string, error) {
	return f.policy.CheckWriteContent(ctx, toolrt.WriteValidation{
		Space:     toolrt.PathSpaceWorld,
		WorldKey:  f.world,
		Target:    f.t.Path,
		OldExists: oldExists,
		OldSize:   oldSize,
		OldData:   oldData,
		NewData:   newData,
	})
}

// state is a FileState of the file at version v.
func (f worldFile) state(v execenv.Version) *tool.FileState {
	return &tool.FileState{World: f.world, Path: domain.CleanPath(f.t.Path), Version: string(v)}
}

// witness is the baseline the model can see for the file.
func (f worldFile) witness(sc toolrt.Scope) (tool.FileState, error) {
	return domain.Witness(sc.Files, f.world, f.t.Path)
}

// stat describes the file; exists is false for a missing one.
func (f worldFile) stat(ctx context.Context) (info execenv.Info, exists bool, err error) {
	info, err = f.fs.Stat(ctx, f.t)
	if errors.Is(err, fs.ErrNotExist) {
		return execenv.Info{}, false, nil
	}
	return info, err == nil, err
}

// readRaw reads the whole file, up to MaxFileBytes+1 bytes, and its
// version; exists is false for a missing file.
func (f worldFile) readRaw(ctx context.Context) (b []byte, v execenv.Version, exists bool, err error) {
	b, v, err = execenv.ReadFile(ctx, f.fs, f.t, domain.MaxFileBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", false, nil
	}
	return b, v, err == nil, err
}

// notExist is the missing-file error: the working directory and a
// similarly named file of the same directory, when there is one.
func (f worldFile) notExist(ctx context.Context) error {
	cwd := "."
	if t, err := f.fs.Resolve(ctx, "."); err == nil {
		cwd = t.Path
	}
	dir := path.Dir(f.t.DisplayPath)
	suggestion := ""
	if t, err := f.fs.Resolve(ctx, dir); err == nil {
		if ents, err := f.fs.ReadDir(ctx, t); err == nil {
			names := make([]string, 0, len(ents))
			for _, e := range ents {
				names = append(names, e.Name)
			}
			if n := domain.SimilarName(path.Base(f.t.DisplayPath), names); n != "" {
				suggestion = path.Join(dir, n)
			}
		}
	}
	return domain.FileNotExistError(cwd, suggestion)
}

const attachmentWorldKey = "attachment"

// carryWitness propagates an existing read/write witness from src to dst after
// a single-file Move or Copy when the source still matches the witnessed
// version, enabling immediate Edit or Delete on dst without a redundant
// re-read. Unread or externally modified sources return nil without invoking
// resolveDst.
func carryWitness(owner kernel.OwnerID, files *tool.FileContext, srcWorld, srcPath, srcVersion, dstPath string, resolveDst func() (world, version string)) *tool.FileState {
	if files == nil || srcWorld == "" || srcVersion == "" || resolveDst == nil {
		return nil
	}
	prev, err := domain.Witness(files, srcWorld, srcPath)
	if err != nil || prev.Version != srcVersion {
		return nil
	}
	dstWorld, dstVersion := resolveDst()
	if dstWorld == "" || dstVersion == "" {
		return nil
	}
	cleanSrc := domain.CleanPath(srcPath)
	cleanDst := domain.CleanPath(dstPath)
	if seen := lookupSeen(owner, srcWorld, cleanSrc, prev.Version); seen != nil {
		recordSeen(owner, dstWorld, cleanDst, dstVersion, seen.Text)
	}
	return &tool.FileState{
		World:      dstWorld,
		Path:       cleanDst,
		Version:    dstVersion,
		ReadOffset: prev.ReadOffset,
		ReadLimit:  prev.ReadLimit,
		Truncated:  prev.Truncated,
	}
}

func spaceWorldKey(ctx context.Context, space toolbase.CloudSpace, owner kernel.OwnerID) string {
	if space == nil {
		return ""
	}
	id, err := space.SpaceID(ctx, owner)
	if err != nil || id == "" {
		return ""
	}
	return toolbase.CloudWorldKey(id)
}
