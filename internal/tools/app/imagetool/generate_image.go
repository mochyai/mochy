package imagetool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// ToolGenerateImage is generate_image's model-facing name.
const ToolGenerateImage = domain.ToolGenerateImage

// DefaultMaxImageGenCalls is the per-run cap on generate_image invocations.
const DefaultMaxImageGenCalls = 8

const defaultMaxRefImages = 4

// ImageModelRunner invokes an image-capable model through model routing.
// model/app.Router satisfies it.
type ImageModelRunner interface {
	RunInternal(ctx context.Context, messages []*schema.Message, r modelapp.InternalRun) ([]*schema.Message, error)
}

// ImageModelSettings reads the owner's global default image model key.
// model/app.Settings satisfies it.
type ImageModelSettings interface {
	DefaultImageModel(ctx context.Context, owner kernel.OwnerID) (string, error)
}

var (
	_ ImageModelRunner   = (*modelapp.Router)(nil)
	_ ImageModelSettings = (*modelapp.Settings)(nil)
)

// ImageDeps are the ports generate_image uses. Images (files/app.Keys, in
// every form) stores the generated images and reads stored reference
// images back; CloudSpace is nil without the cloud space and reads space:/
// references; Conversation resolves attachment:/ references; Clock times
// the retries of storing a generated image.
type ImageDeps struct {
	Images        toolbase.ImageStore
	CloudSpace    toolbase.CloudSpace
	Conversation  toolbase.ConversationImages
	Models        toolbase.ModelCatalog
	ImageSettings ImageModelSettings
	Runner        ImageModelRunner
	Clock         kernel.Clock
	MaxCalls      int
}

// ImageTools returns generate_image (GroupImage). Its results are read
// back with Read of their attachment:/ references.
func ImageTools(d ImageDeps) []toolrt.Tool {
	return []toolrt.Tool{generateImageTool(d)}
}

func generateImageDesc(hasSpace bool) string {
	extraPaths := "active-environment paths"
	if hasSpace {
		extraPaths = "active-environment paths or space:/ paths"
	}
	return `Generate or edit images using an image generation model.
- prompt is required and should clearly describe the desired image or edit.
- model is optional: omit it to use the default image model, or pass an id or name from the available image models listed in the conversation context.
- reference_images accepts attachment:/<node_id>/<n> handles from conversation history for image-to-image editing or fusion; ` + extraPaths + ` are accepted only when file tools are enabled.
- aspect_ratio, resolution, quality, background, and n are optional; omit any parameter to let the image model use its default.
- Returns a plain-text receipt with an attachment:/<node_id>/<n> reference for each image. The images show only inside this tool call, not in your reply: to show one to the user, write it on its own line in your reply as Markdown ![](attachment:/<node_id>/<n>); to examine one visually, Read its attachment:/ reference.`
}

// imageReceiptTail ends the receipt: where the images show, and how the
// model shows one to the user or looks at it.
const imageReceiptTail = "\nThese images show only inside this tool call. To show one to the user, write ![](attachment:/<node_id>/<n>) on its own line in your reply; to examine one visually, Read its attachment:/ reference."

type generateImageArgs struct {
	Prompt          string   `json:"prompt"`
	Model           string   `json:"model,omitempty"`
	ReferenceImages []string `json:"reference_images,omitempty"`
	AspectRatio     string   `json:"aspect_ratio,omitempty"`
	Resolution      string   `json:"resolution,omitempty"`
	Quality         string   `json:"quality,omitempty"`
	Background      string   `json:"background,omitempty"`
	N               int      `json:"n,omitempty"`
}

// ImageGenDisplay is the image_gen payload stored in a generate_image tool
// node's Display metadata and streamed via tool_result_metadata.image_gen.
// A failed call's carries only NeedsModel: the failure is one the user
// resolves by choosing another image model (modelChoiceError).
type ImageGenDisplay struct {
	runevent.ImageGen
	ReferenceImages []string `json:"reference_images,omitempty"`
	NeedsModel      bool     `json:"needs_model,omitempty"`
}

type storedGeneratedImage struct {
	key  string
	mime string
}

func generateImageTool(d ImageDeps) toolrt.Tool {
	maxCalls := d.MaxCalls
	if maxCalls <= 0 {
		maxCalls = DefaultMaxImageGenCalls
	}
	// Concurrent: calls of one round generate in parallel; the loop counts
	// the ones in flight against the run's cap (Scope.ImageGenUsed).
	traits := tool.Traits{
		Idempotent:     tool.No,
		Yieldable:      tool.No,
		ConcurrentSafe: tool.Yes,
		Group:          toolbase.GroupImage,
		Modes:          []string{"agent"},
		NoSpill:        true,
	}
	hasSpace := d.CloudSpace != nil
	refDesc := "Optional reference image handles (attachment:/<node_id>/<n>, or active-environment paths when file tools are enabled)"
	if hasSpace {
		refDesc = "Optional reference image handles (attachment:/<node_id>/<n>, or active-environment/space:/ paths when file tools are enabled)"
	}
	return toolbase.NewOutcomeTool(
		toolbase.Info(ToolGenerateImage, generateImageDesc(hasSpace), map[string]*schema.ParameterInfo{
			"prompt":           toolbase.Str("Detailed prompt describing the image to generate or edit"),
			"model":            toolbase.Str("Optional image model ID or name from the available image models listed in context; omit to use the default"),
			"reference_images": toolbase.Strs(refDesc),
			"aspect_ratio":     toolbase.Str("Optional aspect ratio such as 1:1, 16:9, 3:4"),
			"resolution":       toolbase.Str("Optional output resolution such as 1K, 2K, 4K"),
			"quality":          toolbase.Str("Optional quality tier such as low, medium, high"),
			"background":       toolbase.Str("Optional background setting such as opaque or transparent"),
			"n":                toolbase.Integer("Optional number of images to generate"),
		}, "prompt"),
		traits,
		func(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
			return runGenerateImage(ctx, d, maxCalls, sc, args)
		},
	)
}

func runGenerateImage(ctx context.Context, d ImageDeps, maxCalls int, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
	var a generateImageArgs
	if err := toolbase.Decode(args, &a); err != nil {
		return toolbase.ErrorOutcome(err), nil
	}
	prompt := strings.TrimSpace(a.Prompt)
	if prompt == "" {
		return toolbase.ErrorOutcome(errors.New("prompt is required")), nil
	}
	if d.Models == nil || d.Runner == nil || d.Images == nil {
		return toolbase.ErrorOutcome(toolbase.ErrNoImageStore), nil
	}
	entries, err := d.Models.List(ctx, sc.Owner)
	if err != nil {
		return toolbase.Settle(ctx, err)
	}
	callModel := strings.TrimSpace(a.Model)
	runModel := strings.TrimSpace(sc.Selection.ImageModel)
	var globalDefault string
	if callModel == "" && runModel == "" && d.ImageSettings != nil {
		globalDefault, err = d.ImageSettings.DefaultImageModel(ctx, sc.Owner)
		if err != nil {
			return toolbase.Settle(ctx, err)
		}
	}
	resolved := modelapp.ResolveImageModel(entries, callModel, runModel, globalDefault)
	if resolved.Failure != modelapp.ImageFailureNone {
		return imageErrorOutcome(imageModelResolutionError(resolved))
	}
	entry := resolved.Entry
	params := modeldomain.ImageParams{
		AspectRatio: strings.TrimSpace(a.AspectRatio),
		Resolution:  strings.TrimSpace(a.Resolution),
		Quality:     strings.TrimSpace(a.Quality),
		Background:  strings.TrimSpace(a.Background),
		N:           a.N,
	}
	if err := modeldomain.ValidateImageParams(params, entry.Caps.Image); err != nil {
		return toolbase.ErrorOutcome(formatImageParamError(err, entry.Caps.Image)), nil
	}
	refParts, err := resolveReferenceImages(ctx, d, sc, entry, a.ReferenceImages)
	if err != nil {
		if ctx.Err() != nil {
			return toolbase.Settle(ctx, err)
		}
		return imageErrorOutcome(err)
	}
	if sc.ImageGenUsed >= maxCalls {
		return toolbase.ErrorOutcome(fmt.Errorf("image generation limit reached: at most %d generate_image calls per run", maxCalls)), nil
	}
	userMsg := buildImageGenPromptMessage(prompt, refParts)
	spec := modelapp.CallSpec{
		Owner:       sc.Owner,
		Tree:        sc.Tree,
		Branch:      "",
		Run:         sc.Run,
		Root:        sc.RootRun,
		Parent:      sc.ParentRun,
		RunExec:     sc.RunExec,
		Lease:       callLease(sc),
		Purpose:     modelapp.PurposeImageTool,
		Model:       entry.ID,
		ImageParams: params,
	}
	replies, err := d.Runner.RunInternal(ctx, []*schema.Message{userMsg}, modelapp.InternalRun{
		Spec:   spec,
		Name:   modelapp.PurposeImageTool,
		Direct: true,
	})
	if err != nil {
		if ctx.Err() != nil {
			return toolbase.Settle(ctx, err)
		}
		return imageErrorOutcome(formatImageGenRunError(entry, resolved.Available, err))
	}
	reply := replies[len(replies)-1]
	generated, err := storeGeneratedImages(ctx, d.Images, d.Clock, sc.Owner, reply)
	if err != nil {
		if ctx.Err() != nil {
			return toolbase.Settle(ctx, err)
		}
		return toolbase.ErrorOutcome(err), nil
	}
	if len(generated) == 0 {
		return toolbase.ErrorOutcome(noImagesGeneratedError(entry, reply)), nil
	}
	if err := context.Cause(ctx); err != nil && !toolbase.Stopped(ctx) {
		return toolrt.Outcome{}, err
	}
	return buildImageGenOutcome(entry, prompt, params, a.ReferenceImages, reply, generated)
}

func callLease(sc toolrt.Scope) kernel.LeaseSource {
	if sc.LeaseSource != nil {
		return sc.LeaseSource
	}
	if sc.Lease != nil {
		return *sc.Lease
	}
	return nil
}

func formatImageParamError(err error, caps *modeldomain.ImageCapabilities) error {
	if caps == nil {
		return err
	}
	var hints []string
	if len(caps.AspectRatios) > 0 {
		hints = append(hints, "aspect_ratio: "+strings.Join(caps.AspectRatios, ", "))
	}
	if len(caps.Resolutions) > 0 {
		hints = append(hints, "resolution: "+strings.Join(caps.Resolutions, ", "))
	}
	if len(caps.Qualities) > 0 {
		hints = append(hints, "quality: "+strings.Join(caps.Qualities, ", "))
	}
	if len(caps.Backgrounds) > 0 {
		hints = append(hints, "background: "+strings.Join(caps.Backgrounds, ", "))
	}
	if caps.MaxN > 0 {
		hints = append(hints, fmt.Sprintf("n: 1..%d", caps.MaxN))
	}
	if len(hints) == 0 {
		return err
	}
	return fmt.Errorf("%w (supported: %s)", err, strings.Join(hints, "; "))
}

func formatImageGenRunError(entry *modelapp.ModelEntry, available []modelapp.ModelEntry, err error) error {
	var ce *modelapp.CallError
	if errors.Is(err, modeldomain.ErrNoCandidate) || (errors.As(err, &ce) && ce.Kind == "no_model_channel") {
		return modelChoiceError{fmt.Errorf("image model %q has no available channel; ask the user to configure a channel or pick another default image model in model settings or the session capabilities panel%s: %w", modelapp.ModelDisplayKey(entry), formatAvailableImageModels(available), err)}
	}
	return fmt.Errorf("image generation failed (%s): %w", modelapp.ModelDisplayKey(entry), err)
}

func buildImageGenPromptMessage(prompt string, refParts []schema.MessageInputPart) *schema.Message {
	if len(refParts) == 0 {
		return schema.UserMessage(prompt)
	}
	parts := make([]schema.MessageInputPart, 0, 1+len(refParts))
	parts = append(parts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: prompt})
	parts = append(parts, refParts...)
	return &schema.Message{Role: schema.User, UserInputMultiContent: parts}
}

func buildImageGenOutcome(
	entry *modelapp.ModelEntry,
	prompt string,
	params modeldomain.ImageParams,
	refs []string,
	reply *schema.Message,
	generated []storedGeneratedImage,
) (toolrt.Outcome, error) {
	meta := modelapp.ImageReplyOf(reply)
	key := modelapp.ModelDisplayKey(entry)
	name := entry.Name
	if name == "" {
		name = key
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Generated %d image(s) with %s (%s).", len(generated), name, key)
	if summary := formatParamsSummary(params); summary != "" {
		fmt.Fprintf(&b, "\nParameters: %s", summary)
	}
	if meta.RevisedPrompt != "" {
		fmt.Fprintf(&b, "\nRevised prompt: %s", meta.RevisedPrompt)
	} else if text := strings.TrimSpace(replyText(reply)); text != "" {
		fmt.Fprintf(&b, "\nModel note: %s", text)
	}
	b.WriteString("\nImages:")
	parts := make([]schema.ToolOutputPart, 0, 1+len(generated))
	parts = append(parts, schema.ToolOutputPart{Type: schema.ToolPartTypeText})
	for i, g := range generated {
		fmt.Fprintf(&b, "\n- %s (%s)", wire.PendingAttachmentRef(i), g.mime)
		parts = append(parts, msg.ToolImagePart(g.key, g.mime))
	}
	b.WriteString(imageReceiptTail)
	parts[0].Text = b.String()

	disp := ImageGenDisplay{
		ImageGen: runevent.ImageGen{Model: key, ModelName: name, Prompt: prompt, Params: params,
			RevisedPrompt: meta.RevisedPrompt},
		ReferenceImages: slices.Clone(refs),
	}
	displayBytes, err := json.Marshal(map[string]ImageGenDisplay{"image_gen": disp})
	if err != nil {
		return toolrt.Outcome{}, fmt.Errorf("encode image_gen display: %w", err)
	}
	return toolrt.Outcome{
		Result:  &schema.ToolResult{Parts: parts},
		Display: displayBytes,
	}, nil
}

func formatParamsSummary(p modeldomain.ImageParams) string {
	var parts []string
	if p.AspectRatio != "" {
		parts = append(parts, "aspect_ratio="+p.AspectRatio)
	}
	if p.Resolution != "" {
		parts = append(parts, "resolution="+p.Resolution)
	}
	if p.Quality != "" {
		parts = append(parts, "quality="+p.Quality)
	}
	if p.Background != "" {
		parts = append(parts, "background="+p.Background)
	}
	if p.N > 0 {
		parts = append(parts, fmt.Sprintf("n=%d", p.N))
	}
	return strings.Join(parts, ", ")
}
