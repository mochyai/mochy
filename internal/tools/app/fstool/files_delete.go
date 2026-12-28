package fstool

import (
	"context"
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/execenv"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

type deleteArgs struct {
	FilePath  string `json:"file_path"`
	Recursive bool   `json:"recursive,omitempty"`
}

func deleteDesc(hasSpace bool) string {
	target := "the active environment."
	dirRule := ""
	if hasSpace {
		target = "the active environment or File Space."
		dirRule = "\n- To delete a directory, use recursive: true on a space:/ path. Files referenced by conversations require user confirmation in File Space."
	}
	return "Deletes a file from " + target + `

Usage:
- For a single file, a Read, Edit, or Write of the file must remain in the current context. If the file changed since then, Delete fails; Read it again first.` + dirRule
}

func deleteFile(cloud toolbase.CloudSpace, memRoot *localroot.Root) toolrt.Tool {
	hasSpace := cloud != nil
	filePathDesc := "Absolute path in the active environment."
	params := map[string]*llm.ParameterInfo{
		"file_path": toolbase.Str(filePathDesc),
	}
	if hasSpace {
		params["file_path"] = toolbase.Str("Absolute path in the active environment or a space:/ path.")
		params["recursive"] = toolbase.Boolean("Delete a space:/ directory and its contents (default false; space:/ only).")
	}
	return fileTool{
		info: toolbase.Info(ToolDeleteFile, deleteDesc(hasSpace), params, "file_path"),
		traits: tool.Traits{
			Idempotent:     tool.No,
			Yieldable:      tool.No,
			ConcurrentSafe: tool.No,
			Group:          toolbase.GroupFS,
			Needs:          tool.Needs{},
		},
		run: func(ctx context.Context, sc toolrt.Scope, args string) (fileOutput, *tool.FileState, error) {
			var a deleteArgs
			if err := toolbase.Decode(args, &a); err != nil {
				return fileOutput{}, nil, err
			}
			if a.FilePath == "" {
				return fileOutput{}, nil, domain.ErrNoFilePath
			}
			ref, err := resourceuri.Parse(a.FilePath)
			if err != nil {
				return fileOutput{}, nil, err
			}
			if ref.Kind == resourceuri.KindAttachment {
				if cloud == nil {
					return fileOutput{}, nil, errors.New("an attachment:/ reference is read-only and cannot be deleted")
				}
				return fileOutput{}, nil, errors.New("an attachment:/ reference cannot be deleted; delete the file in space:/ instead")
			}
			perms := FSPerms(sc, cloud)
			if ref.Kind == resourceuri.KindSpace {
				if cloud == nil {
					return fileOutput{}, nil, errCloudUnavailable
				}
				if !perms.AllowSpaceFS {
					return fileOutput{}, nil, errSpaceFSDenied
				}
				if a.Recursive || ref.Dir {
					return deleteCloudDir(ctx, cloud, sc, a.FilePath, ref, a.Recursive)
				}
				return deleteCloud(ctx, cloud, sc, a.FilePath, ref)
			}
			if !perms.AllowNativeFS {
				return fileOutput{}, nil, errNativeFSDenied
			}
			if a.Recursive {
				if cloud == nil {
					return fileOutput{}, nil, errors.New("recursive Delete is not supported in the active environment; delete a single file or use exec_command")
				}
				return fileOutput{}, nil, errors.New("recursive Delete is only supported for space:/ directories; in the active environment delete a single file or use exec_command")
			}
			f, ctx, _, exists, unlock, err := openWritable(ctx, sc, ref.Path, memRoot)
			if err != nil {
				return fileOutput{}, nil, err
			}
			defer unlock()
			return f.remove(ctx, sc, exists)
		},
	}
}

func (f worldFile) remove(ctx context.Context, sc toolrt.Scope, exists bool) (fileOutput, *tool.FileState, error) {
	if !exists {
		return fileOutput{}, nil, f.notExist(ctx)
	}
	w, err := f.witness(sc)
	if err != nil {
		return fileOutput{}, nil, err
	}
	if f.memRoot != nil && f.writeFence.LocalPermit {
		if rel, inside, overlaps := f.memRoot.MatchesHostPath(f.t.Path); overlaps {
			if !inside {
				return fileOutput{}, nil, fmt.Errorf("%w: cannot remove managed root or ancestor", toolrt.ErrPathDenied)
			}
			permit, perr := f.memRoot.OpenPermit(ctx, localroot.PermitRemove, rel, localroot.FenceCheck{
				Owner:         f.owner,
				ScopeID:       f.writeFence.ScopeID,
				ExpectedEpoch: f.writeFence.Epoch,
				RunID:         kernel.RunID(f.writeFence.SlotHolder),
				Gardener:      f.writeFence.Gardener,
			})
			if perr != nil {
				return fileOutput{}, nil, fmt.Errorf("%w: %v", toolrt.ErrPathDenied, perr)
			}
			defer permit.Close()
			ctx = localroot.WithPermit(ctx, permit.ID())
		}
	}
	err = f.fs.Remove(ctx, f.t, execenv.IfVersion(execenv.Version(w.Version)))
	switch {
	case err == nil:
		f.policy.NotifyWrite(ctx, toolrt.WriteCommit{Space: toolrt.PathSpaceWorld, WorldKey: f.world, Target: f.t.Path})
		s := f.state("")
		s.Invalid = true
		return fileOutput{
			text:    "File deleted successfully: " + f.t.DisplayPath,
			display: tool.EncodeDisplay(domain.DisplayKeyDelete, domain.NewDeleteDisplay(f.t.DisplayPath, false, 1), tool.MaxDisplayBytes),
		}, s, nil
	case conflict(err):
		return fileOutput{}, nil, errModified
	case errors.Is(err, toolrt.ErrPathDenied):
		return fileOutput{}, nil, err
	}
	s := f.state("")
	s.Invalid = true
	ncErr := &domain.NotConfirmedError{Delete: true, Path: f.t.DisplayPath, Err: err}
	return fileOutput{}, s, ncErr
}

func deleteCloud(ctx context.Context, space toolbase.CloudSpace, sc toolrt.Scope, display string, ref resourceuri.Parsed) (fileOutput, *tool.FileState, error) {
	ctx, err := beginCloudWriteFence(ctx, sc, display, ref)
	if err != nil {
		return fileOutput{}, nil, err
	}
	f, unlock, err := openCloudFile(ctx, space, sc, display, ref, false)
	if err != nil {
		return fileOutput{}, nil, err
	}
	defer unlock()
	v, exists, err := f.stat(ctx)
	if err != nil {
		return fileOutput{}, nil, err
	}
	if !exists {
		return fileOutput{}, nil, f.notExist()
	}
	w, err := f.witness(sc)
	if err != nil {
		return fileOutput{}, nil, err
	}
	if w.Version != string(v.Token) {
		return fileOutput{}, nil, errModified
	}
	check := f.policy.CheckCommitFunc(toolrt.WriteCommit{Space: toolrt.PathSpaceCloud, Target: f.path.String()})
	err = f.space.DeleteEntryWithImpact(ctx, f.owner, f.path, filesdomain.EntryToken(w.Version), false, "", check)
	switch {
	case err == nil:
		s := f.state("")
		s.Invalid = true
		return fileOutput{
			text:    "File deleted successfully: " + f.display,
			display: tool.EncodeDisplay(domain.DisplayKeyDelete, domain.NewDeleteDisplay(f.display, false, 1), tool.MaxDisplayBytes),
		}, s, nil
	case isDeleteConfirmErr(err):
		return fileOutput{}, nil, fmt.Errorf("cannot delete %s: file is actively referenced by conversation history; ask the user to confirm deletion in File Space (%w)", f.display, err)
	case errors.Is(err, filesdomain.ErrVersionConflict), errors.Is(err, filesdomain.ErrNotFound):
		return fileOutput{}, nil, errModified
	case cloudPutRefused(err):
		return fileOutput{}, nil, err
	}
	s := f.state("")
	s.Invalid = true
	ncErr := &domain.NotConfirmedError{Delete: true, Path: f.display, Err: err}
	return fileOutput{}, s, ncErr
}

func deleteCloudDir(ctx context.Context, space toolbase.CloudSpace, sc toolrt.Scope, display string, ref resourceuri.Parsed, recursive bool) (fileOutput, *tool.FileState, error) {
	if !recursive {
		return fileOutput{}, nil, fmt.Errorf("%s is a directory; pass recursive: true to delete a directory in space:/", display)
	}
	dir, err := filesdomain.ParseDir(ref.Path)
	if err != nil {
		return fileOutput{}, nil, err
	}
	if dir.IsRoot() {
		return fileOutput{}, nil, errors.New("cannot recursively delete the space:/ root directory")
	}
	if isAgentsPath(dir.String()) {
		return fileOutput{}, nil, fmt.Errorf("%w: recursive deletion under space:/.agents/ is not permitted", toolrt.ErrPathDenied)
	}
	if err := sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, dir.String()); err != nil {
		return fileOutput{}, nil, err
	}
	if err := sc.PathPolicy.CheckSubtreeWrite(toolrt.PathSpaceCloud, dir.String()); err != nil {
		return fileOutput{}, nil, err
	}
	// Verify every descendant path passes PathPolicy before deleting.
	if err := space.Walk(ctx, sc.Owner, dir, func(e filesdomain.EntryView) error {
		return sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, e.Path.String())
	}); err != nil {
		return fileOutput{}, nil, err
	}
	check := sc.PathPolicy.CheckCommitFunc(toolrt.WriteCommit{Space: toolrt.PathSpaceCloud, Target: dir.String()})
	n, err := space.DeleteTreeWithImpact(ctx, sc.Owner, dir, false, "", check)
	if isDeleteConfirmErr(err) {
		return fileOutput{}, nil, fmt.Errorf("cannot delete %s: one or more files are actively referenced by conversation history; ask the user to confirm deletion in File Space (%w)", resourceuri.FormatSpace(dir.String()+"/"), err)
	}
	if err != nil {
		return fileOutput{}, nil, err
	}
	target := resourceuri.FormatSpace(dir.String() + "/")
	return fileOutput{
		text:    fmt.Sprintf("Directory deleted successfully: %s (%d files)", target, n),
		display: tool.EncodeDisplay(domain.DisplayKeyDelete, domain.NewDeleteDisplay(target, true, n), tool.MaxDisplayBytes),
	}, nil, nil
}
