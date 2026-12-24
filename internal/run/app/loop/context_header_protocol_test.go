package loop

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/toolrt"
)

var updateHeaderGolden = flag.Bool("update", false, "update golden files")

func checkHeaderGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *updateHeaderGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create)", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("outbound request differs from frozen golden %s\n got: %s\nwant: %s", path, got, want)
	}
}

// A frozen layout-1 timeline (with memory, a compacted Segment/Handoff, and an
// old CAS tool schema) reconciled after a deploy with an updated tool
// description and new system rules must:
//  1. keep outbound system, tools, opening Snapshot, and Handoff identical
//     across reconcile (adding only a tail ContextDelta), and
//  2. match frozen per-protocol golden bytes across all four protocol adapters,
//     locking mergeMemory, unwrapEpochShell, Handoff, and protocol encoders
//     against silent cross-release drift.
func TestLegacyLayout1OutboundHeaderInvariantAcrossProtocols(t *testing.T) {
	t.Parallel()
	oldSnap, err := toolrt.SnapshotOf(&schema.ToolInfo{
		Name: "Monitor",
		Desc: "old monitor description",
		ParamsOneOf: toolrt.Params(map[string]*schema.ParameterInfo{
			"command": {Type: schema.String, Desc: "Command to run", Required: true},
		}),
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	newSnap, err := toolrt.SnapshotOf(&schema.ToolInfo{
		Name: "Monitor",
		Desc: "updated monitor description after release",
		ParamsOneOf: toolrt.Params(map[string]*schema.ParameterInfo{
			"command": {Type: schema.String, Desc: "Command to run", Required: true},
		}),
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	snaps := map[string]wire.ToolSnapshot{oldSnap.Hash: oldSnap, newSnap.Hash: newSnap}

	epText := domain.WrapSystemReminder("Cloud space: Read, Write, Edit and Glob take a space:/ reference.\n\n" + ambientNote)
	ref := func(seq kernel.Seq) wire.NodeRef { return wire.NodeRef{Branch: "b1", Seq: seq} }
	seg := &convdomain.SegmentView{
		ID:      "seg-1",
		UpTo:    ref(2),
		Summary: "Earlier turns discussed log monitoring.",
	}
	entries := []wire.PathEntry{
		{Ref: ref(2), Entry: wire.Node{ID: "u0", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "earlier"}}}},
		{Ref: ref(3), Entry: wire.ContextEpochEntry{
			ContextEpoch: wire.ContextEpoch{
				SegmentID:        seg.ID,
				Tools:            []wire.ToolRef{{Name: oldSnap.Name, Hash: oldSnap.Hash}},
				Instructions:     "Be concise.",
				InstructionsHash: wire.InstructionsHash("Be concise."),
				MemoryFragments:  []string{"User prefers short replies."},
				Reason:           wire.EpochReasonCompaction,
				Layout:           1,
			},
			Text: epText,
		}},
		{Ref: ref(4), Entry: wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "watch logs"}}}},
		{Ref: ref(5), Entry: wire.Node{ID: "a1", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "watching"}}}},
		{Ref: ref(6), Entry: wire.Node{ID: "u2", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "status?"}}}},
	}

	capture := func(tl []wire.PathEntry, p protocolAdapter) ([]byte, map[string]any) {
		t.Helper()
		reg := wire.NewRegistry()
		if err := protocol.RegisterExtras(reg); err != nil {
			t.Fatal(err)
		}
		a := &attempt{
			d:         &Driver{registry: reg},
			snapshots: snaps,
			calls:     map[domain.CallKey]callInfo{},
			byWire:    map[string]domain.CallKey{},
		}
		for _, e := range tl {
			if err := a.apply(e.Ref, e.No, e.Entry, nil); err != nil {
				t.Fatal(err)
			}
		}
		plan, err := domain.CompileContext(domain.CompileInput{Entries: a.timeline(), Segment: seg, Snapshots: snaps})
		if err != nil {
			t.Fatal(err)
		}
		msgs, _, err := a.materialize(&plan, false)
		if err != nil {
			t.Fatal(err)
		}
		tools := make([]*schema.ToolInfo, len(plan.Tools))
		for i, s := range plan.Tools {
			ti, err := toolrt.ToolInfoOf(s)
			if err != nil {
				t.Fatal(err)
			}
			tools[i] = ti
		}
		rt := &captureRoundTripper{contentType: p.contentType, replyBody: p.reply}
		m, err := (protocol.Models{}).New(context.Background(), p.format, p.cfg, rt)
		if err != nil {
			t.Fatal(err)
		}
		m, err = m.WithTools(tools)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.Generate(context.Background(), msgs); err != nil {
			t.Fatalf("%s Generate: %v", p.name, err)
		}
		var body map[string]any
		if err := json.Unmarshal(rt.captured, &body); err != nil {
			t.Fatalf("%s unmarshal: %v", p.name, err)
		}
		return rt.captured, body
	}

	// Reconcile the frozen layout-1 timeline with the updated live tool.
	in := domain.ReconcileInput{
		Entries:      entries,
		Segment:      seg,
		Snapshots:    snaps,
		DesiredTools: []wire.ToolSnapshot{newSnap},
		Instructions: "Be concise.",
	}
	folded := domain.FoldContext(entries)
	if reason, open := domain.NeedsEpoch(folded, in); open {
		t.Fatalf("layout-1 timeline opened epoch on deploy: %q", reason)
	}
	res := domain.PlanDelta(folded, in)
	if res.Kind != domain.ReconcileDelta {
		t.Fatalf("PlanDelta = %d, want ReconcileDelta", res.Kind)
	}
	afterEntries := append(append([]wire.PathEntry(nil), entries...), wire.PathEntry{Ref: ref(7), Entry: res.Entry})

	// Second reconcile must be a Noop.
	in2 := in
	in2.Entries = afterEntries
	if r2 := domain.PlanDelta(domain.FoldContext(afterEntries), in2); r2.Kind != domain.ReconcileNoop {
		t.Fatalf("second reconcile = %d, want ReconcileNoop", r2.Kind)
	}

	for _, p := range protocolAdapters() {
		t.Run(p.name, func(t *testing.T) {
			_, before := capture(entries, p)
			afterRaw, after := capture(afterEntries, p)
			checkHeaderGolden(t, "legacy_layout1_header_"+p.name+".json", afterRaw)
			switch p.format {
			case modeldomain.FormatAnthropic:
				if !reflect.DeepEqual(before["system"], after["system"]) {
					t.Fatalf("anthropic system changed:\nbefore=%v\nafter=%v", before["system"], after["system"])
				}
				if !reflect.DeepEqual(before["tools"], after["tools"]) {
					t.Fatalf("anthropic tools changed:\nbefore=%v\nafter=%v", before["tools"], after["tools"])
				}
				bMsgs := before["messages"].([]any)
				aMsgs := after["messages"].([]any)
				if len(aMsgs) != len(bMsgs)+1 {
					t.Fatalf("anthropic messages len = %d, want %d", len(aMsgs), len(bMsgs)+1)
				}
				if !reflect.DeepEqual(bMsgs[0], aMsgs[0]) || !reflect.DeepEqual(bMsgs[1], aMsgs[1]) {
					t.Fatalf("anthropic snapshot/handoff messages[0..1] changed")
				}
			case modeldomain.FormatGoogle:
				if !reflect.DeepEqual(before["systemInstruction"], after["systemInstruction"]) {
					t.Fatalf("gemini systemInstruction changed")
				}
				if !reflect.DeepEqual(before["tools"], after["tools"]) {
					t.Fatalf("gemini tools changed")
				}
				bCont := before["contents"].([]any)
				aCont := after["contents"].([]any)
				if len(aCont) != len(bCont)+1 || !reflect.DeepEqual(bCont[0], aCont[0]) || !reflect.DeepEqual(bCont[1], aCont[1]) {
					t.Fatalf("gemini snapshot/handoff contents[0..1] changed")
				}
			case modeldomain.FormatOpenAIResponses:
				if before["instructions"] != nil || after["instructions"] != nil {
					t.Fatalf("responses unexpectedly set top-level instructions: before=%v after=%v", before["instructions"], after["instructions"])
				}
				if !reflect.DeepEqual(before["tools"], after["tools"]) {
					t.Fatalf("responses tools changed")
				}
				bIn := before["input"].([]any)
				aIn := after["input"].([]any)
				if len(aIn) != len(bIn)+1 || !reflect.DeepEqual(bIn[0], aIn[0]) || !reflect.DeepEqual(bIn[1], aIn[1]) || !reflect.DeepEqual(bIn[2], aIn[2]) {
					t.Fatalf("responses instructions/snapshot/handoff input[0..2] changed")
				}
				if tail, _ := aIn[len(aIn)-1].(map[string]any); tail["role"] != "developer" {
					t.Fatalf("responses delta role = %v, want developer", tail["role"])
				}
			case modeldomain.FormatOpenAI:
				if !reflect.DeepEqual(before["tools"], after["tools"]) {
					t.Fatalf("chat tools changed")
				}
				bMsgs := before["messages"].([]any)
				aMsgs := after["messages"].([]any)
				if len(aMsgs) != len(bMsgs)+1 || !reflect.DeepEqual(bMsgs[0], aMsgs[0]) || !reflect.DeepEqual(bMsgs[1], aMsgs[1]) || !reflect.DeepEqual(bMsgs[2], aMsgs[2]) {
					t.Fatalf("chat system/snapshot/handoff messages[0..2] changed")
				}
			}
		})
	}
}

// HeaderBound extras (such as Claude thinking signatures) on assistant nodes
// strictly before HeaderCutIndex (mid-segment epoch, AddTools, or
// SetInstructions) are stripped during materialization, while post-cut
// signatures, healthy single-epoch signatures, and non-header-bound Responses
// items remain intact.
func TestHeaderBoundStripsStaleThinkingBeforeHeaderCut(t *testing.T) {
	t.Parallel()
	readSnap, err := toolrt.SnapshotOf(&schema.ToolInfo{Name: "Read", Desc: "read"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	grepSnap, err := toolrt.SnapshotOf(&schema.ToolInfo{Name: "Grep", Desc: "grep"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	snaps := map[string]wire.ToolSnapshot{readSnap.Hash: readSnap, grepSnap.Hash: grepSnap}
	ref := func(seq kernel.Seq) wire.NodeRef { return wire.NodeRef{Branch: "b1", Seq: seq} }

	const claudeOrigin = "ch-1/claude-sonnet-5-5"
	signedAsst := func(id, sig, text string) wire.Node {
		return wire.Node{
			ID:   kernel.NodeID(id),
			Role: wire.RoleAssistant,
			Parts: wire.Parts{
				wire.Reasoning{Text: "plan-" + id},
				wire.Text{Text: text},
			},
			Extras: wire.Extras{
				Origin: claudeOrigin,
				Values: map[string]json.RawMessage{"_eino_claude_thinking_signature": json.RawMessage(`"` + sig + `"`)},
			},
		}
	}
	baseEpoch := func(reason string) wire.ContextEpochEntry {
		return wire.ContextEpochEntry{
			ContextEpoch: wire.ContextEpoch{
				Tools:            []wire.ToolRef{{Name: readSnap.Name, Hash: readSnap.Hash}},
				Instructions:     "sys",
				InstructionsHash: wire.InstructionsHash("sys"),
				Notes:            []string{wire.ContextNoteUntrustedData},
				Reason:           reason,
				Layout:           domain.ContextLayout,
			},
			Text: domain.WrapSystemReminder("env\n\n" + ambientNote),
		}
	}

	sendClaude := func(t *testing.T, tl []wire.PathEntry) string {
		t.Helper()
		reg := wire.NewRegistry()
		if err := protocol.RegisterExtras(reg); err != nil {
			t.Fatal(err)
		}
		a := &attempt{
			d:         &Driver{registry: reg},
			snapshots: snaps,
			calls:     map[domain.CallKey]callInfo{},
			byWire:    map[string]domain.CallKey{},
		}
		for _, e := range tl {
			if err := a.apply(e.Ref, e.No, e.Entry, nil); err != nil {
				t.Fatal(err)
			}
		}
		plan, err := domain.CompileContext(domain.CompileInput{Entries: a.timeline(), Snapshots: snaps})
		if err != nil {
			t.Fatal(err)
		}
		msgs, _, err := a.materialize(&plan, false)
		if err != nil {
			t.Fatal(err)
		}
		rt := &captureRoundTripper{
			contentType: "text/event-stream",
			replyBody: "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"model\":\"claude-sonnet-5-5\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n" +
				"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"ok\"}}\n\n" +
				"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1}}\n\n" +
				"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
		}
		m, err := (protocol.Models{}).New(context.Background(), modeldomain.FormatAnthropic, modelapp.ModelConfig{
			Upstream: "claude-sonnet-5-5",
			BaseURL:  "http://example.invalid",
			Origin:   claudeOrigin,
		}, rt)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.Generate(context.Background(), msgs); err != nil {
			t.Fatal(err)
		}
		return string(rt.captured)
	}

	t.Run("mid-segment epoch drops pre-epoch signature and keeps post-epoch signature", func(t *testing.T) {
		tl := []wire.PathEntry{
			{Ref: ref(2), Entry: wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "hi"}}}},
			{Ref: ref(3), Entry: baseEpoch(wire.EpochReasonInitial)},
			{Ref: ref(4), Entry: signedAsst("a1", "sig-old-epoch", "first")},
			{Ref: ref(5), Entry: wire.Node{ID: "u2", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "again"}}}},
			{Ref: ref(6), Entry: baseEpoch(wire.EpochReasonLayoutUpgrade)},
			{Ref: ref(7), Entry: signedAsst("a2", "sig-new-epoch", "second")},
			{Ref: ref(8), Entry: wire.Node{ID: "u3", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "third"}}}},
		}
		raw := sendClaude(t, tl)
		if strings.Contains(raw, "sig-old-epoch") {
			t.Fatalf("pre-epoch signature leaked into request: %s", raw)
		}
		if !strings.Contains(raw, "sig-new-epoch") {
			t.Fatalf("post-epoch signature dropped unexpectedly: %s", raw)
		}
	})

	t.Run("AddTools delta drops earlier legacy signature and keeps later signature", func(t *testing.T) {
		tl := []wire.PathEntry{
			{Ref: ref(2), Entry: wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "hi"}}}},
			{Ref: ref(3), Entry: baseEpoch(wire.EpochReasonInitial)},
			{Ref: ref(4), Entry: signedAsst("a1", "sig-before-add", "first")},
			{Ref: ref(5), Entry: wire.Node{ID: "u2", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "add tool"}}}},
			{Ref: ref(6), Entry: wire.ContextDeltaEntry{
				ContextDelta: wire.ContextDelta{AddTools: []wire.ToolRef{{Name: grepSnap.Name, Hash: grepSnap.Hash}}},
				Text:         domain.WrapSystemReminder("Added tools now available: Grep."),
			}},
			{Ref: ref(7), Entry: signedAsst("a2", "sig-after-add", "second")},
			{Ref: ref(8), Entry: wire.Node{ID: "u3", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "third"}}}},
		}
		raw := sendClaude(t, tl)
		if strings.Contains(raw, "sig-before-add") {
			t.Fatalf("pre-AddTools signature leaked: %s", raw)
		}
		if !strings.Contains(raw, "sig-after-add") {
			t.Fatalf("post-AddTools signature dropped: %s", raw)
		}
	})

	t.Run("SetInstructions delta drops earlier legacy signature and keeps later signature", func(t *testing.T) {
		newSys := "sys-v2"
		tl := []wire.PathEntry{
			{Ref: ref(2), Entry: wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "hi"}}}},
			{Ref: ref(3), Entry: baseEpoch(wire.EpochReasonInitial)},
			{Ref: ref(4), Entry: signedAsst("a1", "sig-before-sys", "first")},
			{Ref: ref(5), Entry: wire.Node{ID: "u2", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "switch"}}}},
			{Ref: ref(6), Entry: wire.ContextDeltaEntry{
				ContextDelta: wire.ContextDelta{SetInstructions: &newSys, InstructionsHash: wire.InstructionsHash(newSys)},
			}},
			{Ref: ref(7), Entry: signedAsst("a2", "sig-after-sys", "second")},
			{Ref: ref(8), Entry: wire.Node{ID: "u3", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "third"}}}},
		}
		raw := sendClaude(t, tl)
		if strings.Contains(raw, "sig-before-sys") {
			t.Fatalf("pre-SetInstructions signature leaked: %s", raw)
		}
		if !strings.Contains(raw, "sig-after-sys") {
			t.Fatalf("post-SetInstructions signature dropped: %s", raw)
		}
	})

	t.Run("healthy single-epoch session keeps legacy signature untouched", func(t *testing.T) {
		tl := []wire.PathEntry{
			{Ref: ref(2), Entry: wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "hi"}}}},
			{Ref: ref(3), Entry: baseEpoch(wire.EpochReasonInitial)},
			{Ref: ref(4), Entry: signedAsst("a1", "sig-healthy", "first")},
			{Ref: ref(5), Entry: wire.Node{ID: "u2", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "next"}}}},
		}
		raw := sendClaude(t, tl)
		if !strings.Contains(raw, "sig-healthy") {
			t.Fatalf("healthy single-epoch signature was dropped: %s", raw)
		}
	})

	t.Run("non-header-bound Responses items survive mid-segment epoch", func(t *testing.T) {
		reg := wire.NewRegistry()
		if err := protocol.RegisterExtras(reg); err != nil {
			t.Fatal(err)
		}
		respNode := wire.Node{
			ID:    "a1",
			Role:  wire.RoleAssistant,
			Parts: wire.Parts{wire.Text{Text: "ans"}},
			Extras: wire.Extras{
				Origin:  "ch-r/gpt-5",
				Runtime: map[string]json.RawMessage{"openai_responses_items": json.RawMessage(`{"items":[{"type":"reasoning","id":"rs_1","summary":["s"],"encrypted_content":"enc_keep"}]}`)},
			},
		}
		tl := []wire.PathEntry{
			{Ref: ref(2), Entry: wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "hi"}}}},
			{Ref: ref(3), Entry: baseEpoch(wire.EpochReasonInitial)},
			{Ref: ref(4), Entry: respNode},
			{Ref: ref(5), Entry: baseEpoch("memory_scope_changed")},
			{Ref: ref(6), Entry: wire.Node{ID: "u2", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "next"}}}},
		}
		a := &attempt{
			d:         &Driver{registry: reg},
			snapshots: snaps,
			calls:     map[domain.CallKey]callInfo{},
			byWire:    map[string]domain.CallKey{},
		}
		for _, e := range tl {
			if err := a.apply(e.Ref, e.No, e.Entry, nil); err != nil {
				t.Fatal(err)
			}
		}
		plan, err := domain.CompileContext(domain.CompileInput{Entries: a.timeline(), Snapshots: snaps})
		if err != nil {
			t.Fatal(err)
		}
		msgs, _, err := a.materialize(&plan, false)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, m := range msgs {
			if m.Role == schema.Assistant && m.Extra["openai_responses_items"] != nil {
				found = true
			}
		}
		if !found {
			t.Fatal("Responses items were stripped by HeaderBound; only Claude keys should be header-bound")
		}
	})
}
