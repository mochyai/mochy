package loop_test

import (
	"context"
	"slices"
	"testing"

	"github.com/cloudwego/eino/schema"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestReplacedAttemptKeepsReasoningImageAndRawCalls(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		m := imageChunk("half")
		m.ReasoningContent = "thinking"
		m.ToolCalls = []schema.ToolCall{call("c", "read", `{"path":`), call("empty", "read", "")}
		h := newHarness(t, turn{raw: []*schema.Message{m}, streamErr: errReset}, turn{text: "whole"})
		retrying(h)
		h.tool("read", idem, reply("must not execute"))
		h.mustDrive(app.Ended)
		nodes := h.mem.Nodes()
		if len(nodes) != 3 {
			t.Fatalf("nodes = %d", len(nodes))
		}
		n := nodes[1]
		if !n.Meta.Superseded || !n.Meta.Incomplete || len(n.Msg.AssistantGenMultiContent) == 0 {
			t.Fatalf("archived = %+v, %+v", n.Meta, n.Msg)
		}
		stored, err := msg.ToWire(wire.NewRegistry(), n)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(stored.Parts, func(p wire.Part) bool {
			r, ok := p.(wire.Reasoning)
			return ok && r.Text == "thinking"
		}) {
			t.Fatalf("reasoning missing: %+v", stored.Parts)
		}
		if len(n.Msg.ToolCalls) != 2 || n.Msg.ToolCalls[0].Function.Arguments != `{"path":` || n.Msg.ToolCalls[1].Function.Arguments != "" {
			t.Fatalf("raw calls changed: %+v", n.Msg.ToolCalls)
		}
		if got := render(h.model.input(1)); !slices.Equal(got, []string{baseEpochDeveloper(), "user:hello"}) {
			t.Fatal(got)
		}
		for _, c := range h.mem.Chunks() {
			if c.Event.Type == runevent.ToolCallEnd || c.Event.Type == runevent.ToolCallResult {
				t.Fatalf("abandoned call ended: %+v", c.Event)
			}
		}
	})
}

// An attempt is folded only once a new try shows something that replaces
// it. When the next try stops the call before showing anything, nothing
// replaced the attempt: it stays the run's last partial round, incomplete
// and in the model's context like any round a stop or failure cut short.
func TestAttemptStaysWhenNextTryShowsNothing(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{text: "half", streamErr: errReset}, turn{err: stopped(domain.StopChannelFailed)})
		retrying(h)
		h.mustDrive(app.Ended)
		nodes := h.mem.Nodes()
		if len(nodes) != 2 {
			t.Fatalf("nodes = %d, want the message and the attempt", len(nodes))
		}
		if n := nodes[1]; n.Msg.Content != "half" || !n.Meta.Incomplete || n.Meta.Superseded {
			t.Fatalf("last node = %q %+v", n.Msg.Content, n.Meta)
		}
		if n := roundResets(h); n != 0 {
			t.Fatalf("%d round resets", n)
		}
	})
}

// A user stop that lands while the call waits to try again keeps what the
// attempt showed as the stopped round, not as a replaced one.
func TestStopWhileRetryingKeepsTheAttempt(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		ctx, stop := context.WithCancelCause(context.Background())
		defer stop(nil)
		h := newHarness(t, turn{text: "half", streamErr: errReset},
			turn{err: context.Canceled, hook: func() { stop(execdomain.ErrStopped) }})
		retrying(h)
		res, err := h.drive(ctx, false)
		if err != nil || res.Kind != app.Stopped {
			t.Fatalf("drive = %+v, %v; want stopped", res, err)
		}
		nodes := h.mem.Nodes()
		if len(nodes) != 2 {
			t.Fatalf("nodes = %d, want the message and the attempt", len(nodes))
		}
		if n := nodes[1]; n.Msg.Content != "half" || !n.Meta.Incomplete || n.Meta.Superseded {
			t.Fatalf("last node = %q %+v", n.Msg.Content, n.Meta)
		}
	})
}

// The writer fence makes the old tail stable; history and the replacement
// GenStart commit together, and another takeover does not copy it again.
func TestTakeoverPreservesDurableOutputOnce(t *testing.T) {
	t.Parallel()
	matrix.Fresh(t, migrations, func(t *testing.T, fresh func(*testing.T) store.DB) {
		s := newSubject(t, fresh(t))
		f := copen(t, s)
		w := f.w()
		for _, ev := range []runevent.Event{
			runevent.NewReasoningStart("partial"), runevent.NewReasoningMessageContent("partial:reasoning", "thought"),
			runevent.NewTextMessageStart("partial"), runevent.NewTextMessageContent("partial", "half"),
			runevent.NewToolCallStart("c", "read", "partial"), runevent.NewToolCallArgs("c", `{"path":`),
		} {
			w.StreamUpTo = s.Emit(w.Ref, ev)
		}
		if err := s.FlushStream(t.Context(), w); err != nil {
			t.Fatal(err)
		}
		before := f.head()
		f = copen(t, s)
		h, err := s.ReadMessages(t.Context(), s.Branch())
		if err != nil {
			t.Fatal(err)
		}
		n := h.View.Entries[len(h.View.Entries)-1].Entry.(wire.Node)
		if h.View.Head != before+1 || n.ID != "partial" || !n.Superseded || !n.Incomplete || len(h.View.OpenCalls) != 0 {
			t.Fatalf("recovered history: %+v", h.View)
		}
		if len(n.Parts) != 3 || n.Parts[2] != (wire.ToolCall{CallID: "c", Name: "read", Args: `{"path":`}) {
			t.Fatalf("recovered parts: %+v", n.Parts)
		}
		live, ok := s.d.Exec.Live(f.l)
		if !ok {
			t.Fatal("missing new attempt")
		}
		// The new generation's start names the node that kept the output.
		var seen bool
		for _, c := range s.d.Exec.Hub().After(live.Exec(), w.StreamUpTo) {
			seen = seen || c.Kind == execdomain.ChunkGenStart && c.Kept == "partial"
		}
		if !seen {
			t.Fatal("replacement start does not name preserved output")
		}
		copen(t, s)
		if f.head() != before+1 {
			t.Fatal("takeover archived the same output twice")
		}
	})
}

// Takeover recovers keyed image_content events into wire.Image and skips any
// legacy keyless image_content frame instead of rolling back
// OpenStream and losing the round's text or tool calls.
func TestTakeoverRecoversKeyedImageAndSkipsLegacyKeylessImage(t *testing.T) {
	t.Parallel()
	matrix.Fresh(t, migrations, func(t *testing.T, fresh func(*testing.T) store.DB) {
		s := newSubject(t, fresh(t))
		f := copen(t, s)
		w := f.w()
		legacyEv, err := runevent.NewCustom(runevent.ImageContentName, map[string]any{
			"messageId": "partial", "mime_type": "image/png", "url": "legacy-scheme:u/o1/old",
		})
		if err != nil {
			t.Fatal(err)
		}
		keyedEv, err := runevent.NewCustom(runevent.ImageContentName, runevent.ImageContent{
			MessageID: "partial", ShownImage: runevent.ShownImage{MIMEType: "image/png", Key: "u/o1/new"},
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range []runevent.Event{
			runevent.NewReasoningStart("partial"), runevent.NewReasoningMessageContent("partial:reasoning", "thought"),
			runevent.NewTextMessageStart("partial"), runevent.NewTextMessageContent("partial", "half"),
			runevent.NewToolCallStart("c", "read", "partial"), runevent.NewToolCallArgs("c", `{"path":`),
			legacyEv,
			keyedEv,
		} {
			w.StreamUpTo = s.Emit(w.Ref, ev)
		}
		if err := s.FlushStream(t.Context(), w); err != nil {
			t.Fatal(err)
		}

		before := f.head()
		f = copen(t, s)
		h, err := s.ReadMessages(t.Context(), s.Branch())
		if err != nil {
			t.Fatal(err)
		}
		n := h.View.Entries[len(h.View.Entries)-1].Entry.(wire.Node)
		wantParts := wire.Parts{
			wire.Reasoning{Text: "thought"},
			wire.Text{Text: "half"},
			wire.ToolCall{CallID: "c", Name: "read", Args: `{"path":`},
			wire.Image{Key: "u/o1/new", Mime: "image/png"},
		}
		if h.View.Head != before+1 || n.ID != "partial" || !slices.Equal(n.Parts, wantParts) {
			t.Fatalf("recovered node = %+v, want parts %+v", n, wantParts)
		}

		// A round whose only stream event is a legacy keyless image_content
		// succeeds without error and commits no empty node.
		w2 := f.w()
		onlyLegacy, err := runevent.NewCustom(runevent.ImageContentName, map[string]any{
			"messageId": "legacy-only", "mime_type": "image/png", "url": "legacy-scheme:u/o1/only",
		})
		if err != nil {
			t.Fatal(err)
		}
		w2.StreamUpTo = s.Emit(w2.Ref, onlyLegacy)
		if err := s.FlushStream(t.Context(), w2); err != nil {
			t.Fatal(err)
		}
		headBefore := f.head()
		f = copen(t, s)
		if f.head() != headBefore {
			t.Fatalf("head advanced from %d to %d for empty legacy-only image round", headBefore, f.head())
		}
	})
}

// Takeover recovers a model image with its reference and the reply's
// display metadata from the stream into the recovered node.
func TestTakeoverPreservesImageAndMessageDisplay(t *testing.T) {
	t.Parallel()
	matrix.Fresh(t, migrations, func(t *testing.T, fresh func(*testing.T) store.DB) {
		s := newSubject(t, fresh(t))
		f := copen(t, s)
		w := f.w()
		imgEv, err := runevent.NewCustom(runevent.ImageContentName, runevent.ImageContent{
			MessageID: "img-partial",
			ShownImage: runevent.ShownImage{MIMEType: "image/png", Key: "u/o1/out0.png",
				Attach: resourceuri.AttachmentRef{Node: "img-partial", Index: 0}},
		})
		if err != nil {
			t.Fatal(err)
		}
		dispEv, err := runevent.NewCustom(runevent.MessageDisplayName, runevent.MessageDisplay{
			MessageID: "img-partial",
			ImageGen:  []byte(`{"model":"img-a","prompt":"fox","revised_prompt":"arctic fox"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		w.StreamUpTo = s.Emit(w.Ref, imgEv)
		w.StreamUpTo = s.Emit(w.Ref, dispEv)
		if err := s.FlushStream(t.Context(), w); err != nil {
			t.Fatal(err)
		}
		before := f.head()
		copen(t, s)
		h, err := s.ReadMessages(t.Context(), s.Branch())
		if err != nil {
			t.Fatal(err)
		}
		n := h.View.Entries[len(h.View.Entries)-1].Entry.(wire.Node)
		if h.View.Head != before+1 || n.ID != "img-partial" || len(n.Parts) != 1 {
			t.Fatalf("recovered node = %+v", n)
		}
		if img, ok := n.Parts[0].(wire.Image); !ok || img.Key != "u/o1/out0.png" {
			t.Fatalf("recovered image part = %+v", n.Parts[0])
		}
		wantDisplay := `{"image_gen":{"model":"img-a","prompt":"fox","revised_prompt":"arctic fox"}}`
		if string(n.Display) != wantDisplay {
			t.Fatalf("recovered Display = %s, want %s", n.Display, wantDisplay)
		}
	})
}
