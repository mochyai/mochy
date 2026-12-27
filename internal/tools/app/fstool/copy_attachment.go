package fstool

import (
	"archive/tar"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"path"
	"strings"
	"unicode/utf8"

	convapp "github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/execenv"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func (x *transfer) resolveAttachmentMeta(rawURI string, ref resourceuri.AttachmentRef) (convapp.StoredAttachment, int64, filesdomain.ContentHash, string, string, error) {
	if err := x.sc.PathPolicy.Check(toolrt.PathSpaceAttachment, toolrt.PathRead, rawURI); err != nil {
		return convapp.StoredAttachment{}, 0, filesdomain.ContentHash{}, "", "", err
	}
	if x.d.Conversation == nil || x.d.Images == nil {
		return convapp.StoredAttachment{}, 0, filesdomain.ContentHash{}, "", "", toolbase.ErrNoImageStore
	}
	if x.sc.Branch == "" {
		return convapp.StoredAttachment{}, 0, filesdomain.ContentHash{}, "", "", fmt.Errorf("%s requires an active conversation branch", rawURI)
	}
	att, err := x.d.Conversation.ResolveStoredAttachment(x.ctx, x.sc.Owner, x.sc.Branch, ref.Node, ref.Index)
	switch {
	case IsDeletedAttachmentErr(err):
		return convapp.StoredAttachment{}, 0, filesdomain.ContentHash{}, "", "", fmt.Errorf("%s was deleted by the user and is no longer available", rawURI)
	case errors.Is(err, convapp.ErrImageNotFound):
		return convapp.StoredAttachment{}, 0, filesdomain.ContentHash{}, "", "", fmt.Errorf("%s is not a stored attachment on this conversation branch", rawURI)
	case err != nil:
		return convapp.StoredAttachment{}, 0, filesdomain.ContentHash{}, "", "", err
	}
	meta, err := x.d.Images.Stat(x.ctx, x.sc.Owner, att.Key)
	if err != nil {
		if IsDeletedAttachmentErr(err) {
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
	wKey := toolbase.WorldKey(x.sc.World)
	if err := x.sc.PathPolicy.CheckWorld(wKey, toolrt.PathWrite, dst.Path); err != nil {
		return CopyOutput{}, err
	}
	if err := x.sc.PathPolicy.CheckWorldSubtreeWrite(wKey, dst.Path); err != nil {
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
					return toolbase.WorldKey(x.sc.World), string(st.Version)
				})
				out := x.copyResult(rawURI, dst.DisplayPath)
				out.Details = fmt.Sprintf("unchanged: %s (%s)", dst.DisplayPath, toolbase.FormatBytes(metaSize))
				return out, nil
			}
		}
	}
	openMeta, rc, err := x.d.Images.Open(x.ctx, x.sc.Owner, att.Key)
	if err != nil {
		if IsDeletedAttachmentErr(err) {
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

	ext, err := x.fs.Extensions(x.ctx)
	if err != nil {
		return CopyOutput{}, err
	}
	var written int64
	if ext.Extractor != nil {
		written, err = x.streamAttachmentTar(ext.Extractor, parentDir, fileName, size, rc)
	} else {
		written, err = x.writeAttachmentFile(dst, size, rc)
	}
	if err != nil {
		return CopyOutput{}, err
	}
	x.progress.add(1, written)
	x.stats.record(existed, fmt.Sprintf("%s (%s)", dst.DisplayPath, toolbase.FormatBytes(written)))
	x.file = carryWitness(x.sc.Owner, x.sc.Files, attachmentWorldKey, srcAttPath, att.Key, dst.Path, func() (string, string) {
		if st, serr := x.fs.Stat(x.ctx, dst); serr == nil {
			return toolbase.WorldKey(x.sc.World), string(st.Version)
		}
		return "", ""
	})
	return x.copyResult(rawURI, dst.DisplayPath), nil
}

// copyAttachmentToSpace saves attachment:/<node>/<idx> directly into space:/
// without booting a sandbox via O(1) CopyAttachment.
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
	if err := x.sc.PathPolicy.CheckSubtreeWrite(toolrt.PathSpaceCloud, dstPath.String()); err != nil {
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
			out.Details = fmt.Sprintf("unchanged: %s (%s)", destURI, toolbase.FormatBytes(metaSize))
			return out, nil
		}
	} else if !errors.Is(serr, filesdomain.ErrNotFound) {
		return CopyOutput{}, fmt.Errorf("stat %s: %w", destURI, serr)
	}

	x.progress = newProgress(x.sc, x.d.Clock, 1, metaSize)
	defer x.progress.finish()
	check := x.sc.PathPolicy.CheckCommitFunc(toolrt.WriteCommit{Space: toolrt.PathSpaceCloud, Target: dstPath.String()})

	ev, err := x.d.CloudSpace.CopyAttachment(x.ctx, x.sc.Owner, att.Key, dstPath, check)
	if err != nil {
		if IsDeletedAttachmentErr(err) {
			return CopyOutput{}, fmt.Errorf("%s was deleted by the user and is no longer available", rawURI)
		}
		return CopyOutput{}, fmt.Errorf("copy %s to %s: %w", rawURI, destURI, err)
	}
	x.progress.add(1, ev.Size)
	x.stats.record(existed, fmt.Sprintf("%s (%s)", destURI, toolbase.FormatBytes(ev.Size)))
	carryToSpace(ev.Token)
	return x.copyResult(rawURI, destURI), nil
}

func (x *transfer) streamAttachmentTar(tr execenv.TreeExtractor, dir execenv.Target, fileName string, expectedSize int64, rc io.Reader) (int64, error) {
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
	if _, err := x.fs.Write(x.ctx, dst, data, execenv.Any()); err != nil {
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
