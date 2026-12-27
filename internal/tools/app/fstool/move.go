package fstool

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"strings"
	"time"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func moveDesc(hasSpace bool) string {
	if hasSpace {
		return `Moves or renames a file or directory within the active environment or within File Space. Moving a space:/ entry preserves its file ID and conversation references.
To move between the active environment and File Space, use Copy, verify the destination, then delete the source.`
	}
	return "Moves or renames a file or directory within the active environment."
}

// MoveOutput is Move's structured JSON result.
type MoveOutput struct {
	Source         string `json:"source"`
	Dest           string `json:"dest"`
	MovedFiles     int    `json:"moved_files"`
	IsDir          bool   `json:"is_dir,omitempty"`
	CreatedEnvID   string `json:"created_env_id,omitempty"`
	CreatedEnvInfo string `json:"created_env_info,omitempty"`
}

func populateMoveCreated(w execenv.World, out *MoveOutput) {
	if c := envapp.CreatedIn(w); c != nil {
		out.CreatedEnvID = c.ID
		out.CreatedEnvInfo = domain.CreatedEnv{ID: c.ID, WorkDir: c.WorkDir, Image: c.Image}.Info()
	}
}

type moveArgs struct {
	Source    string `json:"source"`
	Dest      string `json:"dest"`
	Overwrite bool   `json:"overwrite,omitempty"`
}

func moveTool(cloud toolbase.CloudSpace, clock kernel.Clock) toolrt.Tool {
	hasSpace := cloud != nil
	srcDesc := "Source file or directory path in the active environment."
	dstDesc := "Destination path in the active environment."
	if hasSpace {
		srcDesc = "Source file or directory path in the active environment or space:/<path>."
		dstDesc = "Destination path in the same target (active environment or space:/<path>) as source."
	}
	return fileTool{
		info: toolbase.Info(domain.ToolMove, moveDesc(hasSpace), map[string]*llm.ParameterInfo{
			"source":    toolbase.Str(srcDesc),
			"dest":      toolbase.Str(dstDesc),
			"overwrite": toolbase.Boolean("Allow replacing a regular file (default false)."),
		}, "source", "dest"),
		traits: tool.Traits{
			Idempotent:     tool.No,
			Yieldable:      tool.No,
			ConcurrentSafe: tool.No,
			Group:          toolbase.GroupFS,
			Needs:          tool.Needs{},
		},
		run: textOnly(func(ctx context.Context, sc toolrt.Scope, args string) (string, *tool.FileState, error) {
			var a moveArgs
			if err := toolbase.Decode(args, &a); err != nil {
				return "", nil, err
			}
			if strings.TrimSpace(a.Source) == "" {
				return "", nil, errors.New("source is required")
			}
			if strings.TrimSpace(a.Dest) == "" {
				return "", nil, errors.New("dest is required")
			}
			srcRef, err := resourceuri.Parse(a.Source)
			if err != nil {
				return "", nil, err
			}
			dstRef, err := resourceuri.Parse(a.Dest)
			if err != nil {
				return "", nil, err
			}
			if srcRef.Kind == resourceuri.KindAttachment || dstRef.Kind == resourceuri.KindAttachment {
				if cloud == nil {
					return "", nil, fmt.Errorf("%s:/ references are immutable and cannot be moved; use %s to copy an attachment to the active environment", resourceuri.SchemeAttachment, domain.ToolCopy)
				}
				return "", nil, fmt.Errorf("%s:/ references are immutable and cannot be moved; use %s to copy an attachment to space:/ or the active environment", resourceuri.SchemeAttachment, domain.ToolCopy)
			}
			if srcRef.Kind != dstRef.Kind {
				if cloud == nil {
					return "", nil, errCloudUnavailable
				}
				return "", nil, fmt.Errorf("to move between the active environment and File Space, use %s, verify the destination, then use %s on the source", domain.ToolCopy, domain.ToolDelete)
			}
			perms := FSPerms(sc, cloud)
			var (
				out   MoveOutput
				state *tool.FileState
			)
			if srcRef.Kind == resourceuri.KindSpace {
				if cloud == nil {
					return "", nil, errCloudUnavailable
				}
				if !perms.AllowSpaceFS {
					return "", nil, errSpaceFSDenied
				}
				out, state, err = moveSpace(ctx, cloud, sc, a, srcRef, dstRef)
			} else {
				if !perms.AllowNativeFS {
					return "", nil, errNativeFSDenied
				}
				out, state, err = moveWorld(ctx, sc, a, clock)
			}
			if err != nil {
				return "", nil, err
			}
			text, err := resultJSON(out)
			return text, state, err
		}),
	}
}

const maxMoveFallbackBytes int64 = 128 << 20

func moveWorld(ctx context.Context, sc toolrt.Scope, a moveArgs, clock kernel.Clock) (MoveOutput, *tool.FileState, error) {
	fsys, err := worldFS(sc)
	if err != nil {
		return MoveOutput{}, nil, err
	}
	srcT, err := fsys.Resolve(ctx, a.Source)
	if err != nil {
		return MoveOutput{}, nil, err
	}
	wKey := toolbase.WorldKey(sc.World)
	if err := sc.PathPolicy.CheckWorld(wKey, toolrt.PathWrite, srcT.Path); err != nil {
		return MoveOutput{}, nil, err
	}
	if err := sc.PathPolicy.CheckWorldSubtreeWrite(wKey, srcT.Path); err != nil {
		return MoveOutput{}, nil, err
	}
	srcInfo, err := fsys.Stat(ctx, srcT)
	if err != nil {
		return MoveOutput{}, nil, fmt.Errorf("stat %s: %w", a.Source, err)
	}
	dstT, err := fsys.Resolve(ctx, a.Dest)
	if err != nil {
		return MoveOutput{}, nil, err
	}
	if !srcInfo.IsDir {
		if strings.HasSuffix(a.Dest, "/") {
			dstT = child(dstT, path.Base(srcT.Path))
		} else if dstInfo, derr := fsys.Stat(ctx, dstT); derr == nil && dstInfo.IsDir {
			dstT = child(dstT, path.Base(srcT.Path))
		} else if derr != nil && !errors.Is(derr, fs.ErrNotExist) {
			return MoveOutput{}, nil, fmt.Errorf("stat %s: %w", a.Dest, derr)
		}
	}
	if err := sc.PathPolicy.CheckWorld(wKey, toolrt.PathWrite, dstT.Path); err != nil {
		return MoveOutput{}, nil, err
	}
	if err := sc.PathPolicy.CheckWorldSubtreeWrite(wKey, dstT.Path); err != nil {
		return MoveOutput{}, nil, err
	}
	finish := func(srcVer execenv.Version, resolveDstVer func() string) (MoveOutput, *tool.FileState, error) {
		out := MoveOutput{Source: srcT.DisplayPath, Dest: dstT.DisplayPath, MovedFiles: 1, IsDir: srcInfo.IsDir}
		populateMoveCreated(sc.World, &out)
		var state *tool.FileState
		if !srcInfo.IsDir {
			state = carryWitness(sc.Owner, sc.Files, wKey, srcT.Path, string(srcVer), dstT.Path, func() (string, string) {
				return wKey, resolveDstVer()
			})
		}
		return out, state, nil
	}
	if path.Clean(srcT.Path) == path.Clean(dstT.Path) {
		return finish(srcInfo.Version, func() string { return string(srcInfo.Version) })
	}
	srcGuard := execenv.Any()
	if !srcInfo.IsDir && srcInfo.Version != "" {
		srcGuard = execenv.IfVersion(srcInfo.Version)
	}
	dstGuard := execenv.CreateIfAbsent()
	if a.Overwrite {
		dstGuard = execenv.Any()
	}

	ext, err := fsys.Extensions(ctx)
	if err != nil {
		return MoveOutput{}, nil, fmt.Errorf("move %s to %s: %w", srcT.DisplayPath, dstT.DisplayPath, err)
	}
	if ext.Renamer != nil {
		err = ext.Renamer.Rename(ctx, srcT, dstT, srcGuard, dstGuard)
		if err == nil {
			return finish(srcInfo.Version, func() string {
				if di, serr := fsys.Stat(ctx, dstT); serr == nil && di.Version != "" {
					return string(di.Version)
				}
				return string(srcInfo.Version)
			})
		}
		if !errors.Is(err, execenv.ErrUnsupported) {
			if errors.Is(err, execenv.ErrVersionConflict) {
				if !a.Overwrite {
					return MoveOutput{}, nil, fmt.Errorf("cannot move %s to %s: destination already exists or source changed concurrently (pass overwrite: true to replace an existing file)", srcT.DisplayPath, dstT.DisplayPath)
				}
				return MoveOutput{}, nil, fmt.Errorf("cannot move %s to %s: source changed concurrently", srcT.DisplayPath, dstT.DisplayPath)
			}
			return MoveOutput{}, nil, fmt.Errorf("move %s to %s: %w", srcT.DisplayPath, dstT.DisplayPath, err)
		}
	}
	// Fallback when the environment's FS lacks Renamer or returns ErrUnsupported.
	if srcInfo.IsDir {
		return MoveOutput{}, nil, fmt.Errorf("directory move is not supported by this environment; use %s and remove the source once verified", domain.ToolCopy)
	}
	dstExisted := false
	if dstInfo, derr := fsys.Stat(ctx, dstT); derr == nil {
		if dstInfo.IsDir {
			return MoveOutput{}, nil, fmt.Errorf("cannot overwrite directory %s with file %s", dstT.DisplayPath, srcT.DisplayPath)
		}
		if !a.Overwrite {
			return MoveOutput{}, nil, fmt.Errorf("destination %s already exists (pass overwrite: true to replace it)", dstT.DisplayPath)
		}
		dstExisted = true
	} else if !errors.Is(derr, fs.ErrNotExist) {
		return MoveOutput{}, nil, fmt.Errorf("stat %s: %w", dstT.DisplayPath, derr)
	}
	data, readVer, err := execenv.ReadFile(ctx, fsys, srcT, maxMoveFallbackBytes)
	if err != nil {
		return MoveOutput{}, nil, fmt.Errorf("read %s: %w", srcT.DisplayPath, err)
	}
	if int64(len(data)) > maxMoveFallbackBytes {
		return MoveOutput{}, nil, fmt.Errorf("file %s is too large for fallback move (%d bytes)", srcT.DisplayPath, len(data))
	}
	if err := srcGuard.Check(true, readVer); err != nil {
		return MoveOutput{}, nil, fmt.Errorf("cannot move %s: source changed concurrently", srcT.DisplayPath)
	}
	dstVer, err := fsys.Write(ctx, dstT, data, dstGuard)
	if err != nil {
		if errors.Is(err, execenv.ErrVersionConflict) {
			return MoveOutput{}, nil, fmt.Errorf("destination %s already exists (pass overwrite: true to replace it)", dstT.DisplayPath)
		}
		return MoveOutput{}, nil, fmt.Errorf("write %s: %w", dstT.DisplayPath, err)
	}
	rmGuard := srcGuard
	if rmGuard == execenv.Any() {
		rmGuard = execenv.IfVersion(readVer)
	}
	if err := fsys.Remove(ctx, srcT, rmGuard); err != nil {
		if !dstExisted {
			cleanCtx, cancel := kernel.ClockTimeout(context.WithoutCancel(ctx), clock, 5*time.Second)
			defer cancel()
			if cerr := fsys.Remove(cleanCtx, dstT, execenv.IfVersion(dstVer)); cerr != nil {
				slog.WarnContext(ctx, "tools: Move fallback failed to clean up destination copy",
					"dst", dstT.DisplayPath, "err", cerr)
			}
		}
		return MoveOutput{}, nil, fmt.Errorf("remove source %s after copy: %w", srcT.DisplayPath, err)
	}
	return finish(readVer, func() string { return string(dstVer) })
}

func moveSpace(ctx context.Context, space toolbase.CloudSpace, sc toolrt.Scope, a moveArgs, srcRef, dstRef resourceuri.Parsed) (MoveOutput, *tool.FileState, error) {
	if isAgentsPath(srcRef.Path) || isAgentsPath(dstRef.Path) {
		return MoveOutput{}, nil, fmt.Errorf("%w: moving files or directories into or out of space:/.agents/ is not permitted", toolrt.ErrPathDenied)
	}
	if !srcRef.Dir {
		srcPath, err := filesdomain.ParsePath(srcRef.Path)
		if err != nil {
			return MoveOutput{}, nil, err
		}
		if srcEntry, serr := space.Stat(ctx, sc.Owner, srcPath); serr == nil {
			if err := sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, srcPath.String()); err != nil {
				return MoveOutput{}, nil, err
			}
			if err := sc.PathPolicy.CheckSubtreeWrite(toolrt.PathSpaceCloud, srcPath.String()); err != nil {
				return MoveOutput{}, nil, err
			}
			var dstPath filesdomain.Path
			if dstRef.Dir {
				dstPath, err = filesdomain.ParsePath(domain.JoinCloud(dstRef.Path, srcPath.Base()))
			} else {
				dstPath, err = filesdomain.ParsePath(dstRef.Path)
			}
			if err != nil {
				return MoveOutput{}, nil, err
			}
			if isAgentsPath(dstPath.String()) {
				return MoveOutput{}, nil, fmt.Errorf("%w: moving into space:/.agents/ is not permitted", toolrt.ErrPathDenied)
			}
			if err := sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, dstPath.String()); err != nil {
				return MoveOutput{}, nil, err
			}
			if err := sc.PathPolicy.CheckSubtreeWrite(toolrt.PathSpaceCloud, dstPath.String()); err != nil {
				return MoveOutput{}, nil, err
			}
			srcURI := resourceuri.FormatSpace(srcPath.String())
			dstURI := resourceuri.FormatSpace(dstPath.String())
			carry := func(tok filesdomain.EntryToken) *tool.FileState {
				sw := spaceWorldKey(ctx, space, sc.Owner)
				return carryWitness(sc.Owner, sc.Files, sw, srcPath.String(), string(srcEntry.Token), dstPath.String(), func() (string, string) {
					return sw, string(tok)
				})
			}
			if srcPath == dstPath {
				return MoveOutput{Source: srcURI, Dest: dstURI, MovedFiles: 1}, carry(srcEntry.Token), nil
			}
			var existingDst *filesdomain.EntryView
			if dstEntry, derr := space.Stat(ctx, sc.Owner, dstPath); derr == nil {
				if !a.Overwrite {
					return MoveOutput{}, nil, fmt.Errorf("cannot move %s to %s: destination already exists (set overwrite: true to replace)", srcURI, dstURI)
				}
				existingDst = &dstEntry
			} else if !errors.Is(derr, filesdomain.ErrNotFound) {
				return MoveOutput{}, nil, fmt.Errorf("stat %s: %w", dstURI, derr)
			}
			check := sc.PathPolicy.CheckCommitFunc(toolrt.WriteCommit{Space: toolrt.PathSpaceCloud, Target: dstPath.String()})
			opts := filesapp.MoveOptions{
				Expected:  srcEntry.Token,
				Overwrite: a.Overwrite,
			}
			if existingDst != nil {
				opts.ExpectedDst = existingDst.Token
			}
			moved, err := space.MoveEntryWithOptions(ctx, sc.Owner, srcPath, dstPath, opts, check)
			if err != nil {
				if isDeleteConfirmErr(err) {
					return MoveOutput{}, nil, fmt.Errorf("cannot overwrite %s: file is actively referenced by conversation history; ask the user to confirm deletion in File Space (%w)", dstURI, err)
				}
				if errors.Is(err, filesdomain.ErrVersionConflict) {
					return MoveOutput{}, nil, fmt.Errorf("cannot move %s to %s: destination already exists or source changed concurrently", srcURI, dstURI)
				}
				return MoveOutput{}, nil, fmt.Errorf("move %s to %s: %w", srcURI, dstURI, err)
			}
			return MoveOutput{Source: srcURI, Dest: dstURI, MovedFiles: 1}, carry(moved.Token), nil
		} else if !errors.Is(serr, filesdomain.ErrNotFound) {
			return MoveOutput{}, nil, fmt.Errorf("stat %s: %w", a.Source, serr)
		}
	}

	// Directory move in space:/.
	srcDir, err := filesdomain.ParseDir(srcRef.Path)
	if err != nil {
		return MoveOutput{}, nil, err
	}
	if srcDir.IsRoot() {
		return MoveOutput{}, nil, errors.New("cannot move the space:/ root directory")
	}
	dstDir, err := filesdomain.ParseDir(dstRef.Path)
	if err != nil {
		return MoveOutput{}, nil, err
	}
	if dstDir.IsRoot() {
		return MoveOutput{}, nil, errors.New("destination for a directory move cannot be the space:/ root")
	}
	if dstDir.String() == srcDir.String() || strings.HasPrefix(dstDir.String(), srcDir.String()+"/") {
		return MoveOutput{}, nil, fmt.Errorf("cannot move directory %s into itself (%s)", a.Source, a.Dest)
	}
	if err := sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, srcDir.String()); err != nil {
		return MoveOutput{}, nil, err
	}
	if err := sc.PathPolicy.CheckSubtreeWrite(toolrt.PathSpaceCloud, srcDir.String()); err != nil {
		return MoveOutput{}, nil, err
	}
	if err := sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, dstDir.String()); err != nil {
		return MoveOutput{}, nil, err
	}
	if err := sc.PathPolicy.CheckSubtreeWrite(toolrt.PathSpaceCloud, dstDir.String()); err != nil {
		return MoveOutput{}, nil, err
	}

	found := false
	if err := space.Walk(ctx, sc.Owner, srcDir, func(e filesdomain.EntryView) error {
		if isAgentsPath(e.Path.String()) {
			return fmt.Errorf("%w: moving space:/.agents/ entries is not permitted", toolrt.ErrPathDenied)
		}
		if err := sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, e.Path.String()); err != nil {
			return err
		}
		rel := domain.PullRel(srcDir.String(), e.Path.String())
		dp, perr := filesdomain.ParsePath(domain.JoinCloud(dstDir.String(), rel))
		if perr != nil {
			return perr
		}
		if isAgentsPath(dp.String()) {
			return fmt.Errorf("%w: moving into space:/.agents/ is not permitted", toolrt.ErrPathDenied)
		}
		if err := sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, dp.String()); err != nil {
			return err
		}
		found = true
		return nil
	}); err != nil {
		return MoveOutput{}, nil, err
	}
	if !found {
		return MoveOutput{}, nil, fmt.Errorf("%s: %w", a.Source, filesdomain.ErrNotFound)
	}

	srcURI := resourceuri.FormatSpace(srcDir.String() + "/")
	dstURI := resourceuri.FormatSpace(dstDir.String() + "/")
	check := sc.PathPolicy.CheckCommitFunc(toolrt.WriteCommit{Space: toolrt.PathSpaceCloud, Target: dstDir.String()})
	n, err := space.MoveTree(ctx, sc.Owner, srcDir, dstDir, check)
	if err != nil {
		if errors.Is(err, filesdomain.ErrVersionConflict) {
			return MoveOutput{}, nil, fmt.Errorf("cannot move %s to %s: destination conflict", srcURI, dstURI)
		}
		return MoveOutput{}, nil, fmt.Errorf("move %s to %s: %w", srcURI, dstURI, err)
	}
	return MoveOutput{Source: srcURI, Dest: dstURI, MovedFiles: n, IsDir: true}, nil, nil
}
