package app

import (
	"archive/tar"
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"path"
	"strings"
	"unicode/utf8"

	convapp "github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/execenv"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// maxStoredImageBytes bounds an attachment image Read reads into memory to
// fit it, aligned with files/domain.MaxFitSourceBytes (32 MiB).
const maxStoredImageBytes = filesdomain.MaxFitSourceBytes

type openedAttachment struct {
	key       string
	name      string
	mediaType string
	size      int64
	isImage   bool
	isText    bool
	rc        io.ReadCloser
	br        *bufio.Reader
}

func (a *openedAttachment) Close() {
	if a.rc == nil {
		return
	}
	if err := a.rc.Close(); err != nil {
		slog.Debug("close attachment stream", "error", err)
	}
	a.rc = nil
}

// openStoredAttachment resolves, enforces revocation, opens (for non-images),
// and sniffs an attachment:/ reference so Read and Grep share one fallback and
// classification path.
func openStoredAttachment(
	ctx context.Context,
	images ImageStore,
	conv ConversationImages,
	sc toolrt.Scope,
	op, display string,
	at resourceuri.AttachmentRef,
) (*openedAttachment, error) {
	if conv == nil || images == nil {
		return nil, errNoImageStore
	}
	att, err := conv.ResolveStoredAttachment(ctx, sc.Owner, sc.Branch, at.Node, at.Index)
	switch {
	case isDeletedAttachmentErr(err):
		return nil, fmt.Errorf("%s was deleted by the user and is no longer available", display)
	case errors.Is(err, convapp.ErrImageNotFound):
		return nil, fmt.Errorf("%s is not a stored attachment on this conversation branch", display)
	case err != nil:
		return nil, err
	}
	if isImageMIME(att.Mime) || isImagePath(att.Name, nil) {
		return &openedAttachment{
			key:       att.Key,
			name:      cmp.Or(att.Name, "attachment"),
			mediaType: cmp.Or(att.Mime, "application/octet-stream"),
			isImage:   true,
		}, nil
	}
	openMeta, rc, err := images.Open(ctx, sc.Owner, att.Key)
	if err != nil {
		if isDeletedAttachmentErr(err) {
			return nil, fmt.Errorf("%s was deleted by the user and is no longer available", display)
		}
		return nil, fmt.Errorf("%s %s: %w", op, display, err)
	}
	keepOpen := false
	defer func() {
		if !keepOpen {
			if cerr := rc.Close(); cerr != nil {
				slog.Debug("close attachment stream", "error", cerr)
			}
		}
	}()
	name := cmp.Or(att.Name, openMeta.Name, "attachment")
	mediaType := cmp.Or(att.Mime, openMeta.MediaType, "application/octet-stream")
	if isImageMIME(mediaType) || isImagePath(name, nil) {
		return &openedAttachment{key: att.Key, name: name, mediaType: mediaType, size: openMeta.Size, isImage: true}, nil
	}
	br := bufio.NewReaderSize(rc, 512)
	head, peekErr := br.Peek(512)
	if peekErr != nil && !errors.Is(peekErr, io.EOF) {
		return nil, fmt.Errorf("%s %s: %w", op, display, peekErr)
	}
	if isImagePath(name, head) {
		return &openedAttachment{key: att.Key, name: name, mediaType: mediaType, size: openMeta.Size, isImage: true}, nil
	}
	isText := !domain.IsBinary(head) && !domain.IsUTF16(head) && isValidUTF8Prefix(head, errors.Is(peekErr, io.EOF))
	keepOpen = true
	return &openedAttachment{
		key:       att.Key,
		name:      name,
		mediaType: mediaType,
		size:      openMeta.Size,
		isText:    isText,
		rc:        rc,
		br:        br,
	}, nil
}

// readAttachment reads attachment:/<node>/<n> on the caller's branch (works
// even when CloudSpace is nil). Centralized revocation is enforced by
// ConversationImages before any key/bytes access. Images are fitted and
// presented visually; valid UTF-8 text attachments are paginated via ReadPage;
// binary attachments return metadata with a Copy hint.
func readAttachment(
	ctx context.Context,
	images ImageStore,
	conv ConversationImages,
	sc toolrt.Scope,
	display string,
	at resourceuri.AttachmentRef,
	offset, limit int,
	canCopy bool,
	perms domain.FSPerms,
) (fileOutput, *tool.FileState, error) {
	copyDest := "/work/<filename>"
	if !perms.AllowNativeFS && perms.AllowSpaceFS {
		copyDest = fmt.Sprintf("%s:/<filename>", resourceuri.SchemeSpace)
	}
	copySuffix := ""
	if canCopy {
		copySuffix = fmt.Sprintf("; use %s(source=%q, dest=%q) to copy the original file", domain.ToolCopy, display, copyDest)
	}

	opened, err := openStoredAttachment(ctx, images, conv, sc, "read", display, at)
	if err != nil {
		return fileOutput{}, nil, err
	}
	defer opened.Close()

	attPath := resourceuri.FormatAttachment(at.Node, at.Index)
	if opened.isImage {
		out, err := readImageAttachment(ctx, images, conv, sc, display, at, opened.key, copySuffix, canCopy)
		if err != nil {
			return fileOutput{}, nil, err
		}
		return out, &tool.FileState{World: attachmentWorldKey, Path: attPath, Version: opened.key}, nil
	}
	if opened.isText {
		pg, err := domain.ReadPage(opened.br, display, offset, limit)
		if err != nil {
			return fileOutput{}, nil, err
		}
		var state *tool.FileState
		if !pg.PastEnd {
			state = &tool.FileState{
				World:      attachmentWorldKey,
				Path:       attPath,
				Version:    opened.key,
				ReadOffset: offset,
				ReadLimit:  limit,
				Truncated:  pg.Cut,
			}
		}
		return fileOutput{text: pg.Text}, state, nil
	}

	var msgBuf strings.Builder
	fmt.Fprintf(&msgBuf, "Binary attachment: %s (%s, %s, ref: %s). Read cannot display binary content directly.",
		opened.name, formatBytes(opened.size), opened.mediaType, display)
	if canCopy {
		fmt.Fprintf(&msgBuf, " Use %s(source=%q, dest=%q) to copy the original file and process it with tools or scripts.",
			domain.ToolCopy, display, copyDest)
	} else {
		msgBuf.WriteString(" No file copy tool or writable destination is enabled in this run.")
	}
	return fileOutput{text: msgBuf.String()}, nil, nil
}

func readImageAttachment(
	ctx context.Context,
	images ImageStore,
	conv ConversationImages,
	sc toolrt.Scope,
	display string,
	at resourceuri.AttachmentRef,
	key string,
	copySuffix string,
	canCopy bool,
) (fileOutput, error) {
	raw, _, err := images.ReadBounded(ctx, sc.Owner, key, maxStoredImageBytes)
	switch {
	case isDeletedAttachmentErr(err):
		return fileOutput{}, fmt.Errorf("%s was deleted by the user and is no longer available", display)
	case errors.Is(err, filesdomain.ErrTooLarge):
		return fileOutput{}, &readFitError{
			msg:   fmt.Sprintf("read %s: %s%s", display, errImageTooLarge(maxStoredImageBytes), copySuffix),
			cause: err,
		}
	case err != nil:
		return fileOutput{}, fmt.Errorf("read %s: %w", display, err)
	}
	out, err := fitAndStoreImage(ctx, images, sc.Owner, display, raw)
	if err != nil {
		if canCopy && filesdomain.IsFitLimitError(err) {
			return fileOutput{}, &readFitError{msg: err.Error() + copySuffix, cause: err}
		}
		return fileOutput{}, err
	}
	root := at
	if img, ierr := conv.ResolveAttachment(ctx, sc.Owner, sc.Branch, at.Node, at.Index); ierr == nil && !img.SourceRef.IsZero() {
		root = img.SourceRef
	}
	msg.SetToolSourceRef(out.image, root)
	return out, nil
}

func isImageMIME(mediaType string) bool {
	mt := strings.ToLower(strings.TrimSpace(mediaType))
	if i := strings.IndexByte(mt, ';'); i >= 0 {
		mt = strings.TrimSpace(mt[:i])
	}
	switch mt {
	case "image/png", "image/jpeg", "image/jpg", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

// isValidUTF8Prefix validates head as UTF-8, allowing a trailing incomplete
// multi-byte rune when eof is false (512-byte peek boundary).
func isValidUTF8Prefix(head []byte, eof bool) bool {
	if utf8.Valid(head) {
		return true
	}
	if eof {
		return false
	}
	for trim := 1; trim <= 3 && trim < len(head); trim++ {
		if utf8.Valid(head[:len(head)-trim]) {
			return true
		}
	}
	return false
}

// errImageTooLarge refuses an image over limit bytes.
func errImageTooLarge(limit int64) error {
	return fmt.Errorf("image exceeds maximum readable size of %s", formatBytes(limit))
}

func (x *transfer) resolveAttachmentMeta(rawURI string, ref resourceuri.AttachmentRef) (convapp.StoredAttachment, int64, filesdomain.ContentHash, string, string, error) {
	if x.d.Conversation == nil || x.d.Images == nil {
		return convapp.StoredAttachment{}, 0, filesdomain.ContentHash{}, "", "", errNoImageStore
	}
	if x.sc.Branch == "" {
		return convapp.StoredAttachment{}, 0, filesdomain.ContentHash{}, "", "", fmt.Errorf("%s requires an active conversation branch", rawURI)
	}
	att, err := x.d.Conversation.ResolveStoredAttachment(x.ctx, x.sc.Owner, x.sc.Branch, ref.Node, ref.Index)
	switch {
	case isDeletedAttachmentErr(err):
		return convapp.StoredAttachment{}, 0, filesdomain.ContentHash{}, "", "", fmt.Errorf("%s was deleted by the user and is no longer available", rawURI)
	case errors.Is(err, convapp.ErrImageNotFound):
		return convapp.StoredAttachment{}, 0, filesdomain.ContentHash{}, "", "", fmt.Errorf("%s is not a stored attachment on this conversation branch", rawURI)
	case err != nil:
		return convapp.StoredAttachment{}, 0, filesdomain.ContentHash{}, "", "", err
	}
	meta, err := x.d.Images.Stat(x.ctx, x.sc.Owner, att.Key)
	if err != nil {
		if isDeletedAttachmentErr(err) {
			return convapp.StoredAttachment{}, 0, filesdomain.ContentHash{}, "", "", fmt.Errorf("%s was deleted by the user and is no longer available", rawURI)
		}
		return convapp.StoredAttachment{}, 0, filesdomain.ContentHash{}, "", "", fmt.Errorf("stat %s: %w", rawURI, err)
	}
	if x.tooLarge(meta.Size) {
		return convapp.StoredAttachment{}, 0, filesdomain.ContentHash{}, "", "", domain.FileTooLargeTransfer(rawURI, meta.Size, x.d.MaxFileSize)
	}
	name := cmp.Or(att.Name, meta.Name)
	mediaType := cmp.Or(att.Mime, meta.MediaType)
	return att, meta.Size, meta.Hash, name, mediaType, nil
}

// copyAttachmentToWorld extracts attachment:/<node>/<idx> into a native path
// (either an explicit file path or inside a destination directory). Works even
// when CloudSpace is nil (Desktop).
func (x *transfer) copyAttachmentToWorld(rawURI string, ref resourceuri.AttachmentRef, dest string) (CopyOutput, error) {
	att, metaSize, metaHash, name, mediaType, err := x.resolveAttachmentMeta(rawURI, ref)
	if err != nil {
		return CopyOutput{}, err
	}
	if !x.sc.PathPolicy.AllowsSpace(toolrt.PathSpaceWorld) {
		return CopyOutput{}, fmt.Errorf("%w: world paths are outside run policy", toolrt.ErrPathDenied)
	}
	target, err := x.resolve(dest)
	if err != nil {
		return CopyOutput{}, err
	}
	asDir := strings.HasSuffix(dest, "/")
	if !asDir {
		if st, serr := x.fs.Stat(x.ctx, target); serr == nil && st.IsDir {
			asDir = true
		} else if serr != nil && !errors.Is(serr, fs.ErrNotExist) {
			return CopyOutput{}, fmt.Errorf("stat dest %q: %w", dest, serr)
		}
	}
	var dst, parentDir execenv.Target
	var fileName string
	if asDir {
		fileName = attachmentFileName(ref.Index, name, mediaType)
		parentDir = target
		dst = child(target, fileName)
	} else {
		dst = target
		fileName = path.Base(target.Path)
		parentDir = execenv.Target{Path: path.Dir(target.Path), DisplayPath: path.Dir(target.DisplayPath)}
	}
	if err := x.sc.PathPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathWrite, dst.Path); err != nil {
		return CopyOutput{}, err
	}
	if st, serr := x.fs.Stat(x.ctx, dst); serr == nil && st.IsDir {
		return CopyOutput{}, fmt.Errorf("target %q is a directory; expected a file", dst.DisplayPath)
	} else if serr != nil && !errors.Is(serr, fs.ErrNotExist) {
		return CopyOutput{}, fmt.Errorf("stat target %q: %w", dst.DisplayPath, serr)
	}
	// Check SHA-256 skip if destination file already exists.
	srcAttPath := resourceuri.FormatAttachment(ref.Node, ref.Index)
	existed := false
	if st, serr := x.fs.Stat(x.ctx, dst); serr == nil && !st.IsDir {
		existed = true
		if metaHash != (filesdomain.ContentHash{}) && st.Size == metaSize {
			if data, rerr := x.readLocal(x.ctx, dst); rerr == nil && filesdomain.HashOf(data) == metaHash {
				x.stats.same()
				x.file = carryWitness(x.sc.Owner, x.sc.Files, attachmentWorldKey, srcAttPath, att.Key, dst.Path, func() (string, string) {
					return worldKey(x.sc.World), string(st.Version)
				})
				out := x.copyResult(rawURI, dst.DisplayPath)
				out.Details = fmt.Sprintf("unchanged: %s (%s)", dst.DisplayPath, formatBytes(metaSize))
				return out, nil
			}
		}
	}
	openMeta, rc, err := x.d.Images.Open(x.ctx, x.sc.Owner, att.Key)
	if err != nil {
		if isDeletedAttachmentErr(err) {
			return CopyOutput{}, fmt.Errorf("%s was deleted by the user and is no longer available", rawURI)
		}
		return CopyOutput{}, fmt.Errorf("open %s: %w", rawURI, err)
	}
	defer rc.Close()

	size := openMeta.Size
	if size == 0 && metaSize > 0 {
		size = metaSize
	}
	if x.tooLarge(size) {
		return CopyOutput{}, domain.FileTooLargeTransfer(rawURI, size, x.d.MaxFileSize)
	}
	x.progress = newProgress(x.sc, x.d.Clock, 1, size)
	defer x.progress.finish()

	var written int64
	if tr, ok := x.fs.(execenv.Trees); ok && (x.sc.PathPolicy == nil || x.sc.PathPolicy.Commit == nil) {
		written, err = x.streamAttachmentTar(tr, parentDir, fileName, size, rc)
	} else {
		written, err = x.writeAttachmentFile(dst, size, rc)
	}
	if err != nil {
		return CopyOutput{}, err
	}
	x.progress.add(1, written)
	x.stats.record(existed, fmt.Sprintf("%s (%s)", dst.DisplayPath, formatBytes(written)))
	x.file = carryWitness(x.sc.Owner, x.sc.Files, attachmentWorldKey, srcAttPath, att.Key, dst.Path, func() (string, string) {
		if st, serr := x.fs.Stat(x.ctx, dst); serr == nil {
			return worldKey(x.sc.World), string(st.Version)
		}
		return "", ""
	})
	return x.copyResult(rawURI, dst.DisplayPath), nil
}

// copyAttachmentToSpace saves attachment:/<node>/<idx> directly into space:/
// without booting a sandbox. Uses O(1) CopyAttachment when available.
func (x *transfer) copyAttachmentToSpace(rawURI string, ref resourceuri.AttachmentRef, rawDest string, dstRef resourceuri.Parsed) (CopyOutput, error) {
	att, metaSize, metaHash, name, mediaType, err := x.resolveAttachmentMeta(rawURI, ref)
	if err != nil {
		return CopyOutput{}, err
	}
	var dstPath filesdomain.Path
	if dstRef.Dir {
		fn := safeAttachmentFilename(name, mediaType)
		dstPath, err = filesdomain.ParsePath(domain.JoinCloud(dstRef.Path, fn))
	} else {
		dstPath, err = filesdomain.ParsePath(dstRef.Path)
	}
	if err != nil {
		return CopyOutput{}, err
	}
	if err := x.sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, dstPath.String()); err != nil {
		return CopyOutput{}, err
	}
	destURI := resourceuri.FormatSpace(dstPath.String())
	srcAttPath := resourceuri.FormatAttachment(ref.Node, ref.Index)
	carryToSpace := func(tok filesdomain.EntryToken) {
		x.file = carryWitness(x.sc.Owner, x.sc.Files, attachmentWorldKey, srcAttPath, att.Key, dstPath.String(), func() (string, string) {
			return spaceWorldKey(x.ctx, x.d.CloudSpace, x.sc.Owner), string(tok)
		})
	}
	existed := false
	if existing, serr := x.d.CloudSpace.Stat(x.ctx, x.sc.Owner, dstPath); serr == nil {
		existed = true
		if metaHash != (filesdomain.ContentHash{}) && existing.Size == metaSize && existing.Hash == metaHash {
			x.stats.same()
			carryToSpace(existing.Token)
			out := x.copyResult(rawURI, destURI)
			out.Details = fmt.Sprintf("unchanged: %s (%s)", destURI, formatBytes(metaSize))
			return out, nil
		}
	} else if !errors.Is(serr, filesdomain.ErrNotFound) {
		return CopyOutput{}, fmt.Errorf("stat %s: %w", destURI, serr)
	}

	x.progress = newProgress(x.sc, x.d.Clock, 1, metaSize)
	defer x.progress.finish()
	check := x.sc.PathPolicy.CheckCommitFunc(toolrt.WriteCommit{Space: toolrt.PathSpaceCloud, Target: dstPath.String()})

	if copier, ok := x.d.CloudSpace.(interface {
		CopyAttachment(ctx context.Context, owner kernel.OwnerID, key string, dst filesdomain.Path, check func(context.Context, store.Tx) error) (filesdomain.EntryView, error)
	}); ok {
		ev, err := copier.CopyAttachment(x.ctx, x.sc.Owner, att.Key, dstPath, check)
		if err != nil {
			if isDeletedAttachmentErr(err) {
				return CopyOutput{}, fmt.Errorf("%s was deleted by the user and is no longer available", rawURI)
			}
			return CopyOutput{}, fmt.Errorf("copy %s to %s: %w", rawURI, destURI, err)
		}
		x.progress.add(1, ev.Size)
		x.stats.record(existed, fmt.Sprintf("%s (%s)", destURI, formatBytes(ev.Size)))
		carryToSpace(ev.Token)
		return x.copyResult(rawURI, destURI), nil
	}

	_, rc, err := x.d.Images.Open(x.ctx, x.sc.Owner, att.Key)
	if err != nil {
		return CopyOutput{}, fmt.Errorf("open %s: %w", rawURI, err)
	}
	defer rc.Close()
	limit := x.d.MaxFileSize
	if limit <= 0 {
		limit = 1<<63 - 2
	}
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return CopyOutput{}, fmt.Errorf("read %s: %w", rawURI, err)
	}
	if int64(len(data)) > limit {
		return CopyOutput{}, domain.FileTooLargeTransfer(rawURI, int64(len(data)), x.d.MaxFileSize)
	}
	mt := cmp.Or(mediaType, domain.UploadMediaType(dstPath.Base(), data))
	ev, err := spacePut(x.ctx, x.d.CloudSpace, x.sc.Owner, dstPath, data, mt, check)
	if err != nil {
		return CopyOutput{}, fmt.Errorf("write %s: %w", destURI, err)
	}
	x.progress.add(1, int64(len(data)))
	x.stats.record(existed, fmt.Sprintf("%s (%s)", destURI, formatBytes(int64(len(data)))))
	carryToSpace(ev.Token)
	return x.copyResult(rawURI, destURI), nil
}

func (x *transfer) streamAttachmentTar(tr execenv.Trees, dir execenv.Target, fileName string, expectedSize int64, rc io.Reader) (int64, error) {
	if expectedSize < 0 {
		return 0, fmt.Errorf("attachment size unknown for streaming extraction")
	}
	err := x.extractArchive(tr, dir, "stream attachment", func(_ context.Context, tw *tar.Writer) error {
		return writeTarEntry(tw, fileName, expectedSize, x.d.Clock.Now(), rc)
	})
	if err != nil {
		return 0, err
	}
	return expectedSize, nil
}

func (x *transfer) writeAttachmentFile(dst execenv.Target, expectedSize int64, rc io.Reader) (int64, error) {
	limit := x.d.MaxFileSize
	if limit <= 0 {
		limit = 1<<63 - 2
	}
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return 0, fmt.Errorf("read attachment: %w", err)
	}
	if int64(len(data)) > limit {
		return 0, domain.FileTooLargeTransfer(dst.DisplayPath, int64(len(data)), x.d.MaxFileSize)
	}
	if expectedSize >= 0 && int64(len(data)) != expectedSize {
		return 0, fmt.Errorf("attachment size mismatch: got %d, expected %d", len(data), expectedSize)
	}
	wKey := worldKey(x.sc.World)
	commitCtx := execenv.WithCommitCheck(x.ctx, func(ctx context.Context, publish func() error) error {
		return x.sc.PathPolicy.CommitAround(ctx, toolrt.WriteCommit{Space: toolrt.PathSpaceWorld, WorldKey: wKey, Target: dst.Path}, publish)
	})
	if _, err := x.fs.Write(commitCtx, dst, data, execenv.Any()); err != nil {
		return 0, fmt.Errorf("write %s: %w", dst.DisplayPath, err)
	}
	return int64(len(data)), nil
}

const (
	maxAttachmentFilenameBytes = 200
	maxAttachmentExtBytes      = 16
)

func attachmentFileName(index int, rawName, mediaType string) string {
	prefix := fmt.Sprintf("%d-", index)
	clean := safeAttachmentFilename(rawName, mediaType)
	ext := path.Ext(clean)
	if len(ext) > maxAttachmentExtBytes {
		ext = ""
	}
	stem := strings.TrimSuffix(clean, ext)
	maxStem := max(maxAttachmentFilenameBytes-len(prefix)-len(ext), 1)
	if len(stem) > maxStem {
		stem = truncateUTF8Bytes(stem, maxStem)
		stem = strings.TrimRight(stem, " .")
		if stem == "" {
			stem = "a"
		}
	}
	return prefix + stem + ext
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for _, r := range s {
		rl := utf8.RuneLen(r)
		if n+rl > maxBytes {
			break
		}
		n += rl
	}
	return s[:n]
}

func safeAttachmentFilename(rawName, mediaType string) string {
	base := path.Base(strings.ReplaceAll(strings.TrimSpace(rawName), "\\", "/"))
	var b strings.Builder
	for _, r := range base {
		switch {
		case r < 0x20 || r == 0x7f || r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	clean := strings.Trim(strings.TrimSpace(b.String()), ".")
	if clean == "" || clean == "_" {
		clean = "attachment" + extForMIME(mediaType)
	}
	if isWindowsReservedName(clean) {
		clean = "_" + clean
	}
	if ext := path.Ext(clean); ext == "" {
		if inferred := extForMIME(mediaType); inferred != "" {
			clean += inferred
		}
	}
	return clean
}

func extForMIME(mediaType string) string {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "application/pdf":
		return ".pdf"
	case "text/plain":
		return ".txt"
	default:
		if exts, err := mime.ExtensionsByType(mediaType); err == nil && len(exts) > 0 {
			return exts[0]
		}
		return ""
	}
}

func isWindowsReservedName(name string) bool {
	stem := name
	if i := strings.IndexByte(stem, '.'); i >= 0 {
		stem = stem[:i]
	}
	switch strings.ToUpper(stem) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}
