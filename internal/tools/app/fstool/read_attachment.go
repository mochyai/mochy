package fstool

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"unicode/utf8"

	convapp "github.com/mochyai/mochy/internal/conversation/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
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
	images toolbase.ImageStore,
	conv toolbase.ConversationImages,
	sc toolrt.Scope,
	op, display string,
	at resourceuri.AttachmentRef,
) (*openedAttachment, error) {
	if err := sc.PathPolicy.Check(toolrt.PathSpaceAttachment, toolrt.PathRead, display); err != nil {
		return nil, err
	}
	if conv == nil || images == nil {
		return nil, toolbase.ErrNoImageStore
	}
	att, err := conv.ResolveStoredAttachment(ctx, sc.Owner, sc.Branch, at.Node, at.Index)
	switch {
	case IsDeletedAttachmentErr(err):
		return nil, fmt.Errorf("%s was deleted by the user and is no longer available", display)
	case errors.Is(err, convapp.ErrImageNotFound):
		return nil, fmt.Errorf("%s is not a stored attachment on this conversation branch", display)
	case err != nil:
		return nil, err
	}
	if isImageMIME(att.Mime) || toolbase.IsImagePath(att.Name, nil) {
		return &openedAttachment{
			key:       att.Key,
			name:      cmp.Or(att.Name, "attachment"),
			mediaType: cmp.Or(att.Mime, "application/octet-stream"),
			isImage:   true,
		}, nil
	}
	openMeta, rc, err := images.Open(ctx, sc.Owner, att.Key)
	if err != nil {
		if IsDeletedAttachmentErr(err) {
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
	if isImageMIME(mediaType) || toolbase.IsImagePath(name, nil) {
		return &openedAttachment{key: att.Key, name: name, mediaType: mediaType, size: openMeta.Size, isImage: true}, nil
	}
	br := bufio.NewReaderSize(rc, 512)
	head, peekErr := br.Peek(512)
	if peekErr != nil && !errors.Is(peekErr, io.EOF) {
		return nil, fmt.Errorf("%s %s: %w", op, display, peekErr)
	}
	if toolbase.IsImagePath(name, head) {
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
	images toolbase.ImageStore,
	conv toolbase.ConversationImages,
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
		readDisp := toolbase.WithDisplay(nil, domain.ToolDisplayKey, domain.ReadDisplay{
			Kind:       domain.DisplayKindRead,
			Target:     display,
			StartLine:  pg.StartLine,
			NumLines:   pg.NumLines,
			TotalLines: pg.TotalLines,
			Truncated:  pg.Cut,
		})
		return fileOutput{text: pg.Text, display: readDisp}, state, nil
	}

	var msgBuf strings.Builder
	fmt.Fprintf(&msgBuf, "Binary attachment: %s (%s, %s, ref: %s). Read cannot display binary content directly.",
		opened.name, toolbase.FormatBytes(opened.size), opened.mediaType, display)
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
	images toolbase.ImageStore,
	conv toolbase.ConversationImages,
	sc toolrt.Scope,
	display string,
	at resourceuri.AttachmentRef,
	key string,
	copySuffix string,
	canCopy bool,
) (fileOutput, error) {
	raw, _, err := images.ReadBounded(ctx, sc.Owner, key, maxStoredImageBytes)
	switch {
	case IsDeletedAttachmentErr(err):
		return fileOutput{}, fmt.Errorf("%s was deleted by the user and is no longer available", display)
	case errors.Is(err, filesdomain.ErrTooLarge):
		return fileOutput{}, toolbase.NewReadFitError(
			fmt.Sprintf("read %s: %s%s", display, errImageTooLarge(maxStoredImageBytes), copySuffix),
			err,
		)
	case err != nil:
		return fileOutput{}, fmt.Errorf("read %s: %w", display, err)
	}
	out, err := fitAndStoreImage(ctx, images, sc.Owner, display, raw)
	if err != nil {
		if canCopy && filesdomain.IsFitLimitError(err) {
			return fileOutput{}, toolbase.NewReadFitError(err.Error()+copySuffix, err)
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
	for trim := 1; trim <= 3 && trim <= len(head); trim++ {
		prefix := head[:len(head)-trim]
		tail := head[len(head)-trim:]
		if !utf8.Valid(prefix) || utf8.FullRune(tail) {
			continue
		}
		validTail := true
		for _, b := range tail[1:] {
			if b&0xC0 != 0x80 {
				validTail = false
				break
			}
		}
		if validTail {
			return true
		}
	}
	return false
}

// errImageTooLarge refuses an image over limit bytes.
// ErrImageTooLarge formats the size-limit error for an oversized image attachment.
func ErrImageTooLarge(limit int64) error {
	return errImageTooLarge(limit)
}

func errImageTooLarge(limit int64) error {
	return fmt.Errorf("image exceeds maximum readable size of %s", toolbase.FormatBytes(limit))
}
