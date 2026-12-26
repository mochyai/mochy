package loop

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/runevent"
)

// CUSTOM event names the loop sends besides those runevent names.
const (
	// RunRetryName announces a retry of a model request (old run_retry),
	// ProviderFallbackName a move to another channel (old
	// provider_fallback), RunStoppedName how the run stopped on its
	// channels, just before its RUN_ERROR (old run_stopped).
	RunRetryName         = "run_retry"
	ProviderFallbackName = "provider_fallback"
	RunStoppedName       = "run_stopped"
	// ContextStateName announces the active branch instructions hash whenever
	// an Epoch opens or a SetInstructions Delta commits.
	ContextStateName = "context_state"
)

// ContextState is the value of context_state. EpochHasMemory is omitted when
// false so memory-off streams keep their single-field JSON wire shape.
type ContextState struct {
	InstructionsHash string `json:"instructions_hash"`
	EpochHasMemory   bool   `json:"epoch_has_memory,omitempty"`
}

// resultMedia stores the images of a tool result by key and returns them
// as the result node's parts, in order. An image the tool already stored
// keeps its key; inline bytes go through Attachments, idempotent per exec
// and part. An image that is neither is dropped: history holds keys only.
func (a *attempt) resultMedia(ctx context.Context, exec string, r *schema.ToolResult) (wire.Parts, error) {
	if r == nil {
		return nil, nil
	}
	var out wire.Parts
	for i, p := range r.Parts {
		switch {
		case p.Type == schema.ToolPartTypeImage && p.Image != nil:
			img := p.Image.MessagePartCommon
			var key string
			switch k, ok := msg.ToolBlobKey(p); {
			case ok:
				key = k
			case img.Base64Data != nil:
				k, err := a.putBase64(ctx, fmt.Sprintf("%s/%d", exec, i), img.MIMEType, *img.Base64Data)
				if err != nil {
					return nil, fmt.Errorf("store tool image: %w", err)
				}
				key = k
			default:
				a.d.log.Warn("tool image is not stored; dropped", "run", a.spec.Run, "exec", exec)
				continue
			}
			out = append(out, wire.Image{Key: key, Mime: img.MIMEType, SourceRef: msg.ToolSourceRef(p)})
		case p.Type == schema.ToolPartTypeFile && p.File != nil:
			f, ok := msg.ToolFileMeta(p)
			if !ok {
				a.d.log.Warn("tool file is not stored; dropped", "run", a.spec.Run, "exec", exec)
				continue
			}
			out = append(out, f)
		}
	}
	return out, nil
}

// shownImage is img, attachment idx of node, as a stream stores it. A
// scaled copy also records its original's blob key, which origin finds on
// the run's path, so a client merges the two.
func shownImage(node kernel.NodeID, idx int, img wire.Image,
	origin func(resourceuri.AttachmentRef) (string, bool)) runevent.ShownImage {
	s := runevent.ShownImage{MIMEType: img.Mime, Key: img.Key,
		Attach: resourceuri.AttachmentRef{Node: node, Index: idx}, Source: img.SourceRef}
	if !img.SourceRef.IsZero() && origin != nil {
		if key, ok := origin(img.SourceRef); ok {
			s.OriginBlobKey = key
		}
	}
	return s
}

// shownImages lists a result node's stored images for its metadata.
func shownImages(n wire.Node, origin func(resourceuri.AttachmentRef) (string, bool)) []runevent.ShownImage {
	var out []runevent.ShownImage
	attach := wire.AttachmentIndices(n.Parts)
	for i, p := range n.Parts {
		if img, ok := p.(wire.Image); ok && img.Key != "" {
			out = append(out, shownImage(n.ID, attach[i], img, origin))
		}
	}
	return out
}

// resultMetadata is the tool_result_metadata event of result node n, the
// display-only data a client shows with the result: n's display with its
// call's id, and its images (shownImages). A node with neither has none
// (nil); a display that is not a JSON object (including JSON null) is an error.
func resultMetadata(n wire.Node, origin func(resourceuri.AttachmentRef) (string, bool)) (*runevent.Event, error) {
	images := shownImages(n, origin)
	if len(n.Display) == 0 && len(images) == 0 {
		return nil, nil
	}
	var m runevent.ToolResultMetadata
	if len(n.Display) > 0 {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(n.Display, &obj); err != nil || obj == nil {
			return nil, fmt.Errorf("tool result display is not an object: %v", err)
		}
		if err := json.Unmarshal(n.Display, &m); err != nil {
			return nil, fmt.Errorf("tool result display is not an object: %w", err)
		}
	}
	res, _ := n.Result()
	m.ToolCallID = res.CallID
	ev, err := runevent.NewCustom(runevent.ToolResultMetadataName, withImages(m, images))
	if err != nil {
		return nil, err
	}
	return &ev, nil
}

// withImages adds images to a tool_result_metadata value.
func withImages(m runevent.ToolResultMetadata, images []runevent.ShownImage) any {
	if len(images) == 0 {
		return m
	}
	return struct {
		runevent.ToolResultMetadata
		Images []runevent.ShownImage `json:"images"`
	}{m, images}
}

// roundMediaEvents are the image_content and message_display events of the
// final assistant node n, which CommitRound stages in the round's Tx so they
// commit with the node: no client sees them before it, and a retried commit
// never repeats them. A stored image is shown with its place among the
// node's attachments, at the time the body ended.
func roundMediaEvents(n wire.Node) ([]runevent.Event, error) {
	var evs []runevent.Event
	attach := wire.AttachmentIndices(n.Parts)
	for i, p := range n.Parts {
		img, ok := p.(wire.Image)
		if !ok || img.Key == "" {
			continue
		}
		ev, err := runevent.NewCustom(runevent.ImageContentName, runevent.ImageContent{
			MessageID:  string(n.ID),
			ShownImage: shownImage(n.ID, attach[i], img, nil),
		})
		if err != nil {
			return nil, fmt.Errorf("encode image_content: %w", err)
		}
		if n.Timing.Body.End != 0 {
			ev.ContentAt = n.Timing.Body.End
			ev.PreviousContentAt = n.Timing.Body.Previous
		}
		evs = append(evs, ev)
	}
	if len(n.Display) > 0 {
		var env struct {
			ImageGen json.RawMessage `json:"image_gen"`
		}
		if err := json.Unmarshal(n.Display, &env); err == nil && len(env.ImageGen) > 0 && string(env.ImageGen) != "null" {
			ev, err := runevent.NewCustom(runevent.MessageDisplayName, runevent.MessageDisplay{
				MessageID: string(n.ID),
				ImageGen:  env.ImageGen,
			})
			if err != nil {
				return nil, fmt.Errorf("encode message_display: %w", err)
			}
			evs = append(evs, ev)
		}
	}
	return evs, nil
}

// oneBody gives a reply with output parts one body: a provider that sends
// the text both as Content and as a text part sends it once, as the part;
// Content without a text part becomes the first part (model row 62).
func oneBody(m *schema.Message) {
	if len(m.AssistantGenMultiContent) == 0 || m.Content == "" {
		return
	}
	if partText(m) == "" {
		m.AssistantGenMultiContent = append([]schema.MessageOutputPart{
			{Type: schema.ChatMessagePartTypeText, Text: m.Content}}, m.AssistantGenMultiContent...)
	}
	m.Content = ""
}

// partText joins the text parts of a reply.
func partText(m *schema.Message) string {
	var b strings.Builder
	for _, p := range m.AssistantGenMultiContent {
		if p.Type == schema.ChatMessagePartTypeText {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// storeMedia replaces inline model images with blob keys using keyPrefix
// for idempotency keys (e.g. M1, M2, or M1/fallback), outside the Tx and before
// it so history never stores raw image bytes.
func (a *attempt) storeMedia(ctx context.Context, keyPrefix string, m *schema.Message) error {
	if len(m.AssistantGenMultiContent) == 0 {
		return nil
	}
	parts := append([]schema.MessageOutputPart(nil), m.AssistantGenMultiContent...)
	for i, p := range parts {
		if p.Image == nil || p.Image.Base64Data == nil {
			continue
		}
		img := *p.Image
		key, err := a.putBase64(ctx, fmt.Sprintf("%s/%d", keyPrefix, i), img.MIMEType, *img.Base64Data)
		if err != nil {
			return fmt.Errorf("store model image: %w", err)
		}
		img.URL, img.Base64Data = nil, nil
		parts[i].Image = &img
		msg.SetOutputBlobKey(&parts[i], key)
	}
	m.AssistantGenMultiContent = parts
	return nil
}

func (a *attempt) putBase64(ctx context.Context, idem, mime, data string) (string, error) {
	return a.d.p.Attachments.Put(ctx, a.spec.Owner, idem, mime, base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)))
}

// reuseStoredMedia replaces inline base64 images in dst with blob keys already
// stored while preparing Keep/Remnant, avoiding duplicate orphan blob uploads
// for the concurrent-stop fallback node.
func reuseStoredMedia(dst, keepRaw, keepStored, remRaw, remStored *schema.Message) {
	if dst == nil || len(dst.AssistantGenMultiContent) == 0 {
		return
	}
	type imgKey struct{ mime, data string }
	stored := map[imgKey]string{}
	collect := func(raw, out *schema.Message) {
		if raw == nil || out == nil {
			return
		}
		var rawImgs []*schema.MessageOutputImage
		var outParts []schema.MessageOutputPart
		for _, p := range raw.AssistantGenMultiContent {
			if p.Image != nil {
				rawImgs = append(rawImgs, p.Image)
			}
		}
		for _, p := range out.AssistantGenMultiContent {
			if p.Image != nil {
				outParts = append(outParts, p)
			}
		}
		for i := 0; i < len(rawImgs) && i < len(outParts); i++ {
			if key, ok := msg.OutputBlobKey(outParts[i]); ok && rawImgs[i].Base64Data != nil {
				stored[imgKey{rawImgs[i].MIMEType, *rawImgs[i].Base64Data}] = key
			}
		}
	}
	collect(keepRaw, keepStored)
	collect(remRaw, remStored)
	if len(stored) == 0 {
		return
	}
	parts := append([]schema.MessageOutputPart(nil), dst.AssistantGenMultiContent...)
	for i, p := range parts {
		if p.Image == nil || p.Image.Base64Data == nil {
			continue
		}
		if key, ok := stored[imgKey{p.Image.MIMEType, *p.Image.Base64Data}]; ok {
			img := *p.Image
			img.URL, img.Base64Data = nil, nil
			parts[i].Image = &img
			msg.SetOutputBlobKey(&parts[i], key)
		}
	}
	dst.AssistantGenMultiContent = parts
}
