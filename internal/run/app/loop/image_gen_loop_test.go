package loop_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/eino/schema"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

// runRequests answers the run's request records of PurposeRun only.
type runRequests usagedomain.Counts

func (f runRequests) Requests(_ context.Context, _ kernel.OwnerID, _ kernel.RunID, purpose string) (usagedomain.Counts, error) {
	if purpose != app.PurposeRun {
		return usagedomain.Counts{}, nil
	}
	return usagedomain.Counts(f), nil
}

type failingAttachments struct {
	base       app.Attachments
	failPutN   atomic.Int32
	stats      atomic.Int32
	sizes      map[string]int64
	inlineOnly string
	statErr    map[string]error
}

func (f *failingAttachments) Put(ctx context.Context, owner kernel.OwnerID, idem, mime string, r io.Reader) (string, error) {
	if f.failPutN.Add(-1) >= 0 {
		return "", errors.New("object store transiently unavailable")
	}
	return f.base.Put(ctx, owner, idem, mime, r)
}

func (f *failingAttachments) Stat(ctx context.Context, owner kernel.OwnerID, key string) (filesapp.ObjectMeta, error) {
	f.stats.Add(1)
	if err, ok := f.statErr[key]; ok {
		return filesapp.ObjectMeta{}, err
	}
	if sz, ok := f.sizes[key]; ok {
		return filesapp.ObjectMeta{Key: key, Size: sz, ModelInlineOnly: key == f.inlineOnly}, nil
	}
	return f.base.Stat(ctx, owner, key)
}

func (f *failingAttachments) Refs() *filesapp.RefService {
	if f.base == nil {
		return nil
	}
	return f.base.Refs()
}

func pureImageCaps(acceptsImage bool) modeldomain.Capabilities {
	st := false
	in := []modeldomain.Modality{modeldomain.ModalityText}
	if acceptsImage {
		in = append(in, modeldomain.ModalityImage)
	}
	return modeldomain.Capabilities{
		Modalities:    modeldomain.Modalities{In: in, Out: []modeldomain.Modality{modeldomain.ModalityImage}},
		SupportsTools: &st,
	}
}

func imgReplyMessage(count int, revised string) *schema.Message {
	raw := base64.StdEncoding.EncodeToString([]byte("png-bytes"))
	parts := make([]schema.MessageOutputPart, 0, count)
	for range count {
		b64 := raw
		parts = append(parts, schema.MessageOutputPart{
			Type: schema.ChatMessagePartTypeImageURL,
			Image: &schema.MessageOutputImage{
				MessagePartCommon: schema.MessagePartCommon{Base64Data: &b64, MIMEType: "image/png"},
			},
		})
	}
	return &schema.Message{
		Role:                     schema.Assistant,
		AssistantGenMultiContent: parts,
		ResponseMeta:             &schema.ResponseMeta{FinishReason: "stop"},
		Extra: map[string]any{
			modelapp.ImageReplyExtra: modelapp.ImageReplyMeta{
				GeneratedImages: count,
				RevisedPrompt:   revised,
			},
		},
	}
}

func TestPureImageRunSkipsToolsHistoryAndBoundaryInbox(t *testing.T) {
	t.Parallel()
	h := newMemHarness(t, turn{raw: []*schema.Message{imgReplyMessage(1, "cinematic lighthouse")}})
	h.system = "system prompt must be omitted for pure image"
	h.mem.Seed(
		msg.Node{ID: "a0", Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r0"}}, Msg: schema.AssistantMessage("prior reply", nil)},
		msg.Node{ID: "u1", Meta: msg.NodeMeta{Kind: wire.RoleUser, Origin: wire.Origin{Run: "r1"}}, Msg: schema.UserMessage("draw a lighthouse")},
	)
	h.tool("AskUserQuestion", tool.Traits{EveryRun: true, ConcurrentSafe: tool.No}, reply("asked"))
	h.mem.AddInput("queued follow-up", 1)
	h.spec = func(s *app.AttemptSpec) {
		s.Config.Model = "m-img-1"
		s.Config.ModelKey = "img-gen-model"
		s.Config.ModelName = "Image Gen Model"
		s.Config.Caps = pureImageCaps(false)
		s.Config.ImageParams = modeldomain.ImageParams{AspectRatio: "16:9", N: 2}
	}

	res := h.mustDrive(app.Ended)
	if res.Outcome.Kind != domain.OutcomeDone {
		t.Fatalf("outcome = %+v, want done", res.Outcome)
	}
	if h.model.calls() != 1 {
		t.Fatalf("model calls = %d, want 1", h.model.calls())
	}
	if gotTools := h.model.toolsAt(0); len(gotTools) != 0 {
		t.Fatalf("pure image run passed %d tool(s), want 0", len(gotTools))
	}
	inMsgs := h.model.input(0)
	if len(inMsgs) != 1 || inMsgs[0].Role != schema.User || inMsgs[0].Content != "draw a lighthouse" {
		t.Fatalf("pure image model input = %+v, want single user turn only", inMsgs)
	}
	// Pending inbox item must NOT be claimed at RoundBoundary on pure-image run.
	for _, n := range h.mem.Nodes() {
		if n.Msg.Content == "queued follow-up" {
			t.Fatalf("pure image run unexpectedly claimed pending inbox item")
		}
	}

	// Verify CUSTOM image_content carries its stored key and its attachment ref.
	imgEvents := customs(h, runevent.ImageContentName)
	if len(imgEvents) != 1 {
		t.Fatalf("image_content events = %d, want 1", len(imgEvents))
	}
	var ic runevent.ImageContent
	if err := json.Unmarshal(imgEvents[0], &ic); err != nil {
		t.Fatal(err)
	}
	if ic.Key == "" || ic.Attach != (resourceuri.AttachmentRef{Node: kernel.NodeID(ic.MessageID), Index: 0}) || ic.MIMEType != "image/png" {
		t.Fatalf("image_content = %+v", ic)
	}

	// Verify CUSTOM message_usage carries generated_images even when token counts are zero.
	usageEvents := customs(h, runevent.MessageUsageName)
	if len(usageEvents) != 1 {
		t.Fatalf("message_usage events = %d, want 1", len(usageEvents))
	}
	var mu runevent.MessageUsage
	if err := json.Unmarshal(usageEvents[0], &mu); err != nil {
		t.Fatal(err)
	}
	if mu.Usage.GeneratedImages != 1 || mu.Usage.Total != 0 {
		t.Fatalf("message_usage = %+v, want generated_images=1 total=0", mu.Usage)
	}

	// Verify CUSTOM message_display carries matching messageId and image_gen metadata.
	dispEvents := customs(h, runevent.MessageDisplayName)
	if len(dispEvents) != 1 {
		t.Fatalf("message_display events = %d, want 1", len(dispEvents))
	}
	var md runevent.MessageDisplay
	if err := json.Unmarshal(dispEvents[0], &md); err != nil {
		t.Fatal(err)
	}
	if md.MessageID != ic.MessageID || len(md.ImageGen) == 0 {
		t.Fatalf("message_display = %+v, want messageId=%q with image_gen", md, ic.MessageID)
	}

	// Verify assistant node persists Display.image_gen with requested_count=2
	// and blocked_count=0 (partial shortfall without explicit safety reason).
	nodes := h.mem.Nodes()
	last := nodes[len(nodes)-1]
	var disp struct {
		ImageGen struct {
			Model          string `json:"model"`
			ModelName      string `json:"model_name"`
			Prompt         string `json:"prompt"`
			RevisedPrompt  string `json:"revised_prompt"`
			RequestedCount int    `json:"requested_count"`
			BlockedCount   int    `json:"blocked_count"`
			PureImage      bool   `json:"pure_image"`
		} `json:"image_gen"`
	}
	if err := json.Unmarshal(last.Meta.Display, &disp); err != nil {
		t.Fatalf("unmarshal display %s: %v", last.Meta.Display, err)
	}
	if disp.ImageGen.Model != "img-gen-model" || disp.ImageGen.Prompt != "draw a lighthouse" ||
		disp.ImageGen.RevisedPrompt != "cinematic lighthouse" || disp.ImageGen.RequestedCount != 2 ||
		disp.ImageGen.BlockedCount != 0 || !disp.ImageGen.PureImage {
		t.Fatalf("assistant display.image_gen = %+v", disp.ImageGen)
	}
}

// TestImageTakeoverAntiDoubleSpend: a taken-over image-output run calls
// upstream again only when every request of its own that may have reached
// upstream (open, interrupted or completed) is a committed round.
func TestImageTakeoverAntiDoubleSpend(t *testing.T) {
	t.Parallel()
	yes := true
	withTools := modeldomain.Capabilities{SupportsTools: &yes, Modalities: modeldomain.Modalities{
		In: []modeldomain.Modality{modeldomain.ModalityText}, Out: []modeldomain.Modality{modeldomain.ModalityText, modeldomain.ModalityImage}}}
	for _, c := range []struct {
		name       string
		caps       modeldomain.Capabilities
		roundOne   bool // the run committed a tool round before the takeover
		requests   usagedomain.Counts
		wantCalled bool
	}{
		{name: "first request never sent", caps: pureImageCaps(false), wantCalled: true},
		{name: "failed requests got no reply", caps: pureImageCaps(false), requests: usagedomain.Counts{Failed: 2}, wantCalled: true},
		{name: "reply received but never committed", caps: pureImageCaps(false), requests: usagedomain.Counts{Completed: 1}},
		{name: "request in flight when the attempt died", caps: pureImageCaps(false), requests: usagedomain.Counts{Interrupted: 1}},
		{name: "request still open", caps: pureImageCaps(false), requests: usagedomain.Counts{Open: 1, Failed: 1}},
		{name: "committed round is not billed again", caps: withTools, roundOne: true, requests: usagedomain.Counts{Completed: 1, Failed: 1}, wantCalled: true},
		{name: "reply after a committed round lost", caps: withTools, roundOne: true, requests: usagedomain.Counts{Completed: 2}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := newMemHarness(t, turn{raw: []*schema.Message{imgReplyMessage(1, "")}})
			h.ports = func(p *app.Ports) { p.Usage = runRequests(c.requests) }
			h.spec = func(s *app.AttemptSpec) { s.Config.Caps = c.caps }
			h.mem.Seed(msg.Node{ID: "u1", Meta: msg.NodeMeta{Kind: wire.RoleUser, Origin: wire.Origin{Run: "r1"}}, Msg: schema.UserMessage("paint")})
			if c.roundOne {
				h.mem.Seed(msg.Node{ID: "a1", Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r1"}},
					Msg: &schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{call("c1", "Read", `{}`)}}})
				h.mem.Seed(msg.Node{ID: "t1", Meta: msg.NodeMeta{Kind: wire.RoleTool, Origin: wire.Origin{Run: "r1"}},
					Msg: schema.ToolMessage("read", "c1", schema.WithToolName("Read"))})
			}
			res := h.mustDrive(app.Ended)
			if !c.wantCalled {
				if res.Outcome.Kind != domain.OutcomeFailed || h.model.calls() != 0 {
					t.Fatalf("outcome = %+v, upstream calls = %d; want failed with no call", res.Outcome, h.model.calls())
				}
				return
			}
			if res.Outcome.Kind != domain.OutcomeDone || h.model.calls() != 1 {
				t.Fatalf("outcome = %+v, upstream calls = %d; want done after one call", res.Outcome, h.model.calls())
			}
		})
	}
}

func TestImageDeliveryRetriesFinitelyAndNeverRequeues(t *testing.T) {
	t.Parallel()
	t.Run("transient store failure recovers in memory", func(t *testing.T) {
		t.Parallel()
		h := newMemHarness(t, turn{raw: []*schema.Message{imgReplyMessage(1, "")}})
		h.mem.Seed(msg.Node{ID: "u1", Meta: msg.NodeMeta{Kind: wire.RoleUser, Origin: wire.Origin{Run: "r1"}}, Msg: schema.UserMessage("paint")})
		att := &failingAttachments{base: h.mem}
		att.failPutN.Store(2) // fails twice, succeeds on 3rd attempt
		h.ports = func(p *app.Ports) { p.Attachments = att }
		h.spec = func(s *app.AttemptSpec) { s.Config.Caps = pureImageCaps(false) }

		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("outcome = %+v, want OutcomeDone after in-memory retry", res.Outcome)
		}
		if h.model.calls() != 1 {
			t.Fatalf("model calls = %d, want 1", h.model.calls())
		}
	})

	t.Run("persistent store failure settles as OutcomeFailed without returning error to work", func(t *testing.T) {
		t.Parallel()
		h := newMemHarness(t, turn{raw: []*schema.Message{imgReplyMessage(1, "")}})
		h.mem.Seed(msg.Node{ID: "u1", Meta: msg.NodeMeta{Kind: wire.RoleUser, Origin: wire.Origin{Run: "r1"}}, Msg: schema.UserMessage("paint")})
		att := &failingAttachments{base: h.mem}
		att.failPutN.Store(10) // fails all 3 retries
		h.ports = func(p *app.Ports) { p.Attachments = att }
		h.spec = func(s *app.AttemptSpec) { s.Config.Caps = pureImageCaps(false) }

		res, err := h.drive(t.Context(), false)
		if err != nil {
			t.Fatalf("Drive returned error %v; must settle cleanly without requeueing paid attempt", err)
		}
		if res.Kind != app.Ended || res.Outcome.Kind != domain.OutcomeFailed {
			t.Fatalf("Drive result = %+v, want Ended/OutcomeFailed", res)
		}
		if h.model.calls() != 1 {
			t.Fatalf("model calls = %d, want 1", h.model.calls())
		}
		// Post-commit ordering: no image_content leaked when CommitRound never ran.
		if got := customs(h, runevent.ImageContentName); len(got) != 0 {
			t.Fatalf("leaked %d image_content event(s) on failed delivery", len(got))
		}
	})
}

func TestGenerateImageToolPendingRefResolutionAndLazyRead(t *testing.T) {
	t.Parallel()
	h := newMemHarness(t,
		turn{calls: []schema.ToolCall{call("c1", toolsdomain.ToolGenerateImage, `{"prompt":"red fox"}`)}, stop: "tool_calls"},
		turn{text: "done", stop: "stop"},
	)
	h.tool(toolsdomain.ToolRead, tool.Traits{Group: toolsdomain.GroupFS, ConcurrentSafe: tool.Yes}, reply("ok"))
	h.tool(toolsdomain.ToolGenerateImage, tool.Traits{Group: toolsdomain.GroupImage, NoSpill: true, ConcurrentSafe: tool.Yes}, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
		return toolrt.Outcome{
			Result: &schema.ToolResult{
				Parts: []schema.ToolOutputPart{
					{Type: schema.ToolPartTypeText, Text: "Generated 1 image: " + wire.PendingAttachmentRef(0)},
					msg.ToolImagePart("u/o1/gen0.png", "image/png"),
				},
			},
			Display: json.RawMessage(`{"image_gen":{"model":"img-a","prompt":"red fox"}}`),
		}, nil
	})
	st := true
	h.spec = func(s *app.AttemptSpec) {
		s.Config.Mode = "agent"
		s.Config.Caps = modeldomain.Capabilities{
			Modalities:    modeldomain.Modalities{In: []modeldomain.Modality{modeldomain.ModalityText, modeldomain.ModalityImage}, Out: []modeldomain.Modality{modeldomain.ModalityText}},
			SupportsTools: &st,
		}
	}

	res := h.mustDrive(app.Ended)
	if res.Outcome.Kind != domain.OutcomeDone {
		t.Fatalf("outcome = %+v, want done", res.Outcome)
	}

	// Find committed tool node and verify pending ref was resolved to attachment:/<node_id>/0.
	var toolNode *msg.Node
	for _, n := range h.mem.Nodes() {
		if n.Meta.Kind == wire.RoleTool && n.Msg.ToolCallID == "c1" {
			cp := n
			toolNode = &cp
			break
		}
	}
	if toolNode == nil {
		t.Fatal("missing committed generate_image tool node")
	}
	wantRef := resourceuri.FormatAttachment(toolNode.ID, 0)
	if !strings.Contains(toolNode.Msg.Content, wantRef) || strings.Contains(toolNode.Msg.Content, "pending") {
		t.Fatalf("stored tool receipt = %q, want resolved %q", toolNode.Msg.Content, wantRef)
	}
	if gotResults := h.results(); len(gotResults) != 1 || !strings.Contains(gotResults[0], wantRef) {
		t.Fatalf("streamed TOOL_CALL_RESULT = %v, want %q", gotResults, wantRef)
	}

	// Verify tool_result_metadata carries both image_gen and images[0] with s3_key + resolved ref.
	metas := customs(h, runevent.ToolResultMetadataName)
	if len(metas) != 1 {
		t.Fatalf("tool_result_metadata count = %d, want 1", len(metas))
	}
	var payload struct {
		ToolCallID string `json:"tool_call_id"`
		ImageGen   struct {
			Model  string `json:"model"`
			Prompt string `json:"prompt"`
		} `json:"image_gen"`
		Images []runevent.ShownImage `json:"images"`
	}
	if err := json.Unmarshal(metas[0], &payload); err != nil {
		t.Fatal(err)
	}
	if payload.ToolCallID != "c1" || payload.ImageGen.Model != "img-a" ||
		len(payload.Images) != 1 || payload.Images[0].Key != "u/o1/gen0.png" || payload.Images[0].Attach.Format() != wantRef {
		t.Fatalf("tool_result_metadata = %+v", payload)
	}

	// Round 2 input to main LLM must strip display-only image parts (Agent Strict Lazy-Read).
	round2 := h.model.input(1)
	foundTool := false
	for _, m := range round2 {
		if m.Role == schema.Tool && m.ToolCallID == "c1" {
			foundTool = true
			if len(m.UserInputMultiContent) != 0 {
				t.Fatalf("main LLM round 2 received %d display-only image part(s), want 0", len(m.UserInputMultiContent))
			}
			if !strings.Contains(m.Content, wantRef) {
				t.Fatalf("main LLM round 2 tool text = %q, want %q", m.Content, wantRef)
			}
		}
	}
	if !foundTool {
		t.Fatal("round 2 missing tool result message")
	}
}

// A Vision Chat history image over the inline limit reaches the model only
// as a link. When the bound model cannot take one (a format without image
// URLs on any of its channels, or no public URLs), the model gets a note
// naming it instead, and the reply's display counts it for the client to
// word; otherwise it goes out whole and the reply carries no display.
func TestVisionChatOversizedHistoricalImageNotice(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		links, legacy bool
	}{
		{"model must inline", false, false},
		{"model takes links", true, false},
		{"model takes links except private legacy key", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newMemHarness(t, turn{text: "noted", stop: "stop"})
			h.linksImages = tc.links
			att := oversizedHistory(h)
			if tc.legacy {
				// Both exceed the inline limit. Only the second can use a model URL.
				att.inlineOnly = "u/o1/huge.png"
				att.sizes["u/o1/small.png"] = 33 << 20
			}
			wantNote := !tc.links || tc.legacy
			h.ports = func(p *app.Ports) { p.Attachments = att }

			res := h.mustDrive(app.Ended)
			if res.Outcome.Kind != domain.OutcomeDone {
				t.Fatalf("outcome = %+v, want done", res.Outcome)
			}
			var hist *schema.Message
			for _, m := range h.model.input(0) {
				if m.Role == schema.Assistant {
					hist = m
					break
				}
			}
			if hist == nil {
				t.Fatal("missing historical assistant message in Vision Chat input")
			}
			images, oversizedNote := 0, false
			for _, p := range hist.AssistantGenMultiContent {
				if p.Image != nil {
					images++
				}
				if p.Type == schema.ChatMessagePartTypeText && strings.Contains(p.Text, "attachment:/a_huge/0") &&
					strings.Contains(p.Text, "exceeds 32 MiB") {
					oversizedNote = true
				}
			}
			wantImages := 2
			if wantNote {
				wantImages--
			}
			if images != wantImages || oversizedNote != wantNote {
				t.Fatalf("history sent %d images and oversized note %v, want %d and %v: %+v",
					images, oversizedNote, wantImages, wantNote, hist.AssistantGenMultiContent)
			}
			last := h.mem.Nodes()[len(h.mem.Nodes())-1]
			if !wantNote {
				if strings.Contains(hist.Content, "exceeds 32 MiB") {
					t.Fatalf("linked history contains an unexpected oversized note: %q", hist.Content)
				}
				if len(last.Meta.Display) != 0 {
					t.Fatalf("assistant display = %s, want none", last.Meta.Display)
				}
				return
			}
			var disp struct {
				ImageGen map[string]any `json:"image_gen"`
			}
			if err := json.Unmarshal(last.Meta.Display, &disp); err != nil ||
				!reflect.DeepEqual(disp.ImageGen, map[string]any{"oversized_count": float64(1)}) {
				t.Fatalf("assistant display = %s, want image_gen.oversized_count 1 only", last.Meta.Display)
			}
		})
	}
}

// The count belongs to the request: a reply that came on a later try of it,
// after a try the stream replaced, still reports it.
func TestOversizedCountSurvivesAReplacedTry(t *testing.T) {
	t.Parallel()
	h := newMemHarness(t, turn{text: "half", streamErr: errReset}, turn{text: "noted"})
	att := oversizedHistory(h)
	retrying(h)
	retry := h.ports
	h.ports = func(p *app.Ports) { retry(p); p.Attachments = att }
	h.mustDrive(app.Ended)
	nodes := h.mem.Nodes()
	last := nodes[len(nodes)-1]
	if last.Meta.Superseded || !strings.Contains(string(last.Meta.Display), `"oversized_count":1`) {
		t.Fatalf("reply %+v, display %s; want the oversized count", last.Meta, last.Meta.Display)
	}
}

// oversizedHistory seeds a Vision Chat run whose history holds an image
// over the inline limit (attachment:/a_huge/0) and a small one; the
// returned attachments report their sizes.
func oversizedHistory(h *harness) *failingAttachments {
	stored := func(key string) schema.MessageOutputPart {
		p := schema.MessageOutputPart{Type: schema.ChatMessagePartTypeImageURL,
			Image: &schema.MessageOutputImage{MessagePartCommon: schema.MessagePartCommon{MIMEType: "image/png"}}}
		msg.SetOutputBlobKey(&p, key)
		return p
	}
	h.mem.Seed(
		msg.Node{
			ID:   "a_huge",
			Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r_prev"}},
			Msg: &schema.Message{Role: schema.Assistant, AssistantGenMultiContent: []schema.MessageOutputPart{
				stored("u/o1/huge.png"), stored("u/o1/small.png")}},
		},
		msg.Node{ID: "u_now", Meta: msg.NodeMeta{Kind: wire.RoleUser, Origin: wire.Origin{Run: "r1"}}, Msg: schema.UserMessage("describe")},
	)
	h.spec = func(s *app.AttemptSpec) {
		s.Config.Mode = "chat"
		s.Config.Caps = modeldomain.Capabilities{Modalities: modeldomain.Modalities{
			In: []modeldomain.Modality{modeldomain.ModalityText, modeldomain.ModalityImage}, Out: []modeldomain.Modality{modeldomain.ModalityText}}}
	}
	return &failingAttachments{base: h.mem, sizes: map[string]int64{"u/o1/huge.png": 33 << 20, "u/o1/small.png": 64 << 10}}
}

func TestPureImageContextOverflowSkipsCompaction(t *testing.T) {
	t.Parallel()
	overflowErr := &modelapp.CallError{
		Class: modeldomain.FailContextOverflow,
		Err:   errors.New("prompt exceeds maximum length"),
	}
	h := newMemHarness(t, turn{err: overflowErr})
	h.mem.Seed(
		msg.Node{ID: "a_prev", Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r0"}}, Msg: schema.AssistantMessage("old answer", nil)},
		msg.Node{ID: "u_cur", Meta: msg.NodeMeta{Kind: wire.RoleUser, Origin: wire.Origin{Run: "r1"}}, Msg: schema.UserMessage("very long prompt")},
	)
	h.spec = func(s *app.AttemptSpec) { s.Config.Caps = pureImageCaps(false) }

	res := h.mustDrive(app.Ended)
	if res.Outcome.Kind != domain.OutcomeFailed || res.Outcome.Failure != runevent.FailureContextOverflow {
		t.Fatalf("outcome = %+v, want OutcomeFailed/context_overflow", res.Outcome)
	}
	if h.model.calls() != 1 {
		t.Fatalf("pure-image overflow made %d upstream call(s), want 1 (must never run compaction)", h.model.calls())
	}
}

func TestNonToolMultimodalModelSkipsEveryRunTools(t *testing.T) {
	t.Parallel()
	h := newMemHarness(t, turn{text: "here is your answer", stop: "stop"})
	h.tool("AskUserQuestion", tool.Traits{EveryRun: true, ConcurrentSafe: tool.No}, reply("asked"))
	h.tool("TaskStop", tool.Traits{EveryRun: true, ConcurrentSafe: tool.No}, reply("stopped"))
	st := false
	h.spec = func(s *app.AttemptSpec) {
		s.Config.Mode = "chat"
		s.Config.Caps = modeldomain.Capabilities{
			Modalities: modeldomain.Modalities{
				In:  []modeldomain.Modality{modeldomain.ModalityText, modeldomain.ModalityImage},
				Out: []modeldomain.Modality{modeldomain.ModalityText, modeldomain.ModalityImage},
			},
			SupportsTools: &st,
		}
	}

	res := h.mustDrive(app.Ended)
	if res.Outcome.Kind != domain.OutcomeDone {
		t.Fatalf("outcome = %+v, want done", res.Outcome)
	}
	if got := h.model.toolsAt(0); len(got) != 0 {
		t.Fatalf("non-tool multimodal model received %d tool(s), want 0", len(got))
	}
}

func TestImageGenUsedTracksConcurrentAndCommittedCallsAndScopesPendingRef(t *testing.T) {
	t.Parallel()
	h := newMemHarness(t,
		turn{
			calls: []schema.ToolCall{
				call("c1", toolsdomain.ToolGenerateImage, `{"prompt":"one"}`),
				call("c2", toolsdomain.ToolGenerateImage, `{"prompt":"two"}`),
				call("c3", "read_file", `{"path":"doc.md"}`),
			},
			stop: "tool_calls",
		},
		turn{
			calls: []schema.ToolCall{
				call("c4", toolsdomain.ToolGenerateImage, `{"prompt":"three"}`),
			},
			stop: "tool_calls",
		},
		turn{text: "all done", stop: "stop"},
	)

	var seenMu sync.Mutex
	var seenUsed []int
	var started atomic.Int32
	release := make(chan struct{})
	h.tool(toolsdomain.ToolGenerateImage, tool.Traits{Group: toolsdomain.GroupImage, NoSpill: true, ConcurrentSafe: tool.Yes}, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		seenMu.Lock()
		seenUsed = append(seenUsed, inv.Scope.ImageGenUsed)
		seenMu.Unlock()
		if inv.Scope.Call == "c1" || inv.Scope.Call == "c2" {
			if started.Add(1) == 2 {
				close(release)
			}
			<-release
		}
		return toolrt.Outcome{Result: &schema.ToolResult{Parts: []schema.ToolOutputPart{
			{Type: schema.ToolPartTypeText, Text: "Generated " + wire.PendingAttachmentRef(0)},
		}}}, nil
	})
	literalPending := "documentation mentions " + wire.PendingAttachmentRef(0) + " verbatim"
	h.tool("read_file", idem, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
		return toolrt.Outcome{Result: &schema.ToolResult{Parts: []schema.ToolOutputPart{
			{Type: schema.ToolPartTypeText, Text: literalPending},
		}}}, nil
	})
	st := true
	h.spec = func(s *app.AttemptSpec) {
		s.Config.Mode = "agent"
		s.Config.Caps = modeldomain.Capabilities{
			Modalities:    modeldomain.Modalities{In: []modeldomain.Modality{modeldomain.ModalityText}, Out: []modeldomain.Modality{modeldomain.ModalityText}},
			SupportsTools: &st,
		}
	}

	res := h.mustDrive(app.Ended)
	if res.Outcome.Kind != domain.OutcomeDone {
		t.Fatalf("outcome = %+v, want done", res.Outcome)
	}

	seenMu.Lock()
	gotUsed := append([]int(nil), seenUsed...)
	seenMu.Unlock()
	slices.Sort(gotUsed)
	if !slices.Equal(gotUsed, []int{0, 1, 2}) {
		t.Fatalf("ImageGenUsed across concurrent round1 + round2 = %v, want [0 1 2]", gotUsed)
	}

	// Non-generate_image tool output must keep literal attachment:/pending:node/0 untouched.
	for _, n := range h.mem.Nodes() {
		if n.Meta.Kind == wire.RoleTool && n.Msg.ToolCallID == "c3" {
			if n.Msg.Content != literalPending {
				t.Fatalf("read_file content rewritten to %q, want verbatim %q", n.Msg.Content, literalPending)
			}
			return
		}
	}
	t.Fatal("missing committed read_file tool node")
}
