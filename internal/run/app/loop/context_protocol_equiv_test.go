package loop

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/toolrt"
)

type captureRoundTripper struct {
	contentType string
	replyBody   string
	captured    []byte
}

func (c *captureRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	c.captured = body
	hdr := make(http.Header)
	hdr.Set("Content-Type", c.contentType)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     hdr,
		Body:       io.NopCloser(bytes.NewReader([]byte(c.replyBody))),
		Request:    req,
	}, nil
}

// Legacy, native, and mixed context-entry histories compile and materialize to
// identical Layer-1 hashes and byte-identical wire requests across all four
// protocol adapters.
func TestContextEntriesMaterializeIdenticallyAcrossProtocols(t *testing.T) {
	t.Parallel()
	readSnap, err := toolrt.SnapshotOf(&schema.ToolInfo{
		Name: "Read",
		Desc: "Read a file.",
		ParamsOneOf: toolrt.Params(map[string]*schema.ParameterInfo{
			"path": {Type: schema.String, Desc: "File path", Required: true},
		}),
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	grepSnap, err := toolrt.SnapshotOf(&schema.ToolInfo{
		Name: "Grep",
		Desc: "Search files.",
		ParamsOneOf: toolrt.Params(map[string]*schema.ParameterInfo{
			"pattern": {Type: schema.String, Desc: "Pattern", Required: true},
		}),
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	snaps := map[string]wire.ToolSnapshot{
		readSnap.Hash: readSnap,
		grepSnap.Hash: grepSnap,
	}

	epPayload := wire.ContextEpoch{
		Tools:            []wire.ToolRef{{Name: readSnap.Name, Hash: readSnap.Hash}},
		Instructions:     "Be concise.",
		InstructionsHash: wire.InstructionsHash("Be concise."),
		MemoryFragments:  []string{"User prefers short answers."},
		Env: wire.EnvState{
			Skills: []wire.SkillSummary{{Name: "pdf", Description: "read pdf"}},
		},
		Reason: wire.EpochReasonInitial,
	}
	epText := domain.WrapSystemReminder("initial environment\n\n" + ambientNote)

	deltaPayload := wire.ContextDelta{
		AddTools: []wire.ToolRef{{Name: grepSnap.Name, Hash: grepSnap.Hash}},
		WebMonth: "December 2026",
	}
	const deltaText = "<system-reminder>\nadded Grep\n</system-reminder>"

	ref := func(seq kernel.Seq) wire.NodeRef { return wire.NodeRef{Branch: "b1", Seq: seq} }
	u1 := wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "check main.go"}}}
	a1 := wire.Node{ID: "a1", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "checked"}}}
	u2 := wire.Node{ID: "u2", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "now grep"}}}

	epCopy := epPayload
	deltaCopy := deltaPayload
	legacyEp := wire.Node{ID: "e1", Role: wire.RoleInjection, Parts: wire.Parts{wire.Text{Text: epText}}, ContextEpoch: &epCopy}
	legacyDelta := wire.Node{ID: "d1", Role: wire.RoleInjection, Parts: wire.Parts{wire.Text{Text: deltaText}}, ContextDelta: &deltaCopy}
	nativeEp := wire.ContextEpochEntry{ContextEpoch: epPayload, Text: epText}
	nativeDelta := wire.ContextDeltaEntry{ContextDelta: deltaPayload, Text: deltaText}

	variants := []struct {
		name    string
		entries []wire.PathEntry
	}{
		{
			name: "legacy",
			entries: []wire.PathEntry{
				{Ref: ref(2), Entry: u1},
				{Ref: ref(3), Entry: legacyEp},
				{Ref: ref(4), Entry: a1},
				{Ref: ref(5), Entry: u2},
				{Ref: ref(6), Entry: legacyDelta},
			},
		},
		{
			name: "native",
			entries: []wire.PathEntry{
				{Ref: ref(2), Entry: u1},
				{Ref: ref(3), Entry: nativeEp},
				{Ref: ref(4), Entry: a1},
				{Ref: ref(5), Entry: u2},
				{Ref: ref(6), Entry: nativeDelta},
			},
		},
		{
			name: "mixed_legacy_epoch_native_delta",
			entries: []wire.PathEntry{
				{Ref: ref(2), Entry: u1},
				{Ref: ref(3), Entry: legacyEp},
				{Ref: ref(4), Entry: a1},
				{Ref: ref(5), Entry: u2},
				{Ref: ref(6), Entry: nativeDelta},
			},
		},
		{
			name: "mixed_native_epoch_legacy_delta",
			entries: []wire.PathEntry{
				{Ref: ref(2), Entry: u1},
				{Ref: ref(3), Entry: nativeEp},
				{Ref: ref(4), Entry: a1},
				{Ref: ref(5), Entry: u2},
				{Ref: ref(6), Entry: legacyDelta},
			},
		},
	}

	type compiled struct {
		plan  domain.CompiledPlan
		msgs  []*schema.Message
		tools []*schema.ToolInfo
	}
	results := make(map[string]compiled, len(variants))
	reg := wire.NewRegistry()
	for _, v := range variants {
		a := &attempt{
			d:         &Driver{registry: reg},
			snapshots: snaps,
			calls:     map[domain.CallKey]callInfo{},
			byWire:    map[string]domain.CallKey{},
		}
		for _, pe := range v.entries {
			if err := a.apply(pe.Ref, pe.No, pe.Entry, nil); err != nil {
				t.Fatalf("%s apply(%v): %v", v.name, pe.Ref, err)
			}
		}
		plan, err := domain.CompileContext(domain.CompileInput{
			Entries:   a.timeline(),
			Snapshots: a.snapshots,
		})
		if err != nil {
			t.Fatalf("%s CompileContext: %v", v.name, err)
		}
		msgs, _, err := a.materialize(&plan, false)
		if err != nil {
			t.Fatalf("%s materialize: %v", v.name, err)
		}
		baseTools, err := compiledTools(plan.Tools)
		if err != nil {
			t.Fatalf("%s compiledTools: %v", v.name, err)
		}
		infos := make([]*schema.ToolInfo, len(baseTools))
		for i, bt := range baseTools {
			info, err := bt.Info(context.Background())
			if err != nil {
				t.Fatalf("%s tool Info: %v", v.name, err)
			}
			infos[i] = info
		}
		results[v.name] = compiled{plan: plan, msgs: msgs, tools: infos}
	}

	base := results["legacy"]
	for _, v := range variants[1:] {
		got := results[v.name]
		if got.plan.EpochID != base.plan.EpochID {
			t.Errorf("%s EpochID = %v, want %v", v.name, got.plan.EpochID, base.plan.EpochID)
		}
		if got.plan.ToolsHash != base.plan.ToolsHash {
			t.Errorf("%s ToolsHash mismatch", v.name)
		}
		if got.plan.HeaderHash != base.plan.HeaderHash {
			t.Errorf("%s HeaderHash mismatch", v.name)
		}
		if !reflect.DeepEqual(got.plan.PrefixHashes, base.plan.PrefixHashes) {
			t.Errorf("%s PrefixHashes mismatch", v.name)
		}
	}

	adapters := protocolAdapters()
	for _, ad := range adapters {
		t.Run(ad.name, func(t *testing.T) {
			var want []byte
			for i, v := range variants {
				rt := &captureRoundTripper{contentType: ad.contentType, replyBody: ad.reply}
				client, err := (protocol.Models{}).New(context.Background(), ad.format, ad.cfg, rt)
				if err != nil {
					t.Fatalf("%s Models.New: %v", v.name, err)
				}
				c := results[v.name]
				client, err = client.WithTools(c.tools)
				if err != nil {
					t.Fatalf("%s WithTools: %v", v.name, err)
				}
				if _, err := client.Generate(context.Background(), c.msgs); err != nil {
					t.Fatalf("%s Generate: %v", v.name, err)
				}
				if i == 0 {
					want = rt.captured
					continue
				}
				if !bytes.Equal(rt.captured, want) {
					t.Errorf("%s request differs from legacy:\ngot  %s\nwant %s", v.name, rt.captured, want)
				}
			}
		})
	}
}

// protocolAdapter is one model protocol a request goes out through, with a
// canned reply.
type protocolAdapter struct {
	name        string
	format      modeldomain.Format
	cfg         modelapp.ModelConfig
	contentType string
	reply       string
}

// protocolAdapters are the four protocol adapters.
func protocolAdapters() []protocolAdapter {
	const (
		anthropicReply = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-sonnet-4-5\",\"content\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":0}}}\n\n" +
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n" +
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
		googleReply    = `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"totalTokenCount":12}}`
		chatReply      = `{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`
		responsesReply = `{"id":"resp_1","status":"completed","output":[{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}`
	)
	return []protocolAdapter{
		{
			name:        "anthropic",
			format:      modeldomain.FormatAnthropic,
			cfg:         modelapp.ModelConfig{Upstream: "claude-sonnet-4-5", BaseURL: "http://example.invalid", Origin: "o/a"},
			contentType: "text/event-stream",
			reply:       anthropicReply,
		},
		{
			name:        "google",
			format:      modeldomain.FormatGoogle,
			cfg:         modelapp.ModelConfig{Upstream: "gemini-3.8-flash", BaseURL: "http://example.invalid", Origin: "o/g"},
			contentType: "application/json",
			reply:       googleReply,
		},
		{
			name:        "chat_completions",
			format:      modeldomain.FormatOpenAI,
			cfg:         modelapp.ModelConfig{Upstream: "gpt-test", BaseURL: "http://example.invalid", Origin: "o/o"},
			contentType: "application/json",
			reply:       chatReply,
		},
		{
			name:        "responses",
			format:      modeldomain.FormatOpenAIResponses,
			cfg:         modelapp.ModelConfig{Upstream: "gpt-test", BaseURL: "http://example.invalid", Origin: "o/r"},
			contentType: "application/json",
			reply:       responsesReply,
		},
	}
}

// Legacy RoleInjection nodes keep their full Parts (including multi-part media),
// Extras, and single empty-string part behavior without being flattened to a
// single text string; an epoch node holding media is the snapshot as stored.
func TestLegacyMultiPartAndEmptyTextInjectionPreserved(t *testing.T) {
	t.Parallel()
	ref := func(seq kernel.Seq) wire.NodeRef { return wire.NodeRef{Branch: "b1", Seq: seq} }
	ep := &wire.ContextEpoch{Instructions: "sys", InstructionsHash: wire.InstructionsHash("sys"), Reason: wire.EpochReasonInitial}
	multi := wire.Node{
		ID:   "e-multi",
		Role: wire.RoleInjection,
		Parts: wire.Parts{
			wire.Text{Text: "first part"},
			wire.Image{Mime: "image/png", Data: "aGk="},
		},
		Extras: wire.Extras{
			Origin: "custom",
			Values: map[string]json.RawMessage{"k": json.RawMessage(`{"v":1}`)},
		},
		ContextEpoch: ep,
	}
	emptyTextPart := wire.Node{
		ID:           "d-empty-text",
		Role:         wire.RoleInjection,
		Parts:        wire.Parts{wire.Text{Text: ""}},
		ContextDelta: &wire.ContextDelta{},
	}
	zeroParts := wire.Node{
		ID:           "d-zero-parts",
		Role:         wire.RoleInjection,
		ContextDelta: &wire.ContextDelta{},
	}
	u := wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "hi"}}}

	a := &attempt{
		d:         &Driver{registry: wire.NewRegistry()},
		snapshots: map[string]wire.ToolSnapshot{},
		calls:     map[domain.CallKey]callInfo{},
		byWire:    map[string]domain.CallKey{},
	}
	for seq, n := range []wire.Node{u, multi, emptyTextPart, zeroParts} {
		if err := a.apply(ref(kernel.Seq(seq+2)), int64(seq+1), n, nil); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := domain.CompileContext(domain.CompileInput{
		Entries:   a.timeline(),
		Snapshots: a.snapshots,
	})
	if err != nil {
		t.Fatal(err)
	}
	// The multi-part epoch is the snapshot, not in Body; Body holds u and
	// emptyTextPart (len(Parts)==1 is not skipped), while zeroParts
	// (len(Parts)==0) is skipped.
	if plan.Snapshot == nil || !plan.Snapshot.Own || plan.Snapshot.Index != 1 {
		t.Fatalf("snapshot = %+v, want the multi-part epoch as stored", plan.Snapshot)
	}
	if len(plan.Body) != 2 {
		t.Fatalf("Body len = %d, want 2 (u + single empty-text part)", len(plan.Body))
	}
	msgs, _, err := a.materialize(&plan, false)
	if err != nil {
		t.Fatal(err)
	}
	// System + snapshot + 2 body messages.
	if len(msgs) != 4 {
		t.Fatalf("materialized msgs = %d, want 4", len(msgs))
	}
	if len(msgs[1].UserInputMultiContent) != 2 {
		t.Fatalf("multi-part legacy epoch flattened: %+v", msgs[1])
	}
	// Changing Extras on multi must change the snapshot hash and so the
	// header hash.
	multi2 := multi
	multi2.Extras = wire.Extras{Origin: "custom", Values: map[string]json.RawMessage{"k": json.RawMessage(`{"v":2}`)}}
	tl2 := slices.Clone(a.timeline())
	tl2[1].Entry = multi2
	plan2, err := domain.CompileContext(domain.CompileInput{Entries: tl2, Snapshots: a.snapshots})
	if err != nil {
		t.Fatal(err)
	}
	if plan2.HeaderHash == plan.HeaderHash || plan2.PrefixState().SnapshotHash == plan.PrefixState().SnapshotHash {
		t.Fatalf("legacy multi-part epoch Extras change did not change the snapshot and header hashes")
	}
}

func TestPlanReplayPreservesCachedHistory(t *testing.T) {
	t.Parallel()
	call := schema.ToolCall{ID: "old", Function: schema.FunctionCall{Name: "TodoWrite", Arguments: `{"todos":[]}`}}
	assistant := &schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{call, {ID: "keep", Function: schema.FunctionCall{Name: "Read"}}, call}}
	result := &schema.Message{Role: schema.Tool, ToolCallID: "old", ToolName: "TodoWrite"}
	history := []*schema.Message{assistant, result}
	projectPlanNames(history)
	if history[0].ToolCalls[0].Function.Name != "update_plan" || history[0].ToolCalls[2].Function.Name != "update_plan" || history[0].ToolCalls[1].Function.Name != "Read" || history[1].ToolName != "update_plan" {
		t.Fatalf("replayed names: %+v, %s", history[0].ToolCalls, history[1].ToolName)
	}
	if assistant.ToolCalls[0].Function.Name != "TodoWrite" || result.ToolName != "TodoWrite" {
		t.Fatal("mutated cached history")
	}
}
