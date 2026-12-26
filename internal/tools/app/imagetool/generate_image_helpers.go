package imagetool

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cloudwego/eino/schema"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/fstool"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
)

const (
	putImageMaxAttempts = 3
	putImageBaseBackoff = 100 * time.Millisecond
)

var errImageModelNotConfigured error = modelChoiceError{errors.New(
	"no available image generation model is configured; ask the user to enable an image model and bind a channel in model settings",
)}

func formatAvailableImageModels(avail []modelapp.ModelEntry) string {
	if len(avail) == 0 {
		return ""
	}
	parts := make([]string, 0, len(avail))
	for i := range avail {
		key := modelapp.ModelDisplayKey(&avail[i])
		if avail[i].Name != "" && avail[i].Name != key {
			parts = append(parts, fmt.Sprintf("%s (%s)", key, avail[i].Name))
		} else {
			parts = append(parts, key)
		}
	}
	return "; available image models: " + strings.Join(parts, ", ")
}

func imageModelResolutionError(res modelapp.ImageModelResolution) error {
	availHint := formatAvailableImageModels(res.Available)
	switch res.Failure {
	case modelapp.ImageFailureCallNotFound:
		err := fmt.Errorf("image model %q is not in the catalog%s", res.Requested, availHint)
		if len(res.Available) == 0 {
			return modelChoiceError{err}
		}
		return err
	case modelapp.ImageFailureCallNotImage:
		err := fmt.Errorf("model %q does not support image generation%s", res.Requested, availHint)
		if len(res.Available) == 0 {
			return modelChoiceError{err}
		}
		return err
	case modelapp.ImageFailureCallUnavailable:
		err := fmt.Errorf("image model %q has no available channel%s", res.Requested, availHint)
		if len(res.Available) == 0 {
			return modelChoiceError{err}
		}
		return err
	case modelapp.ImageFailureRunNotFound:
		return modelChoiceError{fmt.Errorf("configured image model %q is not available; ask the user to select a default image model in model settings or the session capabilities panel%s", res.Requested, availHint)}
	case modelapp.ImageFailureRunNotImage:
		return modelChoiceError{fmt.Errorf("configured model %q does not support image generation; ask the user to select an image-capable default model in model settings or the session capabilities panel%s", res.Requested, availHint)}
	default:
		return errImageModelNotConfigured
	}
}

// modelChoiceError is a failure the user resolves by choosing another image
// model; its text stays what the model reads.
type modelChoiceError struct{ error }

func (e modelChoiceError) Unwrap() error { return e.error }

// imageErrorOutcome is the result of a failed generate_image call. One the
// user resolves by choosing another image model says so in its display
// (image_gen.needs_model), so the client can offer the choice without
// reading the model-facing text.
func imageErrorOutcome(err error) (toolrt.Outcome, error) {
	o := toolbase.ErrorOutcome(err)
	if !errors.As(err, new(modelChoiceError)) {
		return o, nil
	}
	display, merr := json.Marshal(map[string]ImageGenDisplay{"image_gen": {NeedsModel: true}})
	if merr != nil {
		return toolrt.Outcome{}, fmt.Errorf("encode image_gen display: %w", merr)
	}
	o.Display = display
	return o, nil
}

func resolveReferenceImages(ctx context.Context, d ImageDeps, sc toolrt.Scope, entry *modelapp.ModelEntry, refs []string) ([]schema.MessageInputPart, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	if !entry.Caps.AcceptsImage() || (entry.Caps.Image != nil && entry.Caps.Image.MaxInputImages == 0) {
		return nil, modelChoiceError{fmt.Errorf("image model %q only supports text-to-image generation and does not accept reference_images; omit reference_images or ask the user to switch to a reference-capable image model", modelapp.ModelDisplayKey(entry))}
	}
	maxRefs := defaultMaxRefImages
	if entry.Caps.Image != nil && entry.Caps.Image.MaxInputImages > 0 {
		maxRefs = entry.Caps.Image.MaxInputImages
	}
	if len(refs) > maxRefs {
		return nil, fmt.Errorf("too many reference_images: got %d, model %q supports at most %d", len(refs), modelapp.ModelDisplayKey(entry), maxRefs)
	}
	// Reference images up to MaxFitSourceBytes are accepted here; the model
	// boundary fits them in-place to the model's MaxInputImageBytes cap when
	// inlining.
	maxBytes := int64(filesdomain.MaxFitSourceBytes)
	perms := fstool.FSPerms(sc, d.CloudSpace)
	parts := make([]schema.MessageInputPart, 0, len(refs))
	for _, rawRef := range refs {
		ref := strings.TrimSpace(rawRef)
		if ref == "" {
			return nil, errors.New("reference_images must not contain empty entries")
		}
		parsed, err := resourceuri.Parse(ref)
		if err != nil {
			return nil, fmt.Errorf("reference image %q: %w", ref, err)
		}
		var blobKey, mime string
		switch {
		case parsed.Kind == resourceuri.KindAttachment:
			blobKey, mime, err = resolveConversationRefImage(ctx, d, sc, ref, parsed.Attachment, maxBytes)
		case parsed.Kind == resourceuri.KindSpace:
			if d.CloudSpace == nil {
				return nil, fmt.Errorf("reference image %q cannot be read: File Space is unavailable", ref)
			}
			if !perms.AllowSpaceFS {
				return nil, fmt.Errorf("reference image %q requires file access (%s tool group), which is not enabled for this run; only attachment:/<node_id>/<n> references from conversation history are permitted", ref, toolbase.GroupFS)
			}
			blobKey, mime, err = resolveFilesystemRefImage(ctx, d, sc, ref, parsed, maxBytes)
		case !perms.AllowNativeFS:
			return nil, fmt.Errorf("reference image %q requires file access (%s tool group), which is not enabled for this run; only attachment:/<node_id>/<n> references from conversation history are permitted", ref, toolbase.GroupFS)
		default:
			blobKey, mime, err = resolveFilesystemRefImage(ctx, d, sc, ref, parsed, maxBytes)
		}
		if err != nil {
			return nil, err
		}
		part := schema.MessageInputPart{
			Type:  schema.ChatMessagePartTypeImageURL,
			Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{MIMEType: mime}},
		}
		msg.SetInputBlobKey(&part, blobKey)
		parts = append(parts, part)
	}
	return parts, nil
}

func resolveConversationRefImage(ctx context.Context, d ImageDeps, sc toolrt.Scope, ref string, at resourceuri.AttachmentRef, maxBytes int64) (string, string, error) {
	if d.Conversation == nil || d.Images == nil {
		return "", "", toolbase.ErrNoImageStore
	}
	img, err := d.Conversation.ResolveAttachment(ctx, sc.Owner, sc.Branch, at.Node, at.Index)
	if err != nil {
		if ctx.Err() != nil {
			return "", "", err
		}
		if fstool.IsDeletedAttachmentErr(err) {
			return "", "", fmt.Errorf("reference image %s was deleted by the user and is no longer available", ref)
		}
		return "", "", fmt.Errorf("reference image %s is not available on this conversation branch", ref)
	}
	meta, err := d.Images.Stat(ctx, sc.Owner, img.Key)
	if err != nil {
		if fstool.IsDeletedAttachmentErr(err) {
			return "", "", fmt.Errorf("reference image %s was deleted by the user and is no longer available", ref)
		}
		return "", "", fmt.Errorf("reference image %s: %w", ref, err)
	}
	if meta.Size > maxBytes {
		return "", "", fmt.Errorf("reference image %s exceeds maximum size of %s", ref, toolbase.FormatBytes(maxBytes))
	}
	return img.Key, cmp.Or(img.Mime, meta.MediaType), nil
}

func resolveFilesystemRefImage(ctx context.Context, d ImageDeps, sc toolrt.Scope, ref string, parsed resourceuri.Parsed, maxBytes int64) (string, string, error) {
	var raw []byte
	if parsed.Kind == resourceuri.KindSpace {
		if d.CloudSpace == nil {
			return "", "", fmt.Errorf("reference image %q cannot be read: File Space is unavailable", ref)
		}
		var err error
		raw, err = readSpaceImage(ctx, d.CloudSpace, sc, ref, parsed, maxBytes)
		if err != nil {
			return "", "", fmt.Errorf("read reference image %q: %w", ref, err)
		}
	} else {
		var err error
		raw, err = fstool.ReadWorldImageBytes(ctx, sc, ref, parsed.Path, maxBytes)
		if err != nil {
			return "", "", err
		}
	}
	if err := toolbase.CheckImage(ref, raw); err != nil {
		return "", "", err
	}
	mime := kernel.SniffImage(raw)
	key, err := d.Images.PutImage(ctx, sc.Owner, mime, bytes.NewReader(raw))
	if err != nil {
		return "", "", fmt.Errorf("store reference image %q: %w", ref, err)
	}
	return key, mime, nil
}

// storeGeneratedImages stores each image of reply under the MIME the model
// layer set: the model layer checks an image's bytes where they enter, so
// a paid image is not refused here a second time.
func storeGeneratedImages(ctx context.Context, store toolbase.ImageStore, clock kernel.Clock, owner kernel.OwnerID, reply *schema.Message) ([]storedGeneratedImage, error) {
	if reply == nil {
		return nil, nil
	}
	var out []storedGeneratedImage
	for _, p := range reply.AssistantGenMultiContent {
		if p.Image == nil {
			continue
		}
		c := p.Image.MessagePartCommon
		switch stored, isStored := msg.OutputBlobKey(p); {
		case c.Base64Data != nil && *c.Base64Data != "":
			raw, err := base64.StdEncoding.DecodeString(*c.Base64Data)
			if err != nil {
				return nil, fmt.Errorf("decode generated image: %w", err)
			}
			key, err := putImageWithRetry(ctx, store, clock, owner, c.MIMEType, raw)
			if err != nil {
				return nil, fmt.Errorf("store generated image: %w", err)
			}
			out = append(out, storedGeneratedImage{key: key, mime: c.MIMEType})
		case isStored:
			out = append(out, storedGeneratedImage{key: stored, mime: c.MIMEType})
		}
	}
	return out, nil
}

// putImageWithRetry retries transient blob-store errors finitely after a paid
// image generation succeeded upstream so a brief storage blip does not discard
// the generated image.
func putImageWithRetry(ctx context.Context, store toolbase.ImageStore, clock kernel.Clock, owner kernel.OwnerID, mime string, raw []byte) (string, error) {
	var lastErr error
	for attempt := range putImageMaxAttempts {
		if attempt > 0 {
			backoff := putImageBaseBackoff << (attempt - 1)
			if err := waitBackoff(ctx, clock, backoff); err != nil {
				return "", err
			}
		}
		key, err := store.PutImage(ctx, owner, mime, bytes.NewReader(raw))
		if err == nil {
			return key, nil
		}
		lastErr = err
		if ctx.Err() != nil || !isRetryablePutImageErr(err) {
			return "", err
		}
	}
	return "", lastErr
}

func isRetryablePutImageErr(err error) bool {
	switch {
	case errors.Is(err, context.Canceled),
		errors.Is(err, context.DeadlineExceeded),
		errors.Is(err, filesdomain.ErrTooLarge),
		errors.Is(err, filesdomain.ErrMediaUnsupported),
		errors.Is(err, filesdomain.ErrInvalidDeclaration),
		errors.Is(err, filesdomain.ErrInvalidPath),
		errors.Is(err, filesdomain.ErrProtectedPrefix):
		return false
	}
	return true
}

func waitBackoff(ctx context.Context, clock kernel.Clock, d time.Duration) error {
	if clock == nil || d <= 0 {
		return ctx.Err()
	}
	t := clock.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-t.C():
		return nil
	}
}

func noImagesGeneratedError(entry *modelapp.ModelEntry, reply *schema.Message) error {
	note := strings.TrimSpace(replyText(reply))
	if note != "" {
		return fmt.Errorf("image model %q returned no images: %s", modelapp.ModelDisplayKey(entry), note)
	}
	return fmt.Errorf("image model %q returned no images", modelapp.ModelDisplayKey(entry))
}

func replyText(reply *schema.Message) string {
	if reply == nil {
		return ""
	}
	if reply.Content != "" {
		return reply.Content
	}
	var b strings.Builder
	for _, p := range reply.AssistantGenMultiContent {
		if p.Type == schema.ChatMessagePartTypeText && p.Text != "" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// readSpaceImage reads the space file ref names as the owner, refusing a
// folder and a file over limit.
func readSpaceImage(ctx context.Context, cloud toolbase.CloudSpace, sc toolrt.Scope, display string, ref resourceuri.Parsed, limit int64) ([]byte, error) {
	p, err := fstool.SpaceFilePath(sc, display, ref, toolrt.PathRead)
	if err != nil {
		return nil, err
	}
	v, rc, err := cloud.Read(ctx, sc.Owner, p, 0, filesapp.WholeFile)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	if v.Size > limit {
		return nil, fstool.ErrImageTooLarge(limit)
	}
	return toolbase.ReadBounded(rc, limit, fstool.ErrImageTooLarge(limit))
}
