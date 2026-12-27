package fstool

import (
	"context"
	"errors"
	"strings"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func editDesc(hasSpace bool) string {
	target := "in a file in the active environment."
	if hasSpace {
		target = "in a file in the active environment or File Space."
	}
	return "Perform exact string replacements " + target + `
- Prefer reading a file first when you are unsure of its exact text; if you already have a baseline in context and the file changed on disk since then, the edit still applies when old_string matches, and the result shows the external changes.
- When editing text from Read tool output, ensure you preserve the exact indentation (tabs/spaces) as it appears AFTER the line number prefix. The line number prefix format is: line number + tab. Everything after that is the actual file content to match. Never include any part of the line number prefix in the old_string or new_string.
- The edit will FAIL if old_string is not unique in the file. Either provide a larger string with more surrounding context to make it unique or use replace_all to change every instance of old_string.
- Use replace_all for renaming variables or replacing all occurrences of a string.`
}

type editArgs struct {
	FilePath   string `json:"file_path"`
	OldString  string `json:"old_string"`
	NewString  string `json:"new_string"`
	ReplaceAll bool   `json:"replace_all"`
}

// editFile replaces text in a file the model has a baseline of. The write
// holds only if the file is still the version the edit was computed from; a
// replay after a write whose commit was lost would apply the replacement a
// second time whenever new_string still contains old_string, so it is not
// idempotent.
func editFile(cloud toolbase.CloudSpace, memRoot *localroot.Root) toolrt.Tool {
	hasSpace := cloud != nil
	filePathDesc := "Absolute path in the active environment to the file to modify."
	if hasSpace {
		filePathDesc = "Absolute path in the active environment or a space:/ path to the file to modify."
	}
	return fileTool{
		info: toolbase.Info(ToolEditFile, editDesc(hasSpace), map[string]*llm.ParameterInfo{
			"file_path":   toolbase.Str(filePathDesc),
			"old_string":  toolbase.Str("The text to replace"),
			"new_string":  toolbase.Str("The replacement text (must differ from old_string)"),
			"replace_all": toolbase.Boolean("Replace all occurrences (default false)"),
		}, "file_path", "old_string", "new_string"),
		traits: tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No, Group: toolbase.GroupFS, Needs: tool.Needs{}},
		run: textOnly(func(ctx context.Context, sc toolrt.Scope, args string) (string, *tool.FileState, error) {
			var a editArgs
			if err := toolbase.Decode(args, &a); err != nil {
				return "", nil, err
			}
			if a.FilePath != "" && a.OldString == a.NewString {
				return "", nil, domain.ErrEditNoop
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
				return editCloud(ctx, cloud, sc, a, ref)
			}
			if !perms.AllowNativeFS {
				return "", nil, errNativeFSDenied
			}
			f, ctx, info, exists, unlock, err := openWritable(ctx, sc, ref.Path, memRoot)
			if err != nil {
				return "", nil, err
			}
			defer unlock()
			switch {
			case !exists && a.OldString != "":
				return "", nil, f.notExist(ctx)
			case !exists:
				return f.create(ctx, a)
			case info.Size > domain.MaxFileBytes:
				return "", nil, domain.EditTooLargeError(info.Size)
			}
			return f.edit(ctx, sc, a)
		}),
	}
}

// create writes new_string to a missing file.
func (f worldFile) create(ctx context.Context, a editArgs) (string, *tool.FileState, error) {
	warn, err := f.validateWrite(ctx, false, 0, nil, []byte(a.NewString))
	if err != nil {
		return "", nil, err
	}
	s, err := f.put(ctx, []byte(a.NewString), execenv.CreateIfAbsent(), true)
	if conflict(err) {
		return "", nil, errModified
	}
	if err != nil {
		return "", s, err
	}
	return withNotice(editedText(f.t.DisplayPath, false, ""), warn), s, nil
}

// edit applies a to the file's current content. When the model already holds a
// baseline in context and the file moved past it, the edit still applies where
// old_string matches and reports the external changes when the baseline text is
// known (910e189 edit_file.go:132-170, file_cache.go:127-146). When no baseline
// exists in context, no external-change notice is shown. The write is guarded
// by the version read here, so a change during the edit is refused. The file
// keeps its CRLF; an empty old_string fills a blank file.
func (f worldFile) edit(ctx context.Context, sc toolrt.Scope, a editArgs) (string, *tool.FileState, error) {
	raw, v, exists, err := f.readRaw(ctx)
	switch {
	case err != nil:
		return "", nil, err
	case !exists:
		return "", nil, f.notExist(ctx)
	case int64(len(raw)) > domain.MaxFileBytes:
		return "", nil, domain.EditTooLargeError(int64(len(raw)))
	case domain.IsUTF16(raw):
		return "", nil, domain.EditUTF16Error(f.t.DisplayPath)
	case domain.IsBinary(raw):
		return "", nil, domain.EditBinaryError(f.t.DisplayPath)
	}
	content := domain.NormalizeText(string(raw))
	if a.OldString == "" && strings.TrimSpace(content) != "" {
		return "", nil, domain.ErrFileExists
	}
	w, hasBaseline, err := domain.EditWitness(sc.Files, f.world, f.t.Path)
	if err != nil {
		return "", nil, err
	}
	notice := ""
	if hasBaseline && w.Version != string(v) {
		notice = domain.ChangedNotice(f.seenAt(w.Version), content)
	}
	out := a.NewString
	if a.OldString != "" {
		req := domain.EditRequest{Path: f.t.DisplayPath, Old: a.OldString, New: a.NewString, All: a.ReplaceAll}
		if out, err = domain.Replace(content, req); err != nil {
			var ee *domain.EditError
			if errors.As(err, &ee) {
				ee.Notice = notice
			}
			return "", nil, err
		}
		if out == content {
			var st *tool.FileState
			if !hasBaseline {
				f.saw(v, content)
				st = f.state(v)
			}
			return withNotice(domain.NoChangesText(f.t.DisplayPath), notice), st, nil
		}
		out = domain.WithLineEndings(string(raw), out)
	}
	warn, err := f.validateWrite(ctx, true, int64(len(raw)), raw, []byte(out))
	if err != nil {
		return "", nil, err
	}
	s, err := f.put(ctx, []byte(out), execenv.IfVersion(v), false)
	if conflict(err) {
		return "", nil, errModified
	}
	if err != nil {
		return "", s, err
	}
	return withNotice(editedText(f.t.DisplayPath, a.ReplaceAll, notice), warn), s, nil
}

func withNotice(text, notice string) string {
	if notice == "" {
		return text
	}
	return text + "\n" + notice
}

// editedText is the success text; a notice of an external change replaces
// the reminder that the model's state is current.
func editedText(path string, all bool, notice string) string {
	text := "The file " + path + " has been updated successfully."
	if all {
		text = "The file " + path + " has been updated. All occurrences were successfully replaced."
	}
	if notice != "" {
		return withNotice(text, notice)
	}
	return text + domain.FileStateCurrent
}
