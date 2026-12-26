package media

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/cloudwego/eino/schema"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/model/domain"
)

// readFile returns a non-image attachment's bytes as base64, reading it at most
// once per call through Images.Read.
func (s *State) readFile(ctx context.Context, cc CallContext, key string) (inlined, error) {
	ck := mediaCacheKey{key: key, file: true}
	s.mu.Lock()
	v, ok := s.data[ck]
	s.mu.Unlock()
	if ok {
		return v, nil
	}
	data, mime, err := cc.Images.Read(ctx, cc.Owner, key)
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
func (s *State) readImage(ctx context.Context, cc CallContext, key string, maxBytes int64, pureImage bool) (inlined, error) {
	ck := mediaCacheKey{key: key, maxBytes: maxBytes, pureImage: pureImage}
	s.mu.Lock()
	v, ok := s.data[ck]
	s.mu.Unlock()
	if ok {
		return v, v.err
	}
	fitted, err := cc.Images.ReadForInline(ctx, cc.Owner, key, maxBytes, pureImage)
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
func inlineImageBudget(caps domain.Capabilities) int64 {
	if caps.IsPureImage() {
		if caps.Image != nil && caps.Image.MaxInputImageBytes > 0 {
			return int64(caps.Image.MaxInputImageBytes)
		}
		return filesdomain.MaxInlineBytes
	}
	return filesdomain.MaxInlineFitBytes
}

func isDefinitiveLocalImageErr(err error) bool {
	return errors.Is(err, filesdomain.ErrNotFound) ||
		errors.Is(err, control.ErrNotFound) ||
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
	if err := checkAttachmentLive(ctx, u.cc, fileID, key); errors.Is(err, filesdomain.ErrObjectDeleted) {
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
		return "", false, WrapImageUndeliverable(ctx, index, u.maxBytes, rerr)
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
		if serr := u.link(ctx, p, key, fileID, ImageLinks); serr == nil {
			return "", false, nil
		} else if errors.Is(serr, filesdomain.ErrObjectDeleted) {
			return deletedAttachmentNote("image"), true, nil
		} else if isRevocationErr(serr) || ctx.Err() != nil {
			return "", false, serr
		}
		return handleFitErr(rerr)
	}
	if lerr := u.link(ctx, p, key, fileID, ImageLinks); lerr == nil {
		return "", false, nil
	} else if errors.Is(lerr, filesdomain.ErrObjectDeleted) {
		return deletedAttachmentNote("image"), true, nil
	} else if isRevocationErr(lerr) || ctx.Err() != nil {
		return "", false, lerr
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
		return inlined{}, WrapImageUndeliverable(ctx, index, maxBytes, err)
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

func (u *userMedia) inlineImagePart(ctx context.Context, p *schema.MessagePartCommon, key string) (inlined, error) {
	v, err := u.s.readImage(ctx, u.cc, key, u.maxBytes, u.pureImage)
	if err == nil {
		b64 := v.b64
		p.URL, p.Base64Data, p.MIMEType = nil, &b64, v.mime
	}
	return v, err
}

func (u *userMedia) inlineFilePart(ctx context.Context, p *schema.MessagePartCommon, key string) error {
	v, err := u.s.readFile(ctx, u.cc, key)
	if err == nil {
		mime := p.MIMEType
		if mime == "" {
			mime = v.mime
		}
		p.URL, p.Base64Data, p.MIMEType = nil, &v.b64, mime
	}
	return err
}
