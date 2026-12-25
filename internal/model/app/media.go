package app

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/cloudwego/eino/schema"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
)

// Link refusals affect one channel and one kind of attachment for this call.
type linkKinds uint8

const (
	imageLinks linkKinds = 1 << iota
	fileLinks
	// A generic refusal of both kinds leaves the failed part unknown.
	mixedRefusal
)

// mediaState is shared by every round and failover attempt of one Bound.
// Keep fitted bytes and delivery decisions here, never projected URLs.
type mediaState struct {
	mu      sync.Mutex
	data    map[mediaCacheKey]inlined
	refused map[domain.ChannelID]linkKinds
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

func (s *mediaState) refuse(ch domain.ChannelID) {
	s.refuseLinks(ch, imageLinks)
}

func (s *mediaState) refuseLinks(ch domain.ChannelID, links linkKinds) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refused == nil {
		s.refused = map[domain.ChannelID]linkKinds{}
	}
	s.refused[ch] |= links
}

func (s *mediaState) refusedBy(ch domain.ChannelID) linkKinds {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refused[ch]
}

// readFile returns a non-image attachment's bytes as base64, reading it at most
// once per call through Images.Read.
func (c *call) readFile(ctx context.Context, key string) (inlined, error) {
	ck := mediaCacheKey{key: key, file: true}
	s := &c.media
	s.mu.Lock()
	v, ok := s.data[ck]
	s.mu.Unlock()
	if ok {
		return v, nil
	}
	data, mime, err := c.r.images.Read(ctx, c.spec.Owner, key)
	if err != nil {
		return inlined{}, err
	}
	v = inlined{b64: base64.StdEncoding.EncodeToString(data), mime: mime}
	s.mu.Lock()
	if s.data == nil {
		s.data = map[mediaCacheKey]inlined{}
	}
	s.data[ck] = v
	s.mu.Unlock()
	return v, nil
}

// readImage returns an image attachment fitted for inline delivery as base64
// along with its actual output MIME and dimensions, reading/fitting it at most
// once per call. Deterministic fit-limit errors are also remembered per call.
func (c *call) readImage(ctx context.Context, key string, maxBytes int64, pureImage bool) (inlined, error) {
	ck := mediaCacheKey{key: key, maxBytes: maxBytes, pureImage: pureImage}
	s := &c.media
	s.mu.Lock()
	v, ok := s.data[ck]
	s.mu.Unlock()
	if ok {
		return v, v.err
	}
	fitted, err := c.r.images.ReadForInline(ctx, c.spec.Owner, key, maxBytes, pureImage)
	if err != nil {
		if filesdomain.IsFitLimitError(err) {
			s.mu.Lock()
			if s.data == nil {
				s.data = map[mediaCacheKey]inlined{}
			}
			s.data[ck] = inlined{err: err}
			s.mu.Unlock()
		}
		return inlined{}, err
	}
	v = inlined{
		b64:        base64.StdEncoding.EncodeToString(fitted.Data),
		mime:       fitted.MIME,
		width:      fitted.Width,
		height:     fitted.Height,
		origWidth:  fitted.OrigWidth,
		origHeight: fitted.OrigHeight,
		resized:    fitted.Resized(),
	}
	s.mu.Lock()
	if s.data == nil {
		s.data = map[mediaCacheKey]inlined{}
	}
	s.data[ck] = v
	s.mu.Unlock()
	return v, nil
}

// inlineImageBudget returns the inline byte limit for the call's model:
// pure-image models use Caps.Image.MaxInputImageBytes (defaulting to 10 MiB);
// all other models use filesdomain.MaxInlineFitBytes (3.5 MiB).
func (c *call) inlineImageBudget() int64 {
	if c.caps.IsPureImage() {
		if c.caps.Image != nil && c.caps.Image.MaxInputImageBytes > 0 {
			return int64(c.caps.Image.MaxInputImageBytes)
		}
		return filesdomain.MaxInlineBytes
	}
	return filesdomain.MaxInlineFitBytes
}

// prepareMedia shapes input for cand and resolves its media parts: tool result
// images always inline (via ReadForInline); user and assistant images inline
// when required (no public URL, URL-less format, multipart pure-image, or
// channel previously refused links) or preferred (cand.InlineImages), and sign
// URLs otherwise. Bare base64 images without blob keys are also validated and
// fitted in-place. An undeliverable user or assistant image fails immediately
// with *ImageUndeliverable so incomplete image turns are never sent upstream.
// Changed messages are copies; input is never mutated.
func (c *call) prepareMedia(ctx context.Context, cand domain.Candidate, input []*schema.Message) ([]*schema.Message, linkKinds, error) {
	refused := c.media.refusedBy(cand.Channel)
	out, linked, err := c.projectMedia(ctx, cand, input, refused)
	if refused != imageLinks|mixedRefusal || !filesdomain.IsFitLimitError(err) || ctx.Err() != nil {
		return out, linked, err
	}
	// The mixed request could not be rebuilt with inline images. In the
	// same attempt try the opposite representation once, without sending
	// any intermediate request or adding to the channel's retry budget.
	out, linked, err = c.projectMedia(ctx, cand, input, fileLinks)
	if err == nil {
		c.media.mu.Lock()
		if c.media.refused[cand.Channel] == refused {
			c.media.refused[cand.Channel] = fileLinks
		}
		c.media.mu.Unlock()
	}
	return out, linked, err
}

func (c *call) projectMedia(ctx context.Context, cand domain.Candidate, input []*schema.Message, refused linkKinds) (
	out []*schema.Message, linked linkKinds, err error) {
	traits := domain.TraitsOf(cand.Format)
	canLink := c.r.linksImages(cand)
	pureImage := c.caps.IsPureImage()
	multipartPure := pureImage && traits.PureImageInlineRef
	mustInline := !canLink || multipartPure || refused&imageLinks != 0
	maxBytes := c.inlineImageBudget()
	lastUserIdx := -1
	for i := len(input) - 1; i >= 0; i-- {
		if input[i].Role == schema.User && !msg.IsInputNotice(input[i]) {
			lastUserIdx = i
			break
		}
	}
	suppressNotes := pureImage || c.spec.SuppressImageNotes
	pullHint := ""
	if !suppressNotes && c.caps.ToolsSupported() {
		pullHint = c.spec.AttachmentPullHint
	}
	u := &userMedia{
		c: c, mustInline: mustInline, inline: mustInline || cand.InlineImages,
		fileURL:  c.r.publicURL && traits.FileURL && refused&fileLinks == 0,
		maxBytes: maxBytes, pureImage: pureImage, suppressNotes: suppressNotes, pullHint: pullHint,
	}
	projected, err := u.projectFiles(ctx, input, traits, lastUserIdx)
	if err != nil {
		return nil, 0, err
	}
	u.tryInlineFiles = refused == imageLinks|mixedRefusal && u.linked&fileLinks != 0 && canLink && !multipartPure
	out = shapeForModel(projected)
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
			out[i] = c.toolShape(ctx, m, maxBytes)
			continue
		}
		u.historical = i < lastUserIdx
		if out[i], err = rewrite(ctx, m, u); err != nil {
			return nil, 0, err
		}
	}
	return out, u.linked, nil
}

// linksImages reports whether cand can send a user's stored image as a
// signed link: the deployment's URLs are public and the format takes image
// URLs.
func (r *Router) linksImages(cand domain.Candidate) bool {
	return !domain.InlineImage(r.publicURL, domain.TraitsOf(cand.Format).ImageURL)
}

type userMedia struct {
	c              *call
	mustInline     bool
	inline         bool
	maxBytes       int64
	pureImage      bool
	suppressNotes  bool
	pullHint       string
	historical     bool
	fileURL        bool
	tryInlineFiles bool
	linked         linkKinds
}

// Only the outgoing copy receives the projection. Record its kind so a
// refusal can switch representations without losing other attachments.
func (u *userMedia) link(ctx context.Context, p *schema.MessagePartCommon, key, fileID string, kind linkKinds) error {
	if err := u.c.checkAttachmentLive(ctx, fileID, key); err != nil {
		return err
	}
	var (
		url string
		err error
	)
	fitImage := kind == imageLinks && !u.pureImage
	if sURL, handled, serr := u.linkScoped(ctx, key, fileID, fitImage); handled {
		url, err = sURL, serr
	} else if fitImage {
		url, err = u.c.r.images.ModelImageURL(ctx, u.c.spec.Owner, key)
	} else {
		url, err = u.c.r.images.ModelURL(ctx, u.c.spec.Owner, key)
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

func isDefinitiveLocalImageErr(err error) bool {
	return errors.Is(err, filesdomain.ErrNotFound) ||
		errors.Is(err, ErrNotFound) ||
		errors.Is(err, filesdomain.ErrForbiddenKey) ||
		errors.Is(err, filesdomain.ErrImageDecode)
}

func resizedImageNote(v inlined, pullHint string) string {
	if !v.resized {
		return ""
	}
	if pullHint != "" {
		return fmt.Sprintf("[image resized for delivery: original %dx%d -> %dx%d; %s]",
			v.origWidth, v.origHeight, v.width, v.height, pullHint)
	}
	return fmt.Sprintf("[image resized for delivery: original %dx%d -> %dx%d]",
		v.origWidth, v.origHeight, v.width, v.height)
}

// resolveImage resolves one stored image part (key) into inline fitted bytes or
// a signed URL. When allowUserNotes is true (non-pure-image user input), it
// also returns an optional resize note or degrades fit-limit failures into an
// explanatory omission note when pullHint is set or a historical image
// exceeds source byte or pixel limits, so it cannot lock a branch.
func (u *userMedia) resolveImage(ctx context.Context, p *schema.MessagePartCommon, key, fileID string, index int, allowUserNotes bool) (note string, omitted bool, err error) {
	if err := u.c.checkAttachmentLive(ctx, fileID, key); errors.Is(err, filesdomain.ErrObjectDeleted) {
		return deletedAttachmentNote("image"), true, nil
	} else if err != nil {
		return "", false, err
	}
	handleFitErr := func(rerr error) (string, bool, error) {
		if u.tryInlineFiles && !u.historical && filesdomain.IsFitLimitError(rerr) {
			return "", false, rerr
		}
		if allowUserNotes && !u.pureImage && filesdomain.IsFitLimitError(rerr) {
			if u.pullHint != "" {
				return fmt.Sprintf("[image omitted: %s; %s]", classifyImage(index, u.maxBytes, rerr).omitted(), u.pullHint), true, nil
			}
			if u.historical && (errors.Is(rerr, filesdomain.ErrImagePixelsTooLarge) || errors.Is(rerr, filesdomain.ErrTooLarge)) {
				return fmt.Sprintf("[image omitted: %s]", classifyImage(index, u.maxBytes, rerr).omitted()), true, nil
			}
		}
		return "", false, wrapImageUndeliverable(ctx, index, u.maxBytes, rerr)
	}
	var rerr error
	if u.inline {
		var v inlined
		if v, rerr = u.inlineImagePart(ctx, p, key); rerr == nil {
			if allowUserNotes && !u.suppressNotes {
				return resizedImageNote(v, u.pullHint), false, nil
			}
			return "", false, nil
		}
		if u.mustInline || isDefinitiveLocalImageErr(rerr) || (u.pullHint != "" && errors.Is(rerr, filesdomain.ErrImagePixelsTooLarge)) {
			return handleFitErr(rerr)
		}
		// Channel merely preferred InlineImages on a link-capable route and
		// inline delivery hit a size/fit limit or transient read error: fall
		// back to signing a URL before giving up.
		if serr := u.link(ctx, p, key, fileID, imageLinks); serr == nil {
			return "", false, nil
		}
		return handleFitErr(rerr)
	}
	if err := u.link(ctx, p, key, fileID, imageLinks); err == nil {
		return "", false, nil
	}
	var v inlined
	if v, rerr = u.inlineImagePart(ctx, p, key); rerr != nil {
		return handleFitErr(rerr)
	}
	if allowUserNotes && !u.suppressNotes {
		return resizedImageNote(v, u.pullHint), false, nil
	}
	return "", false, nil
}

// fitBareBase64 validates and fits a bare base64 image without allocating past
// MaxFitSourceBytes and canonicalizes non-standard (URL-safe/unpadded/data-URI)
// encodings into standard padded base64 for downstream protocol encoders.
func fitBareBase64(ctx context.Context, rawIn string, maxBytes int64, pureImage bool, index int) (inlined, error) {
	rawB64 := strings.TrimSpace(rawIn)
	hasPrefix := false
	if strings.HasPrefix(rawB64, "data:") {
		_, data, ok := strings.Cut(rawB64, ",")
		if !ok {
			return inlined{}, &ImageUndeliverable{Index: index, Reason: ImageReasonDecodeFailed}
		}
		rawB64 = data
		hasPrefix = true
	}
	if rawB64 == "" {
		return inlined{}, &ImageUndeliverable{Index: index, Reason: ImageReasonDecodeFailed}
	}
	// Bound decoded size before allocating the decoded byte slice.
	est := kernel.Base64DecodedLen(rawB64)
	if est > filesdomain.MaxFitSourceBytes {
		return inlined{}, &ImageUndeliverable{Index: index, Reason: ImageReasonTooLarge, Size: est, Limit: filesdomain.MaxFitSourceBytes}
	}
	raw, err := kernel.DecodeBase64(rawB64)
	if err != nil || len(raw) == 0 {
		return inlined{}, &ImageUndeliverable{Index: index, Reason: ImageReasonDecodeFailed}
	}
	if int64(len(raw)) > filesdomain.MaxFitSourceBytes {
		return inlined{}, &ImageUndeliverable{Index: index, Reason: ImageReasonTooLarge, Size: int64(len(raw)), Limit: filesdomain.MaxFitSourceBytes}
	}
	limits := filesapp.InlineFitLimits(maxBytes)
	if pureImage {
		limits = filesapp.PureImageFitLimits(maxBytes)
	}
	fitted, err := filesapp.FitImage(ctx, raw, limits)
	if err != nil {
		return inlined{}, wrapImageUndeliverable(ctx, index, maxBytes, err)
	}
	b64 := rawB64
	if !fitted.Passthrough || hasPrefix || !isStdBase64(rawB64) {
		b64 = base64.StdEncoding.EncodeToString(fitted.Data)
	}
	return inlined{
		b64:        b64,
		mime:       fitted.MIME,
		width:      fitted.Width,
		height:     fitted.Height,
		origWidth:  fitted.OrigWidth,
		origHeight: fitted.OrigHeight,
		resized:    fitted.Resized(),
	}, nil
}

func isStdBase64(s string) bool {
	return len(s)%4 == 0 && !strings.ContainsAny(s, "-_\r\n \t")
}

// resolveBareBase64 validates and fits an inline base64 image that has no blob
// key so it cannot bypass fitting or pixel/format validation. Because bare
// base64 images have no attachment URI, any resize note omits pullHint.
func (u *userMedia) resolveBareBase64(ctx context.Context, p *schema.MessagePartCommon, index int, allowUserNotes bool) (string, error) {
	rawIn := ""
	if p.Base64Data != nil {
		rawIn = *p.Base64Data
	}
	v, err := fitBareBase64(ctx, rawIn, u.maxBytes, u.pureImage, index)
	if err != nil {
		return "", err
	}
	b64 := v.b64
	p.Base64Data = &b64
	p.URL = nil
	p.MIMEType = v.mime
	if allowUserNotes && !u.suppressNotes {
		return resizedImageNote(v, ""), nil
	}
	return "", nil
}

// ErrFileUndeliverable is safe to expose without a storage key or URL.
var ErrFileUndeliverable = errors.New("文件附件无法发送给模型")

// A different candidate can help only when the available representation is
// incompatible with this one. Missing data and invalid parts stay local.
var errFileUnsupported = fmt.Errorf("%w，当前渠道不支持此文件的发送方式", ErrFileUndeliverable)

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
		if err := u.c.checkAttachmentLive(ctx, fileID, key); errors.Is(err, filesdomain.ErrObjectDeleted) {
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
		return p, errFileUnsupported
	}
	if stored {
		msg.ClearInputBlobKey(&p)
		clearInputFileMeta(&p)
		file := *p.File
		if err := u.resolveFile(ctx, &file.MessagePartCommon, key, fileID); err != nil {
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
// original bytes when a file link is unavailable or was refused.
func (u *userMedia) resolveFile(ctx context.Context, p *schema.MessagePartCommon, key, fileID string) error {
	if u.fileURL {
		if err := u.link(ctx, p, key, fileID, fileLinks); err == nil {
			return nil
		}
	}
	err := u.inlineFilePart(ctx, p, key)
	switch {
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case errors.Is(err, filesdomain.ErrTooLarge):
		cause := ErrFileUndeliverable
		if !u.fileURL && u.c.r.publicURL {
			cause = errFileUnsupported
		}
		return fmt.Errorf("%w，文件超过 %d MiB 内联上限，且没有可用的文件链接", cause, filesapp.MaxInlineBytes>>20)
	case err != nil || p.Base64Data == nil || *p.Base64Data == "":
		return ErrFileUndeliverable
	}
	return nil
}

func (u *userMedia) inlineImagePart(ctx context.Context, p *schema.MessagePartCommon, key string) (inlined, error) {
	v, err := u.c.readImage(ctx, key, u.maxBytes, u.pureImage)
	if err == nil {
		b64 := v.b64
		p.URL, p.Base64Data, p.MIMEType = nil, &b64, v.mime
	}
	return v, err
}

func (u *userMedia) inlineFilePart(ctx context.Context, p *schema.MessagePartCommon, key string) error {
	v, err := u.c.readFile(ctx, key)
	if err == nil {
		mime := p.MIMEType
		if mime == "" {
			mime = v.mime
		}
		p.URL, p.Base64Data, p.MIMEType = nil, &v.b64, mime
	}
	return err
}

// toolShape is how a model receives a tool result with images: no Content, its
// text then its images, each base64 (using ReadForInline's actual MIME) and
// nothing else, so every round sends the same bytes. An image that cannot be
// read is said in the text instead.
func (c *call) toolShape(ctx context.Context, m *schema.Message, maxBytes int64) *schema.Message {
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
			if err := c.checkAttachmentLive(ctx, fileID, key); err != nil {
				if errors.Is(err, filesdomain.ErrObjectDeleted) {
					fmt.Fprintf(&text, "\n%s", deletedAttachmentNote("image"))
				} else {
					fmt.Fprintf(&text, "\n[image omitted: %s]", classifyImage(0, maxBytes, err).omitted())
				}
				continue
			}
			v, err := c.readImage(ctx, key, maxBytes, false)
			if err != nil {
				fmt.Fprintf(&text, "\n[image omitted: %s]", classifyImage(0, maxBytes, err).omitted())
				continue
			}
			images = append(images, schema.MessageInputPart{Type: schema.ChatMessagePartTypeImageURL,
				Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{
					Base64Data: &v.b64, MIMEType: v.mime}}})
		}
	}
	s := *m
	s.Content = ""
	s.UserInputMultiContent = append([]schema.MessageInputPart{
		{Type: schema.ChatMessagePartTypeText, Text: text.String()}}, images...)
	return &s
}

func hasBlob(m *schema.Message) bool {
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
	if hasBlob(m) {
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
