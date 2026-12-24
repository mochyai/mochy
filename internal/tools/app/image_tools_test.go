package app_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"

	convapp "github.com/mochyai/mochy/internal/conversation/app"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
)

type fakeImageBlobs struct {
	mu        sync.Mutex
	stored    map[string][]byte
	mimes     map[string]string
	sizes     map[string]int64
	openCount map[string]int
	statCount map[string]int
	reads     []int64
	putCalls  int
	putFails  int
	putErr    error
	seq       int
}

func newFakeImageBlobs() *fakeImageBlobs {
	return &fakeImageBlobs{
		stored:    map[string][]byte{},
		mimes:     map[string]string{},
		sizes:     map[string]int64{},
		openCount: map[string]int{},
		statCount: map[string]int{},
	}
}

func (f *fakeImageBlobs) PutImage(_ context.Context, o kernel.OwnerID, mime string, r io.Reader) (string, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.putCalls++
	if f.putFails > 0 {
		f.putFails--
		if f.putErr != nil {
			return "", f.putErr
		}
		return "", errors.New("transient blob put failure")
	}
	f.seq++
	key := fmt.Sprintf("u/%s/images/img_%d", o, f.seq)
	f.stored[key] = b
	f.mimes[key] = mime
	f.sizes[key] = int64(len(b))
	return key, nil
}

// ReadBounded refuses past limit from the recorded size before it opens
// the blob, as files does; reads records each limit asked for.
func (f *fakeImageBlobs) ReadBounded(_ context.Context, _ kernel.OwnerID, key string, limit int64) ([]byte, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = append(f.reads, limit)
	if size, ok := f.sizes[key]; ok && size > limit {
		return nil, "", fmt.Errorf("%w: %d > %d", filesdomain.ErrTooLarge, size, limit)
	}
	f.openCount[key]++
	b, ok := f.stored[key]
	if !ok {
		return nil, "", errors.New("blob not found")
	}
	return b, f.mimes[key], nil
}

func (f *fakeImageBlobs) Stat(_ context.Context, _ kernel.OwnerID, key string) (filesapp.ObjectMeta, error) {
	f.mu.Lock()
	f.statCount[key]++
	b, ok := f.stored[key]
	mime := f.mimes[key]
	size, hasSize := f.sizes[key]
	f.mu.Unlock()
	if !ok && !hasSize {
		return filesapp.ObjectMeta{}, errors.New("blob not found")
	}
	if !hasSize {
		size = int64(len(b))
	}
	if mime == "" {
		mime = kernel.SniffImage(b) // files names an untyped blob by its first bytes
	}
	return filesapp.ObjectMeta{Key: key, MediaType: mime, Size: size}, nil
}

func (f *fakeImageBlobs) Open(_ context.Context, _ kernel.OwnerID, key string) (filesapp.ObjectMeta, io.ReadCloser, error) {
	f.mu.Lock()
	b, ok := f.stored[key]
	mime := f.mimes[key]
	size, hasSize := f.sizes[key]
	f.mu.Unlock()
	if !ok {
		return filesapp.ObjectMeta{}, nil, errors.New("blob not found")
	}
	if !hasSize {
		size = int64(len(b))
	}
	return filesapp.ObjectMeta{Key: key, MediaType: mime, Size: size, Hash: filesdomain.HashOf(b)}, io.NopCloser(bytes.NewReader(b)), nil
}

func (f *fakeImageBlobs) seed(key, mime string, data []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stored[key] = data
	f.mimes[key] = mime
	f.sizes[key] = int64(len(data))
}

func (f *fakeImageBlobs) seedMetaOnly(key, mime string, size int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mimes[key] = mime
	f.sizes[key] = size
}

type fakeConvEntry struct {
	key       string
	mime      string
	sourceRef resourceuri.AttachmentRef
}

type fakeConvImages struct {
	mu      sync.Mutex
	entries map[string]fakeConvEntry
}

func (c *fakeConvImages) ResolveAttachment(_ context.Context, owner kernel.OwnerID, branch kernel.BranchID, node kernel.NodeID, idx int) (wire.Image, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := fmt.Sprintf("%s|%s|%s|%d", owner, branch, node, idx)
	v, ok := c.entries[k]
	if !ok {
		return wire.Image{}, convapp.ErrImageNotFound
	}
	return wire.Image{Key: v.key, Mime: v.mime, SourceRef: v.sourceRef}, nil
}

func (c *fakeConvImages) ResolveStoredAttachment(_ context.Context, owner kernel.OwnerID, branch kernel.BranchID, node kernel.NodeID, idx int) (convapp.StoredAttachment, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := fmt.Sprintf("%s|%s|%s|%d", owner, branch, node, idx)
	v, ok := c.entries[k]
	if !ok {
		return convapp.StoredAttachment{}, convapp.ErrImageNotFound
	}
	if !v.sourceRef.IsZero() {
		rk := fmt.Sprintf("%s|%s|%s|%d", owner, branch, v.sourceRef.Node, v.sourceRef.Index)
		if root, rok := c.entries[rk]; rok {
			return convapp.StoredAttachment{Key: root.key, Mime: root.mime}, nil
		}
	}
	return convapp.StoredAttachment{Key: v.key, Mime: v.mime}, nil
}

type instantClock struct {
	mu     sync.Mutex
	now    time.Time
	waited []time.Duration
}

func (c *instantClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *instantClock) NewTimer(d time.Duration) kernel.Timer {
	c.mu.Lock()
	c.waited = append(c.waited, d)
	c.now = c.now.Add(d)
	t := c.now
	c.mu.Unlock()
	ch := make(chan time.Time, 1)
	ch <- t
	return instantTimer{ch: ch}
}

type instantTimer struct{ ch <-chan time.Time }

func (t instantTimer) C() <-chan time.Time { return t.ch }
func (t instantTimer) Stop() bool          { return false }

type fakeImageCatalog struct {
	entries []modelapp.ModelEntry
}

func (c fakeImageCatalog) List(context.Context, kernel.OwnerID) ([]modelapp.ModelEntry, error) {
	return c.entries, nil
}

type recordedImageCall struct {
	messages []*schema.Message
	run      modelapp.InternalRun
}

type fakeImageRunner struct {
	mu    sync.Mutex
	calls []recordedImageCall
	fn    func(ctx context.Context, messages []*schema.Message, r modelapp.InternalRun) ([]*schema.Message, error)
}

func (r *fakeImageRunner) RunInternal(ctx context.Context, messages []*schema.Message, ir modelapp.InternalRun) ([]*schema.Message, error) {
	r.mu.Lock()
	r.calls = append(r.calls, recordedImageCall{messages: messages, run: ir})
	fn := r.fn
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx, messages, ir)
	}
	return nil, errors.New("no runner stub")
}

func (r *fakeImageRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func makePNGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	if len(img.Pix) > 0 {
		img.Pix[0] = 0x7f
		for n := 1; n < len(img.Pix); n *= 2 {
			copy(img.Pix[n:], img.Pix[:n])
		}
	}
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func testImageModels() []modelapp.ModelEntry {
	noTools := false
	return []modelapp.ModelEntry{
		{
			ID:   "mdl-img-1",
			Key:  "img-gen-pro",
			Name: "Image Gen Pro",
			Caps: modeldomain.Capabilities{
				Modalities:    modeldomain.Modalities{In: []modeldomain.Modality{modeldomain.ModalityText, modeldomain.ModalityImage}, Out: []modeldomain.Modality{modeldomain.ModalityImage}},
				SupportsTools: &noTools,
				Image: &modeldomain.ImageCapabilities{
					AspectRatios:       []string{"1:1", "16:9", "3:4"},
					Resolutions:        []string{"1K", "2K"},
					Qualities:          []string{"low", "medium", "high"},
					Backgrounds:        []string{"opaque", "transparent"},
					MaxN:               4,
					MaxInputImages:     4,
					MaxInputImageBytes: 10 << 20,
				},
			},
		},
		{
			ID:   "mdl-img-t2i",
			Key:  "img-t2i-only",
			Name: "Text-to-Image Only",
			Caps: modeldomain.Capabilities{
				Modalities:    modeldomain.Modalities{In: []modeldomain.Modality{modeldomain.ModalityText}, Out: []modeldomain.Modality{modeldomain.ModalityImage}},
				SupportsTools: &noTools,
				Image: &modeldomain.ImageCapabilities{
					AspectRatios:   []string{"1:1"},
					MaxN:           1,
					MaxInputImages: 0,
				},
			},
		},
		{
			ID:   "mdl-text",
			Key:  "plain-llm",
			Name: "Plain LLM",
			Caps: modeldomain.Capabilities{
				Modalities: modeldomain.Modalities{In: []modeldomain.Modality{modeldomain.ModalityText}, Out: []modeldomain.Modality{modeldomain.ModalityText}},
			},
		},
	}
}

func TestGenerateImageSchemaTraitsAndHappyPath(t *testing.T) {
	t.Parallel()
	blobs := newFakeImageBlobs()
	outPNG := makePNGBytes(t, 64, 64)
	outB64 := base64.StdEncoding.EncodeToString(outPNG)
	runner := &fakeImageRunner{
		fn: func(_ context.Context, _ []*schema.Message, _ modelapp.InternalRun) ([]*schema.Message, error) {
			b64 := outB64
			return []*schema.Message{{
				Role: schema.Assistant,
				AssistantGenMultiContent: []schema.MessageOutputPart{{
					Type:  schema.ChatMessagePartTypeImageURL,
					Image: &schema.MessageOutputImage{MessagePartCommon: schema.MessagePartCommon{Base64Data: &b64, MIMEType: "image/png"}},
				}},
				Extra: map[string]any{
					modelapp.ImageReplyExtra: modelapp.ImageReplyMeta{GeneratedImages: 1, RevisedPrompt: "a bright red fox in snow"},
				},
			}}, nil
		},
	}
	cat, err := app.RegisterTools(context.Background(), app.Deps{}, app.ImageTools(app.ImageDeps{
		Images:       blobs,
		Conversation: &fakeConvImages{},
		Models:       fakeImageCatalog{entries: testImageModels()},
		Runner:       runner,
	}))
	if err != nil {
		t.Fatal(err)
	}

	// Verify traits and that optional "model" parameter is exposed in the schema.
	snaps, traits := cat.Select("alice", tool.Selection{Mode: "agent", Groups: []string{app.GroupImage}})
	tr := traits[app.ToolGenerateImage]
	if tr.Group != app.GroupImage || tr.Needs != (tool.Needs{}) || tr.Idempotent != tool.No || tr.Yieldable != tool.No || !tr.NoSpill {
		t.Fatalf("traits = %+v", tr)
	}
	var schemaDoc struct {
		Properties map[string]any `json:"properties"`
		Required   []string       `json:"required"`
	}
	if err := json.Unmarshal(snaps[0].ParamsJSON, &schemaDoc); err != nil {
		t.Fatal(err)
	}
	if _, hasModel := schemaDoc.Properties["model"]; !hasModel {
		t.Fatalf("generate_image schema must expose optional model parameter: %s", snaps[0].ParamsJSON)
	}
	if slices.Contains(schemaDoc.Required, "model") {
		t.Fatalf("generate_image model parameter must be optional: %s", snaps[0].ParamsJSON)
	}

	lease := kernel.LeaseRef{Key: "writer:b1", Gen: 7}
	inv := toolrt.Invocation{
		Scope: toolrt.Scope{
			Owner:     "alice",
			Tree:      "t1",
			Branch:    "b1",
			Run:       "r1",
			RootRun:   "r1",
			Lease:     &lease,
			Selection: tool.Selection{Mode: "agent", Groups: []string{app.GroupImage}, ImageModel: "img-gen-pro"},
		},
		Name: app.ToolGenerateImage,
		Args: `{"prompt":"red fox","aspect_ratio":"16:9","quality":"high","n":1}`,
	}
	o, err := cat.Execute(context.Background(), inv)
	if err != nil || o.IsError {
		t.Fatalf("generate_image = (%+v, %v)", o, err)
	}
	if runner.count() != 1 {
		t.Fatalf("runner calls = %d, want 1", runner.count())
	}
	call := runner.calls[0]
	if call.run.Spec.Branch != "" {
		t.Fatalf("Branch = %q, want empty so branch stickiness and liveCalls stay isolated", call.run.Spec.Branch)
	}
	if !call.run.Direct || call.run.Spec.Purpose != modelapp.PurposeImageTool || call.run.Spec.Model != "mdl-img-1" {
		t.Fatalf("call spec = %+v", call.run)
	}
	if call.run.Spec.Lease == nil {
		t.Fatal("call spec missing Lease")
	}
	if call.run.Spec.ImageParams != (modeldomain.ImageParams{AspectRatio: "16:9", Quality: "high", N: 1}) {
		t.Fatalf("ImageParams = %+v", call.run.Spec.ImageParams)
	}

	// Receipt text contains pending ref and revised prompt; resolving binds to node ID.
	receipt := o.Result.Parts[0].Text
	if !strings.Contains(receipt, wire.PendingAttachmentRef(0)) || !strings.Contains(receipt, "a bright red fox in snow") {
		t.Fatalf("receipt = %q", receipt)
	}
	if bound := wire.ResolvePendingAttachmentRefs(receipt, "n_tool_1"); !strings.Contains(bound, "attachment:/n_tool_1/0") {
		t.Fatalf("bound receipt = %q", bound)
	}
	// The images show only in the tool call: the receipt and the declaration
	// tell the model to show one with a reply image and to look with Read.
	for _, text := range []string{receipt, snaps[0].Desc} {
		for _, want := range []string{"only inside this tool call", "![](attachment:/<node_id>/<n>)", "Read its attachment:/ reference"} {
			if !strings.Contains(text, want) {
				t.Errorf("%q lacks %q", text, want)
			}
		}
		if strings.Contains(text, "inspect_image") || strings.Contains(text, "displayed directly to the user") {
			t.Errorf("%q still points at the removed tool or claims the user sees the images", text)
		}
	}

	// The image part carries only its stored key (the loop omits image pixels by tool name).
	if len(o.Result.Parts) != 2 || len(o.Result.Parts[1].Extra) != 1 {
		t.Fatalf("output parts = %+v", o.Result.Parts)
	}
	if o.Result.Parts[1].Image == nil || o.Result.Parts[1].Image.URL != nil {
		t.Fatalf("missing image blob URL: %+v", o.Result.Parts[1])
	}
	if _, ok := msg.ToolBlobKey(o.Result.Parts[1]); !ok {
		t.Fatalf("expected blob URL, got %q", *o.Result.Parts[1].Image.URL)
	}

	// Display metadata carries image_gen.
	var disp struct {
		ImageGen app.ImageGenDisplay `json:"image_gen"`
	}
	if err := json.Unmarshal(o.Display, &disp); err != nil {
		t.Fatalf("display unmarshal: %v (%s)", err, o.Display)
	}
	if disp.ImageGen.Model != "img-gen-pro" || disp.ImageGen.ModelName != "Image Gen Pro" ||
		disp.ImageGen.RevisedPrompt != "a bright red fox in snow" || disp.ImageGen.Params.AspectRatio != "16:9" {
		t.Fatalf("image_gen display = %+v", disp.ImageGen)
	}
}

func TestGenerateImageValidationAuthStatAndCallCap(t *testing.T) {
	t.Parallel()
	blobs := newFakeImageBlobs()
	cloud := fakeFiles{files: map[string]string{"alice/ref.png": ""}}
	refPNG := makePNGBytes(t, 32, 32)
	blobs.seed("u/alice/images/hist0", "image/png", refPNG)
	blobs.seedMetaOnly("u/alice/images/huge", "image/png", 32<<20+1) // exceeds MaxFitSourceBytes (32 MiB)
	blobs.seed("u/alice/images/legacy", "", refPNG)                  // missing MIME in both node and blob metadata
	cloud.files["alice/ref.png"] = string(refPNG)
	conv := &fakeConvImages{
		entries: map[string]fakeConvEntry{
			"alice|b1|n1|0":     {key: "u/alice/images/hist0", mime: "image/png"},
			"alice|b1|n_huge|0": {key: "u/alice/images/huge", mime: "image/png"},
			"alice|b1|n_leg|0":  {key: "u/alice/images/legacy", mime: ""},
		},
	}
	outB64 := base64.StdEncoding.EncodeToString(refPNG)
	runner := &fakeImageRunner{
		fn: func(_ context.Context, _ []*schema.Message, _ modelapp.InternalRun) ([]*schema.Message, error) {
			b64 := outB64
			return []*schema.Message{{
				Role: schema.Assistant,
				AssistantGenMultiContent: []schema.MessageOutputPart{{
					Type:  schema.ChatMessagePartTypeImageURL,
					Image: &schema.MessageOutputImage{MessagePartCommon: schema.MessagePartCommon{Base64Data: &b64, MIMEType: "image/png"}},
				}},
			}}, nil
		},
	}
	cat, err := app.RegisterTools(context.Background(), app.Deps{}, app.ImageTools(app.ImageDeps{
		Images:       blobs,
		CloudSpace:   cloud,
		Conversation: conv,
		Models:       fakeImageCatalog{entries: testImageModels()},
		Runner:       runner,
		MaxCalls:     2,
	}))
	if err != nil {
		t.Fatal(err)
	}

	exec := func(sel tool.Selection, used int, args string) toolrt.Outcome {
		t.Helper()
		o, err := cat.Execute(context.Background(), toolrt.Invocation{
			Scope: toolrt.Scope{Owner: "alice", Branch: "b1", Run: "r1", ImageGenUsed: used, Selection: sel},
			Name:  app.ToolGenerateImage,
			Args:  args,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return o
	}

	// Missing available image model instructs user to enable one in model settings.
	o := exec(tool.Selection{Mode: "agent", Groups: []string{app.GroupImage}}, 0, `{"prompt":"cat"}`)
	if !o.IsError || !strings.Contains(o.Result.Parts[0].Text, "model settings") {
		t.Fatalf("missing model = %+v", o)
	}

	// Non-image model rejected.
	o = exec(tool.Selection{Mode: "agent", Groups: []string{app.GroupImage}, ImageModel: "plain-llm"}, 0, `{"prompt":"cat"}`)
	if !o.IsError || !strings.Contains(o.Result.Parts[0].Text, "does not support image generation") {
		t.Fatalf("plain-llm = %+v", o)
	}

	// Unsupported param rejected without calling runner.
	o = exec(tool.Selection{Mode: "agent", Groups: []string{app.GroupImage}, ImageModel: "img-gen-pro"}, 0, `{"prompt":"cat","aspect_ratio":"99:1"}`)
	if !o.IsError || !strings.Contains(o.Result.Parts[0].Text, "supported:") {
		t.Fatalf("bad param = %+v", o)
	}

	// Text-to-image-only model rejects reference_images.
	o = exec(tool.Selection{Mode: "agent", Groups: []string{app.GroupImage}, ImageModel: "img-t2i-only"}, 0, `{"prompt":"edit","reference_images":["attachment:/n1/0"]}`)
	if !o.IsError || !strings.Contains(o.Result.Parts[0].Text, "text-to-image") {
		t.Fatalf("t2i ref = %+v", o)
	}

	// Without GroupFS, workspace paths and space:/ are denied.
	imgOnlySel := tool.Selection{Mode: "agent", Groups: []string{app.GroupImage}, ImageModel: "img-gen-pro"}
	for _, badRef := range []string{"/workspace/a.png", "space:/ref.png"} {
		o = exec(imgOnlySel, 0, fmt.Sprintf(`{"prompt":"edit","reference_images":[%q]}`, badRef))
		if !o.IsError || !strings.Contains(o.Result.Parts[0].Text, "file access") {
			t.Fatalf("ref %q without GroupFS = %+v", badRef, o)
		}
	}

	// Oversized conversation reference is rejected via Stat without calling Open.
	o = exec(imgOnlySel, 0, `{"prompt":"edit","reference_images":["attachment:/n_huge/0"]}`)
	if !o.IsError || !strings.Contains(o.Result.Parts[0].Text, "exceeds maximum size") {
		t.Fatalf("oversized ref = %+v", o)
	}
	if blobs.statCount["u/alice/images/huge"] != 1 || blobs.openCount["u/alice/images/huge"] != 0 {
		t.Fatalf("huge blob counts: stat=%d open=%d, want 1 and 0", blobs.statCount["u/alice/images/huge"], blobs.openCount["u/alice/images/huge"])
	}
	if runner.count() != 0 {
		t.Fatalf("runner invoked %d times on rejected calls", runner.count())
	}

	// With GroupImage only, attachment:/ ref succeeds using Stat only (zero Open calls).
	o = exec(imgOnlySel, 0, `{"prompt":"edit","reference_images":["attachment:/n1/0"]}`)
	if o.IsError {
		t.Fatalf("attachment:/ ref failed: %s", o.Result.Parts[0].Text)
	}
	if blobs.statCount["u/alice/images/hist0"] != 1 || blobs.openCount["u/alice/images/hist0"] != 0 {
		t.Fatalf("hist0 blob counts: stat=%d open=%d, want 1 and 0", blobs.statCount["u/alice/images/hist0"], blobs.openCount["u/alice/images/hist0"])
	}

	// A legacy image whose node and blob name no MIME takes the type files'
	// Stat sniffs; the tool never reads the image itself.
	o = exec(imgOnlySel, 1, `{"prompt":"edit","reference_images":["attachment:/n_leg/0"]}`)
	if o.IsError {
		t.Fatalf("legacy attachment:/ ref failed: %s", o.Result.Parts[0].Text)
	}
	if gotMime := runner.calls[1].messages[0].UserInputMultiContent[1].Image.MIMEType; gotMime != "image/png" {
		t.Fatalf("sniffed legacy MIME = %q, want image/png", gotMime)
	}
	if n := blobs.openCount["u/alice/images/legacy"]; n != 0 {
		t.Fatalf("legacy reference read %d time(s) for its MIME, want Stat alone", n)
	}

	// With GroupImage + GroupFS, space:/ ref succeeds while under cap.
	withFSSel := tool.Selection{Mode: "agent", Groups: []string{app.GroupImage, app.GroupFS}, ImageModel: "img-gen-pro"}
	o = exec(withFSSel, 1, `{"prompt":"edit","reference_images":["space:/ref.png"]}`)
	if o.IsError {
		t.Fatalf("space:/ ref with GroupFS failed: %s", o.Result.Parts[0].Text)
	}

	// Per-run cap is driven by Scope.ImageGenUsed (crash/takeover safe).
	callsBeforeCap := runner.count()
	for _, used := range []int{2, 5} {
		o = exec(imgOnlySel, used, `{"prompt":"over cap"}`)
		if !o.IsError || !strings.Contains(o.Result.Parts[0].Text, "at most 2 generate_image calls per run") {
			t.Fatalf("ImageGenUsed=%d got %+v, want cap error", used, o)
		}
	}
	if runner.count() != callsBeforeCap {
		t.Fatalf("runner invoked on over-cap calls: got %d, want %d", runner.count(), callsBeforeCap)
	}

	// Upstream returning text with zero images produces a clear tool error.
	noImgRunner := &fakeImageRunner{
		fn: func(_ context.Context, _ []*schema.Message, _ modelapp.InternalRun) ([]*schema.Message, error) {
			return []*schema.Message{{Role: schema.Assistant, Content: "policy refused request"}}, nil
		},
	}
	noImgCat, err := app.RegisterTools(context.Background(), app.Deps{}, app.ImageTools(app.ImageDeps{
		Images:       blobs,
		Conversation: conv,
		Models:       fakeImageCatalog{entries: testImageModels()},
		Runner:       noImgRunner,
	}))
	if err != nil {
		t.Fatal(err)
	}
	noImgRes, err := noImgCat.Execute(context.Background(), toolrt.Invocation{
		Scope: toolrt.Scope{Owner: "alice", Branch: "b1", Run: "r-empty", Selection: imgOnlySel},
		Name:  app.ToolGenerateImage,
		Args:  `{"prompt":"blocked"}`,
	})
	if err != nil || !noImgRes.IsError || !strings.Contains(noImgRes.Result.Parts[0].Text, "policy refused request") {
		t.Fatalf("no-image reply = (%+v, %v)", noImgRes, err)
	}
}

func TestGenerateImageStoresModelImageAndRetriesPut(t *testing.T) {
	t.Parallel()
	sel := tool.Selection{Mode: "agent", Groups: []string{app.GroupImage}, ImageModel: "img-gen-pro"}
	makeCat := func(t *testing.T, blobs *fakeImageBlobs, clk kernel.Clock, b64, declaredMime string) *app.Catalog {
		t.Helper()
		runner := &fakeImageRunner{
			fn: func(_ context.Context, _ []*schema.Message, _ modelapp.InternalRun) ([]*schema.Message, error) {
				payload := b64
				return []*schema.Message{{
					Role: schema.Assistant,
					AssistantGenMultiContent: []schema.MessageOutputPart{{
						Type:  schema.ChatMessagePartTypeImageURL,
						Image: &schema.MessageOutputImage{MessagePartCommon: schema.MessagePartCommon{Base64Data: &payload, MIMEType: declaredMime}},
					}},
				}}, nil
			},
		}
		cat, err := app.RegisterTools(context.Background(), app.Deps{}, app.ImageTools(app.ImageDeps{
			Images:       blobs,
			Conversation: &fakeConvImages{},
			Models:       fakeImageCatalog{entries: testImageModels()},
			Runner:       runner,
			Clock:        clk,
		}))
		if err != nil {
			t.Fatal(err)
		}
		return cat
	}

	t.Run("stores the model's image under the model's MIME without checking it again", func(t *testing.T) {
		// The model layer checks an image's bytes where they enter; the tool
		// stores what it returns as is, so these bytes need not look like one.
		blobs := newFakeImageBlobs()
		modelBytes := []byte("bytes the model layer already checked")
		cat := makeCat(t, blobs, nil, base64.StdEncoding.EncodeToString(modelBytes), "image/webp")
		o, err := cat.Execute(context.Background(), toolrt.Invocation{
			Scope: toolrt.Scope{Owner: "alice", Branch: "b1", Run: "r1", Selection: sel},
			Name:  app.ToolGenerateImage,
			Args:  `{"prompt":"test"}`,
		})
		if err != nil || o.IsError {
			t.Fatalf("generate_image = (%+v, %v), want success", o, err)
		}
		key, ok := msg.ToolBlobKey(o.Result.Parts[1])
		if !ok || blobs.putCalls != 1 || !bytes.Equal(blobs.stored[key], modelBytes) || blobs.mimes[key] != "image/webp" {
			t.Fatalf("stored (%q, %q) after %d puts, want the model's bytes as image/webp", blobs.stored[key], blobs.mimes[key], blobs.putCalls)
		}
		if o.Result.Parts[1].Image.MIMEType != "image/webp" || !strings.Contains(o.Result.Parts[0].Text, "(image/webp)") {
			t.Fatalf("outcome = %+v, want the image named image/webp", o.Result.Parts)
		}
	})

	t.Run("retries transient PutImage failures with clock backoff", func(t *testing.T) {
		blobs := newFakeImageBlobs()
		blobs.putFails = 2
		blobs.putErr = errors.New("temporary storage hiccup")
		clk := &instantClock{now: time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)}
		pngB64 := base64.StdEncoding.EncodeToString(makePNGBytes(t, 32, 32))
		cat := makeCat(t, blobs, clk, pngB64, "image/png")
		o, err := cat.Execute(context.Background(), toolrt.Invocation{
			Scope: toolrt.Scope{Owner: "alice", Branch: "b1", Run: "r1", Selection: sel},
			Name:  app.ToolGenerateImage,
			Args:  `{"prompt":"fox"}`,
		})
		if err != nil || o.IsError {
			t.Fatalf("retry success = (%+v, %v)", o, err)
		}
		if blobs.putCalls != 3 {
			t.Fatalf("putCalls = %d, want 3", blobs.putCalls)
		}
		wantBackoffs := []time.Duration{100 * time.Millisecond, 200 * time.Millisecond}
		if !slices.Equal(clk.waited, wantBackoffs) {
			t.Fatalf("backoffs = %v, want %v", clk.waited, wantBackoffs)
		}
		if gotMime := o.Result.Parts[1].Image.MIMEType; gotMime != "image/png" {
			t.Fatalf("stored mime = %q, want image/png", gotMime)
		}
	})

	t.Run("does not retry permanent PutImage errors", func(t *testing.T) {
		blobs := newFakeImageBlobs()
		blobs.putFails = 3
		blobs.putErr = filesdomain.ErrTooLarge
		clk := &instantClock{now: time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)}
		pngB64 := base64.StdEncoding.EncodeToString(makePNGBytes(t, 32, 32))
		cat := makeCat(t, blobs, clk, pngB64, "image/png")
		o, err := cat.Execute(context.Background(), toolrt.Invocation{
			Scope: toolrt.Scope{Owner: "alice", Branch: "b1", Run: "r1", Selection: sel},
			Name:  app.ToolGenerateImage,
			Args:  `{"prompt":"fox"}`,
		})
		if err != nil || !o.IsError {
			t.Fatalf("permanent err = (%+v, %v), want error outcome", o, err)
		}
		if blobs.putCalls != 1 || len(clk.waited) != 0 {
			t.Fatalf("putCalls=%d backoffs=%v, want 1 attempt and 0 waits", blobs.putCalls, clk.waited)
		}
	})
}

// A failure the user resolves by choosing another image model says so in the
// result's display, for the client to offer the choice; the model-facing text
// is not the signal. Any other failure says nothing of it.
func TestGenerateImageFailureSaysWhenAnotherModelFixesIt(t *testing.T) {
	t.Parallel()
	var runErr error
	runner := &fakeImageRunner{fn: func(context.Context, []*schema.Message, modelapp.InternalRun) ([]*schema.Message, error) {
		return nil, runErr
	}}
	cat, err := app.RegisterTools(context.Background(), app.Deps{}, app.ImageTools(app.ImageDeps{
		Images:       newFakeImageBlobs(),
		Conversation: &fakeConvImages{},
		Models:       fakeImageCatalog{entries: testImageModels()},
		Runner:       runner,
	}))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, model, args string
		runErr            error
		needsModel        bool
	}{
		{"no image model chosen", "", `{"prompt":"cat"}`, nil, true},
		{"chosen model gone", "nope", `{"prompt":"cat"}`, nil, true},
		{"chosen model draws no images", "plain-llm", `{"prompt":"cat"}`, nil, true},
		{"text-to-image model given references", "img-t2i-only", `{"prompt":"edit","reference_images":["attachment:/n1/0"]}`, nil, true},
		{"chosen model has no channel", "img-gen-pro", `{"prompt":"cat"}`, modeldomain.ErrNoCandidate, true},
		{"parameter the model lacks", "img-gen-pro", `{"prompt":"cat","aspect_ratio":"99:1"}`, nil, false},
		{"upstream failure", "img-gen-pro", `{"prompt":"cat"}`, errors.New("upstream 500: no image generation model; ask the user to pick a model"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runErr = tc.runErr
			o, err := cat.Execute(context.Background(), toolrt.Invocation{
				Scope: toolrt.Scope{Owner: "alice", Branch: "b1", Run: "r1", Selection: tool.Selection{Mode: "agent", Groups: []string{app.GroupImage}, ImageModel: tc.model}},
				Name:  app.ToolGenerateImage,
				Args:  tc.args,
			})
			if err != nil || !o.IsError {
				t.Fatalf("outcome = (%+v, %v), want a failed result", o, err)
			}
			var disp struct {
				ImageGen *app.ImageGenDisplay `json:"image_gen"`
			}
			if len(o.Display) > 0 {
				if err := json.Unmarshal(o.Display, &disp); err != nil {
					t.Fatalf("display %s: %v", o.Display, err)
				}
			}
			if got := disp.ImageGen != nil && disp.ImageGen.NeedsModel; got != tc.needsModel {
				t.Fatalf("needs_model = %v, want %v (display %s)", got, tc.needsModel, o.Display)
			}
		})
	}
}

// A reference image reaches the model as inline bytes, so it is bounded by
// what the model boundary inlines even when the model itself takes more.
func TestGenerateImageReferenceBoundedByFitSourceLimit(t *testing.T) {
	t.Parallel()
	blobs := newFakeImageBlobs()
	refPNG := makePNGBytes(t, 16, 16)
	blobs.seedMetaOnly("u/alice/images/fittable", "image/png", 15<<20)
	blobs.seedMetaOnly("u/alice/images/huge", "image/png", 32<<20+1)
	conv := &fakeConvImages{entries: map[string]fakeConvEntry{
		"alice|b1|n_fit|0":  {key: "u/alice/images/fittable", mime: "image/png"},
		"alice|b1|n_huge|0": {key: "u/alice/images/huge", mime: "image/png"},
	}}
	outB64 := base64.StdEncoding.EncodeToString(refPNG)
	runner := &fakeImageRunner{
		fn: func(_ context.Context, _ []*schema.Message, _ modelapp.InternalRun) ([]*schema.Message, error) {
			b64 := outB64
			return []*schema.Message{{
				Role: schema.Assistant,
				AssistantGenMultiContent: []schema.MessageOutputPart{{
					Type:  schema.ChatMessagePartTypeImageURL,
					Image: &schema.MessageOutputImage{MessagePartCommon: schema.MessagePartCommon{Base64Data: &b64, MIMEType: "image/png"}},
				}},
			}}, nil
		},
	}
	cat, err := app.RegisterTools(context.Background(), app.Deps{}, app.ImageTools(app.ImageDeps{
		Images: blobs, Conversation: conv, Models: fakeImageCatalog{entries: testImageModels()}, Runner: runner, MaxCalls: 2,
	}))
	if err != nil {
		t.Fatal(err)
	}
	// 15 MiB exceeds the model's 10 MiB MaxInputImageBytes, but is <= 32 MiB
	// MaxFitSourceBytes so precheck passes and leaves in-place fitting to the model boundary.
	o, err := cat.Execute(context.Background(), toolrt.Invocation{
		Scope: toolrt.Scope{Owner: "alice", Branch: "b1", Run: "r1",
			Selection: tool.Selection{Mode: "agent", Groups: []string{app.GroupImage}, ImageModel: "img-gen-pro"}},
		Name: app.ToolGenerateImage,
		Args: `{"prompt":"edit","reference_images":["attachment:/n_fit/0"]}`,
	})
	if err != nil || o.IsError {
		t.Fatalf("15 MiB reference with 10 MiB model cap should pass precheck for in-place fitting: (%+v, %v)", o, err)
	}
	if runner.count() != 1 {
		t.Fatalf("runner = %d, want 1", runner.count())
	}
	// Over 32 MiB MaxFitSourceBytes is rejected at precheck via Stat without opening.
	o, err = cat.Execute(context.Background(), toolrt.Invocation{
		Scope: toolrt.Scope{Owner: "alice", Branch: "b1", Run: "r1",
			Selection: tool.Selection{Mode: "agent", Groups: []string{app.GroupImage}, ImageModel: "img-gen-pro"}},
		Name: app.ToolGenerateImage,
		Args: `{"prompt":"edit","reference_images":["attachment:/n_huge/0"]}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !o.IsError || !strings.Contains(o.Result.Parts[0].Text, "exceeds maximum size of 32.0MB") {
		t.Fatalf("over 32 MiB reference = %+v", o)
	}
	if blobs.openCount["u/alice/images/huge"] != 0 || runner.count() != 1 {
		t.Fatalf("open=%d runner=%d, want 0 and 1", blobs.openCount["u/alice/images/huge"], runner.count())
	}
}

type fakeImageModelSettings struct {
	mu    sync.Mutex
	model string
	err   error
	calls int
}

func (f *fakeImageModelSettings) DefaultImageModel(_ context.Context, _ kernel.OwnerID) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.model, f.err
}

func TestGenerateImageModelSelectionAndFallback(t *testing.T) {
	t.Parallel()
	entries := testImageModels()
	entries[0].Available = true // img-gen-pro
	entries[1].Available = true // img-t2i-only

	outPNG := makePNGBytes(t, 16, 16)
	b64 := base64.StdEncoding.EncodeToString(outPNG)
	var calledModels []modeldomain.ModelID
	runner := &fakeImageRunner{
		fn: func(_ context.Context, _ []*schema.Message, r modelapp.InternalRun) ([]*schema.Message, error) {
			calledModels = append(calledModels, r.Spec.Model)
			return []*schema.Message{{
				Role: schema.Assistant,
				AssistantGenMultiContent: []schema.MessageOutputPart{{
					Type:  schema.ChatMessagePartTypeImageURL,
					Image: &schema.MessageOutputImage{MessagePartCommon: schema.MessagePartCommon{Base64Data: &b64, MIMEType: "image/png"}},
				}},
			}}, nil
		},
	}
	settings := &fakeImageModelSettings{model: "img-t2i-only"}
	cat, err := app.RegisterTools(context.Background(), app.Deps{}, app.ImageTools(app.ImageDeps{
		Images:        newFakeImageBlobs(),
		Conversation:  &fakeConvImages{},
		Models:        fakeImageCatalog{entries: entries},
		ImageSettings: settings,
		Runner:        runner,
	}))
	if err != nil {
		t.Fatal(err)
	}

	exec := func(runModel, args string) toolrt.Outcome {
		t.Helper()
		o, err := cat.Execute(context.Background(), toolrt.Invocation{
			Scope: toolrt.Scope{Owner: "alice", Branch: "b1", Run: "r1",
				Selection: tool.Selection{Mode: "agent", Groups: []string{app.GroupImage}, ImageModel: runModel}},
			Name: app.ToolGenerateImage,
			Args: args,
		})
		if err != nil {
			t.Fatalf("Execute(%q, %s): %v", runModel, args, err)
		}
		return o
	}

	// 1. Explicit call model overrides run model and global default without reading global settings.
	o := exec("img-gen-pro", `{"prompt":"cat","model":"Text-to-Image Only"}`)
	if o.IsError || calledModels[len(calledModels)-1] != "mdl-img-t2i" {
		t.Fatalf("call override failed: outcome=%+v called=%v", o, calledModels)
	}
	if settings.calls != 0 {
		t.Fatalf("settings.calls = %d, want 0 when call model is set", settings.calls)
	}

	// 2. Run model overrides global default without reading global settings.
	o = exec("img-gen-pro", `{"prompt":"dog"}`)
	if o.IsError || calledModels[len(calledModels)-1] != "mdl-img-1" {
		t.Fatalf("run selection failed: outcome=%+v called=%v", o, calledModels)
	}
	if settings.calls != 0 {
		t.Fatalf("settings.calls = %d, want 0 when run model is set", settings.calls)
	}

	// 3. Empty call and run falls back to owner's global default image model.
	o = exec("", `{"prompt":"bird"}`)
	if o.IsError || calledModels[len(calledModels)-1] != "mdl-img-t2i" {
		t.Fatalf("global default failed: outcome=%+v called=%v", o, calledModels)
	}
	if settings.calls != 1 {
		t.Fatalf("settings.calls = %d, want 1", settings.calls)
	}

	// 4. Stale global default falls through to first available image model in catalog order.
	settings.model = "deleted-model"
	o = exec("", `{"prompt":"fish"}`)
	if o.IsError || calledModels[len(calledModels)-1] != "mdl-img-1" {
		t.Fatalf("auto fallback failed: outcome=%+v called=%v", o, calledModels)
	}

	// 5. Invalid call model returns error with available models list and does not fall back or set needs_model.
	before := len(calledModels)
	o = exec("img-gen-pro", `{"prompt":"hat","model":"nonexistent"}`)
	if !o.IsError || len(calledModels) != before {
		t.Fatalf("invalid call model should error without running: outcome=%+v", o)
	}
	msg := o.Result.Parts[0].Text
	if !strings.Contains(msg, "available image models:") || !strings.Contains(msg, "img-gen-pro") {
		t.Fatalf("error missing available models hint: %s", msg)
	}
	var disp struct {
		ImageGen *app.ImageGenDisplay `json:"image_gen"`
	}
	if len(o.Display) > 0 {
		if err := json.Unmarshal(o.Display, &disp); err != nil {
			t.Fatal(err)
		}
	}
	if disp.ImageGen != nil && disp.ImageGen.NeedsModel {
		t.Fatalf("invalid call model with alternatives should not set needs_model: %s", o.Display)
	}
}

// countingFiles counts the space reads it serves.
type countingFiles struct {
	fakeFiles
	reads *int
}

func (f countingFiles) Read(ctx context.Context, o kernel.OwnerID, p filesdomain.Path, off, n int64) (filesdomain.EntryView, io.ReadCloser, error) {
	*f.reads++
	return f.fakeFiles.Read(ctx, o, p, off, n)
}

// A space reference image is read only where the run's path policy lets
// it read, as every other file tool does; outside it nothing is read.
func TestGenerateImageSpaceReferenceFollowsPathPolicy(t *testing.T) {
	t.Parallel()
	pic := makePNGBytes(t, 32, 32)
	reads := 0
	cloud := countingFiles{fakeFiles{files: map[string]string{"alice/jail/ok.png": string(pic), "alice/outside.png": string(pic)}}, &reads}
	b64 := base64.StdEncoding.EncodeToString(pic)
	runner := &fakeImageRunner{fn: func(context.Context, []*schema.Message, modelapp.InternalRun) ([]*schema.Message, error) {
		return []*schema.Message{{Role: schema.Assistant, AssistantGenMultiContent: []schema.MessageOutputPart{{
			Type:  schema.ChatMessagePartTypeImageURL,
			Image: &schema.MessageOutputImage{MessagePartCommon: schema.MessagePartCommon{Base64Data: &b64, MIMEType: "image/png"}},
		}}}}, nil
	}}
	cat, err := app.RegisterTools(context.Background(), app.Deps{}, app.ImageTools(app.ImageDeps{
		Images: newFakeImageBlobs(), CloudSpace: cloud, Models: fakeImageCatalog{entries: testImageModels()}, Runner: runner,
	}))
	if err != nil {
		t.Fatal(err)
	}
	sel := tool.Selection{Mode: "agent", Groups: []string{app.GroupImage, app.GroupFS}, ImageModel: "img-gen-pro"}
	jail := toolrt.AllowOnlyPaths(toolrt.PathRule{Space: toolrt.PathSpaceCloud, Prefix: "jail"})
	for _, tt := range []struct {
		name   string
		policy *toolrt.PathPolicy
		ref    string
		denied bool
	}{
		{"outside the jail", jail, "space:/outside.png", true},
		{"inside the jail", jail, "space:/jail/ok.png", false},
		{"no policy", nil, "space:/outside.png", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			reads = 0
			o, err := cat.Execute(context.Background(), toolrt.Invocation{
				Scope: toolrt.Scope{Owner: "alice", Branch: "b1", Run: "r1", Selection: sel, PathPolicy: tt.policy},
				Name:  app.ToolGenerateImage,
				Args:  fmt.Sprintf(`{"prompt":"edit","reference_images":[%q]}`, tt.ref),
			})
			if err != nil {
				t.Fatal(err)
			}
			if tt.denied {
				if !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) || reads != 0 {
					t.Fatalf("outcome %+v after %d reads; want ErrPathDenied and no read", o, reads)
				}
				return
			}
			if o.IsError || reads != 1 {
				t.Fatalf("outcome %+v after %d reads; want the image read once", o, reads)
			}
		})
	}
}
