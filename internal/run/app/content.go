package app

import (
	"fmt"
	"strings"

	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/run/domain"
)

// content of m as the inbox stores it: Text is m's Content, or else its
// text parts joined (domain.JoinText); Files holds each stored image as
// imageFile and each inline one (its store failed) as
// inboxdomain.InlineImage; Attachments holds non-image stored files;
// PartOrder records the exact interleaved order of image and file parts when
// both are present and is nil for single-kind messages. Quoted names, for
// each image at the same place in Files, the attachment it quotes
// (msg.InputQuotedRef), and is nil when no image quotes one. Any other part
// is rejected.
func content(m *msg.Message) (inboxdomain.Content, error) {
	texts := make([]string, 0, len(m.UserInputMultiContent))
	var files []string
	var imageMetas []inboxdomain.ImageMeta
	anyImageMeta := false
	var attachments []inboxdomain.Attachment
	var order []inboxdomain.PartKind
	var quoted []*resourceuri.AttachmentRef
	anyQuoted := false
	for _, p := range m.UserInputMultiContent {
		switch {
		case p.Type == "text": // eino ChatMessagePartTypeText; run/app links no eino
			if p.Text != "" {
				texts = append(texts, p.Text)
			}
		case p.Type == "image_url" && p.Image != nil && p.Image.Base64Data != nil && p.Image.URL == nil:
			bare, ok := domain.ImageMIME(p.Image.MIMEType)
			if !ok {
				return inboxdomain.Content{}, fmt.Errorf("run: %w: %w: %s", ErrUnsupportedContent, domain.ErrImageMIME, p.Image.MIMEType)
			}
			files = append(files, inboxdomain.InlineImage(bare, *p.Image.Base64Data))
			im := inboxdomain.ImageMeta{
				FileID: msg.InputFileID(p),
				Size:   msg.InputFileSize(p),
			}
			if im != (inboxdomain.ImageMeta{}) {
				anyImageMeta = true
			}
			imageMetas = append(imageMetas, im)
			quoted = append(quoted, nil)
			order = append(order, inboxdomain.PartImage)
		case p.Type == "image_url" && p.Image != nil && p.Image.Base64Data == nil && p.Image.URL == nil:
			key, ok := msg.InputBlobKey(p)
			if !ok {
				return inboxdomain.Content{}, fmt.Errorf("run: %w: image without data or key", ErrUnsupportedContent)
			}
			f, err := imageFile(p.Image.MIMEType, key)
			if err != nil {
				return inboxdomain.Content{}, err
			}
			files = append(files, f)
			im := inboxdomain.ImageMeta{
				FileID: msg.InputFileID(p),
				Size:   msg.InputFileSize(p),
			}
			if im != (inboxdomain.ImageMeta{}) {
				anyImageMeta = true
			}
			imageMetas = append(imageMetas, im)
			var q *resourceuri.AttachmentRef
			if ref := msg.InputQuotedRef(p); !ref.IsZero() {
				q, anyQuoted = &ref, true
			}
			quoted = append(quoted, q)
			order = append(order, inboxdomain.PartImage)
		case p.Type == "file_url" && p.File != nil && p.File.Base64Data == nil && p.File.URL == nil:
			key, ok := msg.InputBlobKey(p)
			key = strings.TrimSpace(key)
			if !ok || key == "" {
				return inboxdomain.Content{}, fmt.Errorf("run: %w: file without stored key", ErrUnsupportedContent)
			}
			attachments = append(attachments, inboxdomain.Attachment{
				Key:    key,
				FileID: msg.InputFileID(p),
				Name:   p.File.Name,
				Mime:   p.File.MIMEType,
				Size:   msg.InputFileSize(p),
			})
			order = append(order, inboxdomain.PartFile)
		default:
			return inboxdomain.Content{}, fmt.Errorf("run: %w: %q", ErrUnsupportedContent, p.Type)
		}
	}
	if !anyImageMeta {
		imageMetas = nil
	}
	if !anyQuoted {
		quoted = nil
	}
	if len(files) == 0 || len(attachments) == 0 {
		order = nil
	}
	c := inboxdomain.Content{
		Text:        m.Content,
		Files:       files,
		ImageMetas:  imageMetas,
		Attachments: attachments,
		PartOrder:   order,
		Quoted:      quoted,
	}
	if c.Text == "" {
		c.Text = domain.JoinText(texts)
	}
	return c, nil
}

// imageFile is a stored image as an inbox file entry: "<mime>;<key>",
// the bare type, which holds no ';'.
func imageFile(mime, key string) (string, error) {
	bare, ok := domain.ImageMIME(mime)
	if !ok {
		return "", fmt.Errorf("run: %w: %w: %s", ErrUnsupportedContent, domain.ErrImageMIME, mime)
	}
	return bare + ";" + key, nil
}
