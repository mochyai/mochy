package fstool

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func readDesc(hasSpace bool) string {
	lead := "Read a file from the active environment or a conversation attachment."
	pathRule := "The file_path must be an absolute path in the active environment or an attachment:/<node_id>/<n> handle from conversation history."
	copyFrom := "attachments"
	if hasSpace {
		lead = "Read a file from the active environment, a conversation attachment, or File Space."
		pathRule = "The file_path must be an absolute path in the active environment, a File Space reference, or an attachment:/<node_id>/<n> handle from conversation history."
		copyFrom = "File Space or attachments"
	}
	return lead + " Returns content using cat -n format, with line numbers starting at 1.\n" +
		"- " + pathRule + `
- Streams from offset (default 1) up to limit lines (if given) and caps each response at 120KB, stopping cleanly on whole lines with a continuation offset when truncated. A single line over 120KB cannot be read directly; search for specific content instead.
- Scans at most the first 16MB. Beyond 16MB, use Grep or shell tools in the active environment, or Grep directly on a text attachment (Copy from ` + copyFrom + ` first if shell tools are needed).
- Reads images (PNG, JPG, GIF, WebP) up to 16MB (32MB for attachments) and presents them visually; offset and limit do not apply to images.
- For binary attachments, returns metadata and a Copy hint; cannot read other binary files or directories.`
}

// readFile is Read. It bounds its own result, so it is never saved to a
// file: reading a saved result cannot save it again. An attachment:/
// reference is readable in every run Read is in; an environment path and a
// space:/ reference need the file tools, except the saved result of a web
// call (readsWorld).
func readFile(images toolbase.ImageStore, space toolbase.CloudSpace, conv toolbase.ConversationImages) toolrt.Tool {
	traits := toolbase.Pure(toolbase.GroupFS, tool.Yes, tool.Needs{})
	traits.NoSpill = true
	hasSpace := space != nil
	filePathDesc := "Absolute path in the active environment or an attachment:/<node_id>/<n> reference from conversation history."
	if hasSpace {
		filePathDesc = "Absolute path in the active environment, a space:/ path, or an attachment:/<node_id>/<n> reference from conversation history."
	}
	return fileTool{
		info: toolbase.Info(ToolReadFile, readDesc(hasSpace), map[string]*schema.ParameterInfo{
			"file_path": toolbase.Str(filePathDesc),
			"offset":    toolbase.Integer("The line number to start reading from. Only provide if the file is too large to read at once."),
			"limit":     toolbase.Integer("The number of lines to read. Only provide if the file is too large to read at once."),
		}, "file_path"),
		traits: traits,
		run: func(ctx context.Context, sc toolrt.Scope, args string) (fileOutput, *tool.FileState, error) {
			var a domain.ReadArgs
			if err := toolbase.Decode(args, &a); err != nil {
				return fileOutput{}, nil, err
			}
			offset, limit, err := a.Range()
			if err != nil {
				return fileOutput{}, nil, err
			}
			ref, err := resourceuri.Parse(a.FilePath)
			perms := FSPerms(sc, space)
			switch {
			case err != nil:
				return fileOutput{}, nil, err
			case ref.Kind == resourceuri.KindAttachment:
				canCopy := domain.AgentCanCopyAttachments(sc.Selection, space != nil)
				return readAttachment(ctx, images, conv, sc, a.FilePath, ref.Attachment, offset, limit, canCopy, perms)
			case ref.Kind == resourceuri.KindSpace:
				if space == nil {
					return fileOutput{}, nil, errCloudUnavailable
				}
				if !perms.AllowSpaceFS {
					return fileOutput{}, nil, errNoFileTools
				}
				return readCloudSpace(ctx, images, space, sc, a.FilePath, ref, offset, limit)
			case !readsWorld(sc, space, ref.Path):
				if !perms.AllowNativeFS && perms.AllowSpaceFS {
					return fileOutput{}, nil, errNativeFSDenied
				}
				return fileOutput{}, nil, errNoFileTools
			default:
				return readWorldFile(ctx, images, sc, ref.Path, offset, limit)
			}
		},
	}
}

// errNoFileTools refuses an environment path or a space:/ reference in a
// run without the file tools.
var errNoFileTools = fmt.Errorf("this run does not have the file tools (the %s tool group): Read takes only attachment:/<node_id>/<n> references here", toolbase.GroupFS)

// readsWorld reports whether Read may open path in the environment: with
// native FS permission, or for a web run the very file a web result the model
// sees was saved to.
func readsWorld(sc toolrt.Scope, space toolbase.CloudSpace, path string) bool {
	if FSPerms(sc, space).AllowNativeFS {
		return true
	}
	by := sc.Files.SavedBy(path)
	return domain.HasGroup(sc.Selection, toolbase.GroupWeb) && (by == toolbase.ToolWebSearch || by == toolbase.ToolWebFetch)
}

// readSource is an opened World or Cloud Space file handed to the unified
// streaming Read pipeline.
type readSource struct {
	world   string
	path    string
	display string
	version string
	size    int64
	body    io.ReadCloser
}

// readOpened executes the unified streaming Read pipeline shared by World and
// Cloud Space files: repeat-read deduplication, 512-byte binary/image sniff,
// image handling up to MaxFileBytes, optional diff-baseline caching up to
// DiffInputLimit, streaming line pagination, and FileState witness gating at
// MaxFileBytes.
func readOpened(ctx context.Context, images toolbase.ImageStore, sc toolrt.Scope, src readSource, offset, limit int) (
	fileOutput, *tool.FileState, bool, error) {
	defer src.body.Close()
	if src.version != "" {
		if w, err := domain.Witness(sc.Files, src.world, src.path); err == nil && domain.RepeatRead(w, offset, limit, src.version) {
			return fileOutput{
				text: domain.RepeatReadText,
				display: toolbase.WithDisplay(nil, domain.ToolDisplayKey, domain.ReadDisplay{
					Kind:      domain.DisplayKindRead,
					Target:    src.display,
					StartLine: offset,
					Unchanged: true,
				}),
			}, nil, false, nil
		}
	}
	if src.size > domain.MaxFileBytes && toolbase.IsImagePath(src.path, nil) {
		return fileOutput{}, nil, false, domain.FileTooLargeError(src.size)
	}
	bufSize := 512
	if src.size <= domain.DiffInputLimit {
		bufSize = domain.DiffInputLimit + 1
	}
	br := bufio.NewReaderSize(src.body, bufSize)
	head, peekErr := br.Peek(512)
	if peekErr != nil && !errors.Is(peekErr, io.EOF) {
		return fileOutput{}, nil, false, peekErr
	}
	if toolbase.IsImagePath(src.path, head) {
		if src.size > domain.MaxFileBytes {
			return fileOutput{}, nil, false, domain.FileTooLargeError(src.size)
		}
		raw, err := toolbase.ReadBounded(br, domain.MaxFileBytes, domain.FileTooLargeError(0))
		if err != nil {
			return fileOutput{}, nil, false, err
		}
		out, err := fitAndStoreImage(ctx, images, sc.Owner, src.display, raw)
		if err != nil {
			return fileOutput{}, nil, false, err
		}
		return out, &tool.FileState{World: src.world, Path: src.path, Version: src.version}, false, nil
	}
	if domain.IsBinary(head) {
		return fileOutput{}, nil, false, domain.ReadBinaryError(src.display)
	}
	var full []byte
	haveFull := false
	if errors.Is(peekErr, io.EOF) {
		full, haveFull = head, true
	} else if src.size <= domain.DiffInputLimit {
		p, err := br.Peek(domain.DiffInputLimit + 1)
		if err != nil && !errors.Is(err, io.EOF) {
			return fileOutput{}, nil, false, err
		}
		if errors.Is(err, io.EOF) {
			full, haveFull = p, true
		}
	}
	if haveFull {
		recordSeen(sc.Owner, src.world, src.path, src.version, domain.NormalizeText(string(full)))
	}
	pg, err := domain.ReadPage(br, src.display, offset, limit)
	if err != nil {
		return fileOutput{}, nil, false, err
	}
	readDisp := toolbase.WithDisplay(nil, domain.ToolDisplayKey, domain.ReadDisplay{
		Kind:       domain.DisplayKindRead,
		Target:     src.display,
		StartLine:  pg.StartLine,
		NumLines:   pg.NumLines,
		TotalLines: pg.TotalLines,
		Truncated:  pg.Cut,
	})
	if pg.PastEnd {
		return fileOutput{text: pg.Text, display: readDisp}, nil, false, nil
	}
	delivered := pg.Text != ""
	if !haveFull && (src.size <= 0 || src.size > domain.MaxFileBytes) {
		return fileOutput{text: pg.Text, display: readDisp}, nil, delivered, nil
	}
	return fileOutput{text: pg.Text, display: readDisp}, &tool.FileState{
		World:      src.world,
		Path:       src.path,
		Version:    src.version,
		ReadOffset: offset,
		ReadLimit:  limit,
		Truncated:  pg.Cut,
	}, delivered, nil
}

// readWorldFile opens a World file and streams it through readOpened. Repeat
// reads and oversized image paths return from Stat without opening a reader.
func readWorldFile(ctx context.Context, images toolbase.ImageStore, sc toolrt.Scope, path string, offset, limit int) (
	fileOutput, *tool.FileState, error) {
	f, unlock, err := openWorldFile(ctx, sc, path, toolrt.PathRead)
	if err != nil {
		return fileOutput{}, nil, err
	}
	info, exists, err := f.stat(ctx)
	switch {
	case err != nil:
		unlock()
		return fileOutput{}, nil, err
	case !exists:
		err = f.notExist(ctx)
		unlock()
		return fileOutput{}, nil, err
	case info.IsDir:
		unlock()
		return fileOutput{}, nil, domain.ReadDirError(f.t.DisplayPath)
	}
	if info.Version != "" {
		if w, err := f.witness(sc); err == nil && domain.RepeatRead(w, offset, limit, string(info.Version)) {
			unlock()
			return fileOutput{
				text: domain.RepeatReadText,
				display: toolbase.WithDisplay(nil, domain.ToolDisplayKey, domain.ReadDisplay{
					Kind:      domain.DisplayKindRead,
					Target:    f.t.DisplayPath,
					StartLine: offset,
					Unchanged: true,
				}),
			}, nil, nil
		}
	}
	if info.Size > domain.MaxFileBytes && toolbase.IsImagePath(f.t.Path, nil) {
		unlock()
		return fileOutput{}, nil, domain.FileTooLargeError(info.Size)
	}
	r, v, err := execenv.NewReader(ctx, f.fs, f.t)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		err = f.notExist(ctx)
		unlock()
		return fileOutput{}, nil, err
	case err != nil:
		unlock()
		return fileOutput{}, nil, err
	}
	size := info.Size
	if v != info.Version {
		size = 0
	}
	out, st, deliveredText, err := readOpened(ctx, images, sc, readSource{
		world:   f.world,
		path:    domain.CleanPath(f.t.Path),
		display: f.t.DisplayPath,
		version: string(v),
		size:    size,
		body:    io.NopCloser(r),
	}, offset, limit)
	unlock()
	if err == nil && deliveredText {
		sc.PathPolicy.NotifyRead(ctx, toolrt.ReadEvent{
			Space:    toolrt.PathSpaceWorld,
			WorldKey: f.world,
			Target:   domain.CleanPath(f.t.Path),
		})
	}
	return out, st, err
}
