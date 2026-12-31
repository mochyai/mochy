package fstool

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

type writeArgs struct {
	FilePath string `json:"file_path"`
	Content  string `json:"content"`
}

// errAttachmentWrite refuses an attachment reference in Write or Edit: an
// attachment never changes.
var errAttachmentWrite = errors.New("an attachment:/ reference cannot be written; write a space:/ reference or a native path")

// writeRef reads the file_path of Write or Edit: a space reference, or a
// native path of the World.
func writeRef(path string) (resourceuri.Parsed, error) {
	ref, err := resourceuri.Parse(path)
	if err == nil && ref.Kind == resourceuri.KindAttachment {
		err = errAttachmentWrite
	}
	return ref, err
}

// conflict reports a write the guard refused: the file changed, or went
// away, after the version the write was based on.
func conflict(err error) bool {
	return errors.Is(err, execenv.ErrVersionConflict) || errors.Is(err, fs.ErrNotExist)
}

// put writes data under g and records the text written. A write that may
// have landed but was not confirmed returns a NotConfirmedError with an
// Invalid state, which voids every earlier baseline of the file.
func (f worldFile) put(ctx context.Context, data []byte, g execenv.Guard, create bool) (*tool.FileState, error) {
	if f.memRoot != nil && f.writeFence.LocalPermit {
		rel, inside, overlaps := f.memRoot.MatchesHostPath(f.t.Path)
		if overlaps {
			if !inside {
				return nil, fmt.Errorf("%w: cannot write managed root or ancestor", toolrt.ErrPathDenied)
			}
			permit, err := f.memRoot.OpenPermit(ctx, localroot.PermitWrite, rel, localroot.FenceCheck{
				Owner:         f.owner,
				ScopeID:       f.writeFence.ScopeID,
				ExpectedEpoch: f.writeFence.Epoch,
				RunID:         kernel.RunID(f.writeFence.SlotHolder),
				Gardener:      f.writeFence.Gardener,
			})
			if err != nil {
				return nil, fmt.Errorf("%w: %v", toolrt.ErrPathDenied, err)
			}
			defer permit.Close()
			ctx = localroot.WithPermit(ctx, permit.ID())
		}
	}
	v, err := f.fs.Write(ctx, f.t, data, g)
	switch {
	case err == nil:
		f.saw(v, domain.NormalizeText(string(data)))
		f.policy.NotifyWrite(ctx, toolrt.WriteCommit{Space: toolrt.PathSpaceWorld, WorldKey: f.world, Target: f.t.Path})
		return f.state(v), nil
	case conflict(err), errors.Is(err, toolrt.ErrPathDenied):
		// A definite refusal: nothing landed, earlier baselines stand.
		return nil, err
	}
	s := f.state("")
	s.Invalid = true
	return s, &domain.NotConfirmedError{Create: create, Path: f.t.DisplayPath, Err: err}
}

func writeDesc(hasSpace bool) string {
	target := "the active environment."
	if hasSpace {
		target = "the active environment or File Space."
	}
	return "Writes a file to " + target + `

Usage:
- Creates the file and any missing parent directories, or overwrites the existing file.
- If the last Read of an existing file was truncated, or if the file changed on disk since your last baseline in context, Write fails; Read it again (or use Edit) first.
- Prefer the Edit tool for modifying existing files — it only sends the diff. Only use this tool to create new files or for complete rewrites.
- NEVER create documentation files (*.md) or README files unless explicitly requested by the User.
- Only use emojis if the user explicitly requests it. Avoid writing emojis to files unless asked.`
}

// writeFile creates or overwrites a file. Because an unread overwrite binds to
// the version observed during execution, replaying an adopted Write after a
// crash whose result was not recorded could overwrite a later external edit, so
// Write is not idempotent.
func writeFile(cloud toolbase.CloudSpace, memRoot *localroot.Root) toolrt.Tool {
	hasSpace := cloud != nil
	filePathDesc := "Absolute path in the active environment to the file to write."
	if hasSpace {
		filePathDesc = "Absolute path in the active environment or a space:/ path to the file to write."
	}
	return fileTool{
		info: toolbase.Info(ToolWriteFile, writeDesc(hasSpace), map[string]*llm.ParameterInfo{
			"file_path": toolbase.Str(filePathDesc),
			"content":   toolbase.Str("The content to write to the file"),
		}, "file_path", "content"),
		traits: tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No, Group: toolbase.GroupFS, Needs: tool.Needs{}},
		run: textOnly(func(ctx context.Context, sc toolrt.Scope, args string) (string, *tool.FileState, error) {
			var a writeArgs
			if err := toolbase.Decode(args, &a); err != nil {
				return "", nil, err
			}
			if a.FilePath == "" {
				return "", nil, domain.ErrNoFilePath
			}
			ref, err := writeRef(a.FilePath)
			if err != nil {
				return "", nil, err
			}
			perms := FSPerms(sc, cloud)
			if ref.Kind == resourceuri.KindSpace {
				if cloud == nil {
					return "", nil, errCloudUnavailable
				}
				if !perms.AllowSpaceFS {
					return "", nil, errSpaceFSDenied
				}
				return writeCloud(ctx, cloud, sc, a.FilePath, ref, domain.NormalizeText(a.Content))
			}
			if !perms.AllowNativeFS {
				return "", nil, errNativeFSDenied
			}
			f, ctx, info, exists, unlock, err := openWritable(ctx, sc, ref.Path, memRoot)
			if err != nil {
				return "", nil, err
			}
			defer unlock()
			return f.write(ctx, sc, info, exists, domain.NormalizeText(a.Content))
		}),
	}
}

// openWritable resolves a World path for Write, Edit, or Delete, refuses a
// directory, binds any initiation-time write fence BEFORE Stat, and returns
// what Stat found.
func openWritable(ctx context.Context, sc toolrt.Scope, filePath string, memRoot *localroot.Root) (worldFile, context.Context, execenv.Info, bool, func(), error) {
	if filePath == "" {
		return worldFile{}, ctx, execenv.Info{}, false, nil, domain.ErrNoFilePath
	}
	f, unlock, err := openWorldFile(ctx, sc, filePath, toolrt.PathWrite)
	if err != nil {
		return worldFile{}, ctx, execenv.Info{}, false, nil, err
	}
	f.memRoot = memRoot
	var wf toolrt.WriteFenceToken
	ctx, wf, err = f.policy.BeginWriteFence(ctx, toolrt.WriteValidation{
		Space:    toolrt.PathSpaceWorld,
		WorldKey: f.world,
		Target:   f.t.Path,
	})
	if err != nil {
		unlock()
		return worldFile{}, ctx, execenv.Info{}, false, nil, err
	}
	f.writeFence = wf
	info, exists, err := f.stat(ctx)
	if err == nil && exists && info.IsDir {
		err = domain.DirError(f.t.DisplayPath)
	}
	if err != nil {
		unlock()
		return worldFile{}, ctx, execenv.Info{}, false, nil, err
	}
	return f, ctx, info, exists, unlock, nil
}

// errModified refuses a write whose file moved past the model's baseline.
var errModified = fmt.Errorf("%w %s", domain.ErrModifiedSinceRead, domain.ChangesNotShown)

// isNonTextWriteTarget reports an existing file whose path or content requires
// an explicit Read baseline before full-file Write may overwrite it (images,
// UTF-16, or binary files).
func isNonTextWriteTarget(p string, raw []byte) bool {
	return toolbase.IsImagePath(p, raw) || domain.IsUTF16(raw) || domain.IsBinary(raw)
}

// write creates a missing file with LF endings, or replaces an existing one
// guarded by its current version and keeping its CRLF. An existing baseline in
// context must match the file's current version and must not come from a
// truncated or unconfirmed state; without a baseline, only regular text files
// within MaxFileBytes may be overwritten. Content that differs only in line
// endings is unchanged.
func (f worldFile) write(ctx context.Context, sc toolrt.Scope, info execenv.Info, exists bool, content string) (string, *tool.FileState, error) {
	if !exists {
		warn, err := f.validateWrite(ctx, false, 0, nil, []byte(content))
		if err != nil {
			return "", nil, err
		}
		s, err := f.put(ctx, []byte(content), execenv.CreateIfAbsent(), true)
		if conflict(err) {
			return "", nil, errModified
		}
		if err != nil {
			return "", s, err
		}
		return withNotice("File created successfully at: "+f.t.DisplayPath+domain.FileStateCurrent, warn), s, nil
	}
	w, hasBaseline, err := domain.WriteWitness(sc.Files, f.world, f.t.Path)
	switch {
	case err != nil:
		return "", nil, err
	case hasBaseline && w.Version != string(info.Version):
		return "", nil, errModified
	case !hasBaseline && info.Size > domain.MaxFileBytes:
		return "", nil, domain.ErrNotRead
	}
	expected := info.Version
	oldSize := info.Size
	data := content
	var cur []byte
	if info.Size <= domain.MaxFileBytes {
		var v execenv.Version
		cur, v, exists, err = f.readRaw(ctx)
		switch {
		case err != nil:
			return "", nil, err
		case !exists:
			return "", nil, errModified
		case hasBaseline && w.Version != string(v):
			return "", nil, errModified
		case !hasBaseline && (int64(len(cur)) > domain.MaxFileBytes || isNonTextWriteTarget(f.t.Path, cur)):
			return "", nil, domain.ErrNotRead
		}
		expected = v
		oldSize = int64(len(cur))
		if oldSize <= domain.MaxFileBytes {
			if domain.NormalizeText(string(cur)) == content {
				var st *tool.FileState
				if !hasBaseline {
					f.saw(v, content)
					st = f.state(v)
				}
				return domain.NoChangesText(f.t.DisplayPath), st, nil
			}
			data = domain.WithLineEndings(string(cur), content)
		} else {
			cur = nil
		}
	}
	warn, err := f.validateWrite(ctx, true, oldSize, cur, []byte(data))
	if err != nil {
		return "", nil, err
	}
	s, err := f.put(ctx, []byte(data), execenv.IfVersion(expected), false)
	if conflict(err) {
		return "", nil, errModified
	}
	if err != nil {
		return "", s, err
	}
	return withNotice("The file "+f.t.DisplayPath+" has been updated successfully."+domain.FileStateCurrent, warn), s, nil
}
