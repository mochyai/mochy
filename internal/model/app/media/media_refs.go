package media

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/cloudwego/eino/schema"

	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/msg"
)

var (
	// ErrRefCheckUnavailable reports that file-ID revocation cannot be verified.
	ErrRefCheckUnavailable = errors.New("model: attachment revocation check unavailable")
	// ErrScopedURLUnavailable reports that file-scoped URL signing is unavailable.
	ErrScopedURLUnavailable = errors.New("model: file-scoped attachment URL signing unavailable")
)

// checkAttachmentLive verifies that an attachment reference/file is not revoked
// and its backing object is live BEFORE consulting any per-call or in-process
// media cache.
func checkAttachmentLive(ctx context.Context, cc CallContext, fileID, key string) error {
	if cc.Images == nil {
		if fileID != "" {
			return ErrRefCheckUnavailable
		}
		return nil
	}
	return cc.Images.CheckAttachmentLive(ctx, cc.Owner, filesdomain.FileID(fileID), key)
}

func (u *userMedia) linkScoped(ctx context.Context, key string, fileID string, fitImage bool) (string, bool, error) {
	if fileID == "" {
		return "", false, nil
	}
	if u.cc.Images == nil {
		return "", true, ErrScopedURLUnavailable
	}
	url, err := u.cc.Images.ModelReadURL(ctx, u.cc.Owner, key, filesdomain.FileID(fileID), fitImage)
	return url, true, err
}

func deletedAttachmentNote(name string) string {
	if name == "" {
		name = "attachment"
	}
	return fmt.Sprintf("[attachment deleted by user: %s]", name)
}

func degradedFileNote(name string, size int64, mimeType, pullHint string) string {
	if name == "" {
		name = "file"
	}
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	meta := mimeType
	if size > 0 {
		meta = fmt.Sprintf("%s, %s", formatFileSize(size), mimeType)
	}
	if pullHint != "" {
		return fmt.Sprintf("[Attached file: %s (%s); %s]", name, meta, pullHint)
	}
	return fmt.Sprintf("[Attached file: %s (%s)]", name, meta)
}

func formatFileSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func clearInputFileMeta(p *schema.MessageInputPart) {
	if p.Extra == nil {
		return
	}
	_, hasID := p.Extra[msg.FileIDExtra]
	_, hasSize := p.Extra[msg.FileSizeExtra]
	if !hasID && !hasSize {
		return
	}
	out := maps.Clone(p.Extra)
	delete(out, msg.FileIDExtra)
	delete(out, msg.FileSizeExtra)
	if len(out) == 0 {
		out = nil
	}
	p.Extra = out
}

func clearOutputFileMeta(p *schema.MessageOutputPart) {
	if p.Extra == nil {
		return
	}
	_, hasID := p.Extra[msg.FileIDExtra]
	_, hasSize := p.Extra[msg.FileSizeExtra]
	if !hasID && !hasSize {
		return
	}
	out := maps.Clone(p.Extra)
	delete(out, msg.FileIDExtra)
	delete(out, msg.FileSizeExtra)
	if len(out) == 0 {
		out = nil
	}
	p.Extra = out
}
