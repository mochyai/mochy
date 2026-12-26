package media

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/cloudwego/eino/schema"

	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
)

// LinkKinds records which kinds of attachment URLs were sent or refused on a
// channel during a single call.
type LinkKinds uint8

const (
	ImageLinks LinkKinds = 1 << iota
	FileLinks
	// MixedRefusal marks a generic refusal when both kinds were sent and the
	// upstream did not identify which link failed.
	MixedRefusal
)

// ErrFileUndeliverable is safe to expose without a storage key or URL.
var ErrFileUndeliverable = errors.New("文件附件无法发送给模型")

// ErrFileUnsupported marks a file whose available representation is
// incompatible with the current candidate; another candidate may succeed.
var ErrFileUnsupported = fmt.Errorf("%w，当前渠道不支持此文件的发送方式", ErrFileUndeliverable)

// State is shared by every round and failover attempt of one Bound.
// Keep fitted bytes and delivery decisions here, never projected URLs.
type State struct {
	mu      sync.Mutex
	data    map[mediaCacheKey]inlined
	refused map[domain.ChannelID]LinkKinds
}

type mediaCacheKey struct {
	key       string
	file      bool
	maxBytes  int64
	pureImage bool
}

type inlined struct {
	b64        string
	mime       string
	width      int
	height     int
	origWidth  int
	origHeight int
	resized    bool
	err        error
}

// Refuse records that ch refused image links for this call.
func (s *State) Refuse(ch domain.ChannelID) {
	s.RefuseLinks(ch, ImageLinks)
}

// RefuseLinks records that ch refused the specified link kinds for this call.
func (s *State) RefuseLinks(ch domain.ChannelID, links LinkKinds) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refused == nil {
		s.refused = map[domain.ChannelID]LinkKinds{}
	}
	s.refused[ch] |= links
}

// RefusedBy returns the link kinds ch has refused during this call.
func (s *State) RefusedBy(ch domain.ChannelID) LinkKinds {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refused[ch]
}

// LinksImages reports whether cand can send a user's stored image as a
// signed link: the deployment's URLs are public and the format takes image
// URLs.
func LinksImages(publicURLs bool, cand domain.Candidate) bool {
	return !domain.InlineImage(publicURLs, domain.TraitsOf(cand.Format).ImageURL)
}

// Prepare shapes input for cand and resolves its media parts: tool result
// images always inline (via ReadForInline); user and assistant images inline
// when required (no public URL, URL-less format, multipart pure-image, or
// channel previously refused links) or preferred (cand.InlineImages), and sign
// URLs otherwise. Bare base64 images without blob keys are also validated and
// fitted in-place. An undeliverable user or assistant image fails immediately
// with *ImageUndeliverable so incomplete image turns are never sent upstream.
// Changed messages are copies; input is never mutated.
func (s *State) Prepare(ctx context.Context, cc CallContext, cand domain.Candidate, input []*schema.Message) ([]*schema.Message, LinkKinds, error) {
	refused := s.RefusedBy(cand.Channel)
	out, linked, err := s.projectMedia(ctx, cc, cand, input, refused)
	if refused != ImageLinks|MixedRefusal || !filesdomain.IsFitLimitError(err) || ctx.Err() != nil {
		return out, linked, err
	}
	// The mixed request could not be rebuilt with inline images. In the
	// same attempt try the opposite representation once, without sending
	// any intermediate request or adding to the channel's retry budget.
	out, linked, err = s.projectMedia(ctx, cc, cand, input, FileLinks)
	if err == nil {
		s.mu.Lock()
		if s.refused[cand.Channel] == refused {
			s.refused[cand.Channel] = FileLinks
		}
		s.mu.Unlock()
	}
	return out, linked, err
}

func (s *State) projectMedia(ctx context.Context, cc CallContext, cand domain.Candidate, input []*schema.Message, refused LinkKinds) (
	out []*schema.Message, linked LinkKinds, err error) {
	traits := domain.TraitsOf(cand.Format)
	canLink := LinksImages(cc.PublicURLs, cand)
	pureImage := cc.Caps.IsPureImage()
	multipartPure := pureImage && traits.PureImageInlineRef
	mustInline := !canLink || multipartPure || refused&ImageLinks != 0
	maxBytes := inlineImageBudget(cc.Caps)
	lastUserIdx := -1
	for i := len(input) - 1; i >= 0; i-- {
		if input[i].Role == schema.User && !msg.IsInputNotice(input[i]) {
			lastUserIdx = i
			break
		}
	}
	suppressNotes := pureImage || cc.SuppressImageNotes
	pullHint := ""
	if !suppressNotes && cc.Caps.ToolsSupported() {
		pullHint = cc.AttachmentPullHint
	}
	u := &userMedia{
		s: s, cc: cc, mustInline: mustInline, inline: mustInline || cand.InlineImages,
		fileURL:  cc.PublicURLs && traits.FileURL && refused&FileLinks == 0,
		maxBytes: maxBytes, pureImage: pureImage, suppressNotes: suppressNotes, pullHint: pullHint,
	}
	projected, err := u.projectFiles(ctx, input, traits, lastUserIdx)
	if err != nil {
		return nil, 0, err
	}
	u.tryInlineFiles = refused == ImageLinks|MixedRefusal && u.linked&FileLinks != 0 && canLink && !multipartPure
	out = ShapeForModel(projected)
	copied := false
	for i, m := range out {
		notice := msg.IsInputNotice(m)
		if !needsMedia(m) {
			if notice {
				if !copied {
					out, copied = slices.Clone(out), true
				}
				out[i] = msg.ClearInputNotice(m)
			}
			continue
		}
		if !copied {
			out, copied = slices.Clone(out), true
		}
		if notice {
			m = msg.ClearInputNotice(m)
		}
		if m.Role == schema.Tool {
			out[i] = s.toolShape(ctx, cc, m, maxBytes)
			continue
		}
		u.historical = i < lastUserIdx
		if out[i], err = rewrite(ctx, m, u); err != nil {
			return nil, 0, err
		}
	}
	return out, u.linked, nil
}

// toolShape is how a model receives a tool result with images: no Content, its
// text then its images, each base64 (using ReadForInline's actual MIME) and
// nothing else, so every round sends the same bytes. An image that cannot be
// read is said in the text instead.
func (s *State) toolShape(ctx context.Context, cc CallContext, m *schema.Message, maxBytes int64) *schema.Message {
	var text strings.Builder
	text.WriteString(m.Content)
	var images []schema.MessageInputPart
	for _, p := range m.UserInputMultiContent {
		switch {
		case p.Type == schema.ChatMessagePartTypeText:
			text.WriteString(p.Text)
		case p.Image == nil:
			continue
		default:
			key, ok := msg.InputBlobKey(p)
			if !ok {
				if p.Image.Base64Data != nil {
					v, err := fitBareBase64(ctx, *p.Image.Base64Data, maxBytes, false, len(images)+1)
					if err != nil {
						fmt.Fprintf(&text, "\n[image omitted: %s]", classifyImage(0, maxBytes, err).omitted())
						continue
					}
					b64 := v.b64
					images = append(images, schema.MessageInputPart{Type: schema.ChatMessagePartTypeImageURL,
						Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{
							Base64Data: &b64, MIMEType: v.mime}}})
					continue
				}
				images = append(images, p)
				continue
			}
			fileID := msg.InputFileID(p)
			if err := checkAttachmentLive(ctx, cc, fileID, key); err != nil {
				if errors.Is(err, filesdomain.ErrObjectDeleted) {
					fmt.Fprintf(&text, "\n%s", deletedAttachmentNote("image"))
				} else {
					fmt.Fprintf(&text, "\n[image omitted: %s]", classifyImage(0, maxBytes, err).omitted())
				}
				continue
			}
			v, err := s.readImage(ctx, cc, key, maxBytes, false)
			if err != nil {
				fmt.Fprintf(&text, "\n[image omitted: %s]", classifyImage(0, maxBytes, err).omitted())
				continue
			}
			images = append(images, schema.MessageInputPart{Type: schema.ChatMessagePartTypeImageURL,
				Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{
					Base64Data: &v.b64, MIMEType: v.mime}}})
		}
	}
	out := *m
	out.Content = ""
	out.UserInputMultiContent = append([]schema.MessageInputPart{
		{Type: schema.ChatMessagePartTypeText, Text: text.String()}}, images...)
	return &out
}

// HasBlob reports whether m carries any internal blob key on input or output parts.
func HasBlob(m *schema.Message) bool {
	for _, p := range m.UserInputMultiContent {
		if _, ok := msg.InputBlobKey(p); ok {
			return true
		}
	}
	for _, p := range m.AssistantGenMultiContent {
		if _, ok := msg.OutputBlobKey(p); ok {
			return true
		}
	}
	return false
}

func needsMedia(m *schema.Message) bool {
	if HasBlob(m) {
		return true
	}
	for _, p := range m.UserInputMultiContent {
		if p.Image != nil && p.Image.Base64Data != nil {
			return true
		}
	}
	for _, p := range m.AssistantGenMultiContent {
		if p.Image != nil && p.Image.Base64Data != nil {
			return true
		}
	}
	return false
}

// rewrite copies m deep enough that u may resolve its media parts, clearing
// internal blob keys on both input and output parts before resolving so they
// can never leak to an upstream model. For user input messages, a fresh parts
// slice is built so downscale notes or pullable omissions preserve part order
// without mutating m across retries.
func rewrite(ctx context.Context, m *schema.Message, u *userMedia) (*schema.Message, error) {
	c := *m
	if len(m.UserInputMultiContent) > 0 {
		allowUserNotes := isInputRole(m.Role)
		parts := make([]schema.MessageInputPart, 0, len(m.UserInputMultiContent))
		imgIdx := 0
		for _, orig := range m.UserInputMultiContent {
			p := orig
			if p.Image != nil {
				imgIdx++
			}
			key, hasKey := msg.InputBlobKey(p)
			if hasKey {
				fileID := msg.InputFileID(p)
				msg.ClearInputBlobKey(&p)
				clearInputFileMeta(&p)
				if p.Image != nil {
					img := *p.Image
					note, omitted, err := u.resolveImage(ctx, &img.MessagePartCommon, key, fileID, imgIdx, allowUserNotes)
					if err != nil {
						return nil, err
					}
					if omitted {
						parts = append(parts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: note})
						continue
					}
					p.Image = &img
					parts = append(parts, p)
					if note != "" {
						parts = append(parts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: note})
					}
					continue
				}
				parts = append(parts, p)
				continue
			}
			if p.Image != nil && p.Image.Base64Data != nil {
				img := *p.Image
				note, err := u.resolveBareBase64(ctx, &img.MessagePartCommon, imgIdx, allowUserNotes)
				if err != nil {
					return nil, err
				}
				p.Image = &img
				parts = append(parts, p)
				if note != "" {
					parts = append(parts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: note})
				}
				continue
			}
			parts = append(parts, p)
		}
		c.UserInputMultiContent = parts
	}
	if len(m.AssistantGenMultiContent) > 0 {
		c.AssistantGenMultiContent = slices.Clone(m.AssistantGenMultiContent)
		imgIdx := 0
		for i := range c.AssistantGenMultiContent {
			p := &c.AssistantGenMultiContent[i]
			if p.Image != nil {
				imgIdx++
			}
			key, hasKey := msg.OutputBlobKey(*p)
			if hasKey {
				fileID := msg.OutputFileID(*p)
				msg.ClearOutputBlobKey(p)
				clearOutputFileMeta(p)
				if p.Image != nil {
					img := *p.Image
					note, omitted, err := u.resolveImage(ctx, &img.MessagePartCommon, key, fileID, imgIdx, false)
					if err != nil {
						return nil, err
					}
					if omitted {
						*p = schema.MessageOutputPart{Type: schema.ChatMessagePartTypeText, Text: note}
						continue
					}
					p.Image = &img
				}
				continue
			}
			if p.Image != nil && p.Image.Base64Data != nil {
				img := *p.Image
				if _, err := u.resolveBareBase64(ctx, &img.MessagePartCommon, imgIdx, false); err != nil {
					return nil, err
				}
				p.Image = &img
			}
		}
	}
	return &c, nil
}
