package media

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/cloudwego/eino/schema"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
)

type userMedia struct {
	s              *State
	cc             CallContext
	mustInline     bool
	inline         bool
	maxBytes       int64
	pureImage      bool
	suppressNotes  bool
	pullHint       string
	historical     bool
	fileURL        bool
	tryInlineFiles bool
	linked         LinkKinds
}

// Only the outgoing copy receives the projection. Record its kind so a
// refusal can switch representations without losing other attachments.
func (u *userMedia) link(ctx context.Context, p *schema.MessagePartCommon, key, fileID string, kind LinkKinds) error {
	if err := checkAttachmentLive(ctx, u.cc, fileID, key); err != nil {
		return err
	}
	var (
		url string
		err error
	)
	fitImage := kind == ImageLinks && !u.pureImage
	if sURL, handled, serr := u.linkScoped(ctx, key, fileID, fitImage); handled {
		url, err = sURL, serr
	} else if fitImage {
		url, err = u.cc.Images.ModelImageURL(ctx, u.cc.Owner, key)
	} else {
		url, err = u.cc.Images.ModelURL(ctx, u.cc.Owner, key)
	}
	if err != nil {
		return err
	}
	if url == "" {
		return errors.New("model: empty attachment URL")
	}
	p.URL, p.Base64Data = &url, nil
	u.linked |= kind
	return nil
}

// Resolve files before shaping can flatten or discard their parts. Preserve
// every deliverable file, including old ones. An unavailable historical file
// leaves a note in its original position without changing stored history.
func (u *userMedia) projectFiles(ctx context.Context, input []*schema.Message, traits domain.FormatTraits, lastUser int) ([]*schema.Message, error) {
	out := input
	copied := false
	for i, m := range input {
		var parts []schema.MessageInputPart
		for j, p := range m.UserInputMultiContent {
			if p.Type != schema.ChatMessagePartTypeFileURL && p.File == nil {
				continue
			}
			part, err := u.filePart(ctx, m.Role, p, traits)
			if err != nil {
				if i >= lastUser || !errors.Is(err, ErrFileUndeliverable) || ctx.Err() != nil {
					return nil, err
				}
				part = schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: "[historical file omitted: unavailable or unsupported in this request]"}
			}
			if parts == nil {
				parts = slices.Clone(m.UserInputMultiContent)
			}
			parts[j] = part
		}
		if parts != nil {
			if !copied {
				out, copied = slices.Clone(input), true
			}
			n := *m
			n.UserInputMultiContent = parts
			// Mixed user messages use the parts as their source of truth.
			// A cached text summary must not hide an omission after all
			// remaining parts become text.
			if isInputRole(n.Role) && !hasNonText(parts) {
				n.Content = ""
			}
			out[i] = &n
		}
	}
	return out, nil
}

func (u *userMedia) filePart(ctx context.Context, role schema.RoleType, p schema.MessageInputPart, traits domain.FormatTraits) (schema.MessageInputPart, error) {
	if !isInputRole(role) || p.Type != schema.ChatMessagePartTypeFileURL || p.File == nil || p.Image != nil {
		return p, ErrFileUndeliverable
	}
	key, stored := msg.InputBlobKey(p)
	fileID := msg.InputFileID(p)
	fileSize := msg.InputFileSize(p)
	if !stored && (p.File.Base64Data == nil || *p.File.Base64Data == "") && (p.File.URL == nil || *p.File.URL == "") {
		return p, ErrFileUndeliverable
	}
	if stored {
		if err := checkAttachmentLive(ctx, u.cc, fileID, key); errors.Is(err, filesdomain.ErrObjectDeleted) {
			return schema.MessageInputPart{
				Type: schema.ChatMessagePartTypeText,
				Text: deletedAttachmentNote(p.File.Name),
			}, nil
		} else if err != nil {
			return p, err
		}
	}
	if !traits.FileData {
		if u.pullHint != "" && stored {
			return schema.MessageInputPart{
				Type: schema.ChatMessagePartTypeText,
				Text: degradedFileNote(p.File.Name, fileSize, p.File.MIMEType, u.pullHint),
			}, nil
		}
		return p, ErrFileUnsupported
	}
	if stored {
		msg.ClearInputBlobKey(&p)
		clearInputFileMeta(&p)
		file := *p.File
		if err := u.resolveFile(ctx, &file.MessagePartCommon, key, fileID); err != nil {
			if errors.Is(err, filesdomain.ErrObjectDeleted) {
				return schema.MessageInputPart{
					Type: schema.ChatMessagePartTypeText,
					Text: deletedAttachmentNote(file.Name),
				}, nil
			}
			if u.pullHint != "" && errors.Is(err, ErrFileUndeliverable) {
				return schema.MessageInputPart{
					Type: schema.ChatMessagePartTypeText,
					Text: degradedFileNote(file.Name, fileSize, file.MIMEType, u.pullHint),
				}, nil
			}
			return p, err
		}
		p.File = &file
	}
	return p, nil
}

// File delivery is independent of image preferences and fitting. Use the
// original bytes when a file link is unavailable or was refused, except when
// revocation failed (never fall back to cached bytes for a revoked attachment).
func (u *userMedia) resolveFile(ctx context.Context, p *schema.MessagePartCommon, key, fileID string) error {
	if u.fileURL {
		err := u.link(ctx, p, key, fileID, FileLinks)
		if err == nil {
			return nil
		}
		if isRevocationErr(err) || ctx.Err() != nil {
			return err
		}
	}
	err := u.inlineFilePart(ctx, p, key)
	switch {
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case errors.Is(err, filesdomain.ErrTooLarge):
		cause := ErrFileUndeliverable
		if !u.fileURL && u.cc.PublicURLs {
			cause = ErrFileUnsupported
		}
		return fmt.Errorf("%w，文件超过 %d MiB 内联上限，且没有可用的文件链接", cause, filesapp.MaxInlineBytes>>20)
	case err != nil || p.Base64Data == nil || *p.Base64Data == "":
		return ErrFileUndeliverable
	}
	return nil
}
