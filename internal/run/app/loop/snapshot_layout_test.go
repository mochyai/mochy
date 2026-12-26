package loop

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
)

// ambientNote closes every context reminder the server writes.
const ambientNote = "This is ambient context — do not narrate it to the user unless they ask or it is directly relevant to their request."

// wireTurn is one message of a request as a protocol sends it: its role
// and its text parts joined by "|".
type wireTurn struct {
	Role string
	Text string
}

// wireLayout is a request as a protocol sends it: the system prompt (nil
// for none) and the conversation, plus whether the first message's last
// block is a cache breakpoint (Anthropic only).
type wireLayout struct {
	System      *string
	Turns       []wireTurn
	FirstCached bool
}

// layoutOf reads the system prompt and the turns out of a request body.
func layoutOf(t *testing.T, f modeldomain.Format, raw []byte) wireLayout {
	t.Helper()
	type part struct {
		Text         string          `json:"text"`
		CacheControl json.RawMessage `json:"cache_control"`
	}
	var req struct {
		System      []part `json:"system"`
		SystemInstr *struct {
			Parts []part `json:"parts"`
		} `json:"systemInstruction"`
		Instructions *string `json:"instructions"`
		Messages     []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Contents []struct {
			Role  string `json:"role"`
			Parts []part `json:"parts"`
		} `json:"contents"`
		Input []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"input"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		t.Fatalf("decode %s request: %v", f, err)
	}
	join := func(ps []part) string {
		texts := make([]string, len(ps))
		for i, p := range ps {
			texts[i] = p.Text
		}
		return strings.Join(texts, "|")
	}
	var l wireLayout
	switch f {
	case modeldomain.FormatAnthropic:
		if len(req.System) > 0 {
			s := join(req.System)
			l.System = &s
		}
		for i, m := range req.Messages {
			var ps []part
			if err := json.Unmarshal(m.Content, &ps); err != nil {
				t.Fatalf("decode anthropic content: %v", err)
			}
			l.Turns = append(l.Turns, wireTurn{m.Role, join(ps)})
			if i == 0 && len(ps) > 0 {
				l.FirstCached = len(ps[len(ps)-1].CacheControl) > 0
			}
		}
	case modeldomain.FormatGoogle:
		if req.SystemInstr != nil {
			s := join(req.SystemInstr.Parts)
			l.System = &s
		}
		for _, c := range req.Contents {
			l.Turns = append(l.Turns, wireTurn{c.Role, join(c.Parts)})
		}
	case modeldomain.FormatOpenAI:
		for _, m := range req.Messages {
			var text string
			if err := json.Unmarshal(m.Content, &text); err != nil {
				t.Fatalf("decode chat content: %v", err)
			}
			if m.Role == "system" && len(l.Turns) == 0 && l.System == nil {
				l.System = &text
				continue
			}
			l.Turns = append(l.Turns, wireTurn{m.Role, text})
		}
	case modeldomain.FormatOpenAIResponses:
		if req.Instructions != nil {
			t.Fatalf("responses sent top-level instructions %q", *req.Instructions)
		}
		for _, m := range req.Input {
			l.Turns = append(l.Turns, wireTurn{m.Role, m.Content})
		}
	}
	return l
}

// sendThrough is the body of the request ad sends for msgs.
func sendThrough(t *testing.T, ad protocolAdapter, msgs []*schema.Message) []byte {
	t.Helper()
	rt := &captureRoundTripper{contentType: ad.contentType, replyBody: ad.reply}
	client, err := (protocol.Models{}).New(context.Background(), ad.format, ad.cfg, rt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Generate(context.Background(), msgs); err != nil {
		t.Fatalf("%s Generate: %v", ad.name, err)
	}
	return rt.captured
}

// Every protocol sends the agent prompt as its system prompt and nothing
// else there; the context snapshot (environment and memory in one
// reminder) is the first user message, ahead of the compaction handoff and
// the conversation. Without a prompt the request has no system prompt at
// all.
func TestSnapshotLeadsTheConversationOnEveryProtocol(t *testing.T) {
	t.Parallel()
	ref := func(seq kernel.Seq) wire.NodeRef { return wire.NodeRef{Branch: "b1", Seq: seq} }
	snapshot := domain.WrapSystemReminder("environment\n\nUser prefers short answers.\n\n" + ambientNote)
	epoch := func(instructions, seg string) wire.ContextEpochEntry {
		return wire.ContextEpochEntry{
			ContextEpoch: wire.ContextEpoch{
				SegmentID: seg, Instructions: instructions, InstructionsHash: wire.InstructionsHash(instructions),
				MemoryFragments: []string{"User prefers short answers."}, Layout: domain.ContextLayout,
			},
			Text: domain.WrapSystemReminder("environment\n\n" + ambientNote),
		}
	}
	u1 := wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "hello"}}}
	a1 := wire.Node{ID: "a1", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "ok"}}}
	u2 := wire.Node{ID: "u2", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "more"}}}
	prompt := "Be concise."
	for _, tc := range []struct {
		name    string
		entries []wire.Entry
		seg     *convdomain.SegmentView
		system  *string
		turns   []wireTurn
	}{
		{
			name:    "agent prompt",
			entries: []wire.Entry{u1, epoch(prompt, ""), a1, u2},
			system:  &prompt,
			turns:   []wireTurn{{"user", snapshot}, {"user", "hello"}, {"assistant", "ok"}, {"user", "more"}},
		},
		{
			name:    "no agent prompt",
			entries: []wire.Entry{u1, epoch("", ""), a1, u2},
			turns:   []wireTurn{{"user", snapshot}, {"user", "hello"}, {"assistant", "ok"}, {"user", "more"}},
		},
		{
			name:    "compacted",
			entries: []wire.Entry{u1, a1, epoch(prompt, "s1"), u2},
			seg:     &convdomain.SegmentView{ID: "s1", UpTo: ref(3), Summary: "earlier work"},
			system:  &prompt,
			turns:   []wireTurn{{"user", snapshot}, {"user", domain.Handoff("earlier work")}, {"user", "more"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &attempt{d: &Driver{registry: wire.NewRegistry()}, snapshots: map[string]wire.ToolSnapshot{},
				calls: map[domain.CallKey]callInfo{}, byWire: map[string]domain.CallKey{}, segment: tc.seg}
			for i, e := range tc.entries {
				if err := a.apply(ref(kernel.Seq(i+2)), int64(i+1), e, nil); err != nil {
					t.Fatal(err)
				}
			}
			plan, err := domain.CompileContext(domain.CompileInput{Entries: a.timeline(), Segment: tc.seg, Snapshots: a.snapshots})
			if err != nil {
				t.Fatal(err)
			}
			msgs, _, err := a.materialize(&plan, false)
			if err != nil {
				t.Fatal(err)
			}
			for _, ad := range protocolAdapters() {
				got := layoutOf(t, ad.format, sendThrough(t, ad, msgs))
				turns := tc.turns
				sys := tc.system
				switch ad.format {
				case modeldomain.FormatGoogle:
					turns = geminiRoles(turns)
				case modeldomain.FormatOpenAIResponses:
					turns = responsesLayoutTurns(sys, turns)
					sys = nil
				}
				want := wireLayout{System: sys, Turns: turns, FirstCached: ad.format == modeldomain.FormatAnthropic}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s request =\n  %s\nwant\n  %s", ad.name, describe(got), describe(want))
				}
			}
		})
	}
}

// responsesLayoutTurns projects leading system instructions and leading
// injection snapshot to role "developer", leaving handoffs and user turns as
// "user".
func responsesLayoutTurns(system *string, turns []wireTurn) []wireTurn {
	out := make([]wireTurn, 0, len(turns)+1)
	if system != nil {
		out = append(out, wireTurn{"developer", *system})
	}
	for i, tr := range turns {
		if i == 0 && tr.Role == "user" {
			tr.Role = "developer"
		}
		out = append(out, tr)
	}
	return out
}

// Harness-authored instructions, initial context snapshot, ContextDeltaEntry,
// and RoleInjection nodes (file notices, todo reminders) project to developer
// on Responses and user elsewhere, while real user turns, untrusted task
// notices, and compaction handoffs stay user across every protocol.
func TestDeveloperProjectionAndTrustBoundaryAcrossProtocols(t *testing.T) {
	t.Parallel()
	ref := func(seq kernel.Seq) wire.NodeRef { return wire.NodeRef{Branch: "b1", Seq: seq} }
	snapshot := domain.WrapSystemReminder("environment\n\nUser prefers short replies.\n\n" + ambientNote)
	deltaText := "<system-reminder>\n[Context update] web month updated\n</system-reminder>"
	fileNoticeText := "<system-reminder>\nNote: main.go changed outside this run\n</system-reminder>"
	taskNoticeText := "<system-reminder kind=\"task_notification\" content=\"data\" trust=\"untrusted\">\ntask output\n</system-reminder>"
	handoffText := domain.Handoff("earlier summary")
	prompt := "Be concise."
	seg := &convdomain.SegmentView{ID: "s1", UpTo: ref(2), Summary: "earlier summary"}

	entries := []wire.Entry{
		wire.Node{ID: "u0", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "old"}}},
		wire.ContextEpochEntry{
			ContextEpoch: wire.ContextEpoch{
				SegmentID: "s1", Instructions: prompt, InstructionsHash: wire.InstructionsHash(prompt),
				MemoryFragments: []string{"User prefers short replies."}, Layout: domain.ContextLayout,
			},
			Text: domain.WrapSystemReminder("environment\n\n" + ambientNote),
		},
		wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "check files"}}},
		wire.Node{ID: "f1", Role: wire.RoleInjection, Parts: wire.Parts{wire.Text{Text: fileNoticeText}}},
		wire.Node{ID: "a1", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "checking"}}},
		wire.ContextDeltaEntry{ContextDelta: wire.ContextDelta{WebMonth: "December 2026"}, Text: deltaText},
		wire.Node{ID: "tn1", Role: wire.RoleUser, Display: json.RawMessage(`{"system_reminder":{"type":"task"}}`), Parts: wire.Parts{wire.Text{Text: taskNoticeText}}},
		wire.Node{ID: "u2", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "summarize"}}},
	}

	a := &attempt{d: &Driver{registry: wire.NewRegistry()}, snapshots: map[string]wire.ToolSnapshot{},
		calls: map[domain.CallKey]callInfo{}, byWire: map[string]domain.CallKey{}, segment: seg}
	for i, e := range entries {
		if err := a.apply(ref(kernel.Seq(i+2)), int64(i+1), e, nil); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := domain.CompileContext(domain.CompileInput{Entries: a.timeline(), Segment: seg, Snapshots: a.snapshots})
	if err != nil {
		t.Fatal(err)
	}
	msgs, _, err := a.materialize(&plan, false)
	if err != nil {
		t.Fatal(err)
	}

	baseTurns := []wireTurn{
		{"user", snapshot},
		{"user", handoffText},
		{"user", "check files"},
		{"user", fileNoticeText},
		{"assistant", "checking"},
		{"user", deltaText},
		{"user", taskNoticeText},
		{"user", "summarize"},
	}
	responsesTurns := []wireTurn{
		{"developer", prompt},
		{"developer", snapshot},
		{"user", handoffText},
		{"user", "check files"},
		{"developer", fileNoticeText},
		{"assistant", "checking"},
		{"developer", deltaText},
		{"user", taskNoticeText},
		{"user", "summarize"},
	}

	for _, ad := range protocolAdapters() {
		got := layoutOf(t, ad.format, sendThrough(t, ad, msgs))
		sys := &prompt
		turns := baseTurns
		switch ad.format {
		case modeldomain.FormatGoogle:
			turns = geminiRoles(baseTurns)
		case modeldomain.FormatOpenAIResponses:
			sys = nil
			turns = responsesTurns
		}
		want := wireLayout{System: sys, Turns: turns, FirstCached: ad.format == modeldomain.FormatAnthropic}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s request =\n  %s\nwant\n  %s", ad.name, describe(got), describe(want))
		}
	}
}

// geminiRoles is turns with the assistant role as Gemini names it.
func geminiRoles(turns []wireTurn) []wireTurn {
	out := make([]wireTurn, len(turns))
	for i, tr := range turns {
		if tr.Role == "assistant" {
			tr.Role = "model"
		}
		out[i] = tr
	}
	return out
}

func describe(l wireLayout) string {
	b, err := json.Marshal(l)
	if err != nil {
		return err.Error()
	}
	return string(b)
}

// A snapshot whose frozen prose is not in the renderer's shell goes out as
// one user message of two text parts, the memory reminder second.
func TestSnapshotInAnotherShellSendsTwoParts(t *testing.T) {
	t.Parallel()
	frozen := "<system-reminder>\nframed another way\n</system-reminder>"
	a := &attempt{d: &Driver{registry: wire.NewRegistry()}, snapshots: map[string]wire.ToolSnapshot{},
		calls: map[domain.CallKey]callInfo{}, byWire: map[string]domain.CallKey{}}
	for i, e := range []wire.Entry{
		wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "hello"}}},
		wire.ContextEpochEntry{ContextEpoch: wire.ContextEpoch{MemoryFragments: []string{"m1"}}, Text: frozen},
	} {
		if err := a.apply(wire.NodeRef{Branch: "b1", Seq: kernel.Seq(i + 2)}, int64(i+1), e, nil); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := domain.CompileContext(domain.CompileInput{Entries: a.timeline(), Snapshots: a.snapshots})
	if err != nil {
		t.Fatal(err)
	}
	msgs, _, err := a.materialize(&plan, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || len(msgs[0].UserInputMultiContent) != 2 {
		t.Fatalf("request = %+v, want the two-part snapshot then the user turn", msgs)
	}
	if got := msgs[0].UserInputMultiContent; got[0].Text != frozen || got[1].Text != domain.WrapSystemReminder("m1\n\n"+ambientNote) {
		t.Fatalf("snapshot parts = %q, %q", got[0].Text, got[1].Text)
	}
}

// statCounter answers Stat with a fixed size and records the keys asked.
type statCounter struct{ keys []string }

func (s *statCounter) Put(context.Context, kernel.OwnerID, string, string, io.Reader) (string, error) {
	return "", errors.New("statCounter stores nothing")
}

func (s *statCounter) Stat(_ context.Context, _ kernel.OwnerID, key string) (filesapp.ObjectMeta, error) {
	s.keys = append(s.keys, key)
	return filesapp.ObjectMeta{Key: key, Size: 64}, nil
}

func (s *statCounter) Refs() *filesapp.RefService { return nil }

// An older epoch node holding an image is the snapshot as stored: its
// image is sized and projected in the same pass as Body's, and the memory
// follows the projected parts.
func TestLegacyImageSnapshotIsProjectedWithBody(t *testing.T) {
	t.Parallel()
	stats := &statCounter{}
	epoch := wire.Node{ID: "e1", Role: wire.RoleInjection,
		Parts:        wire.Parts{wire.Text{Text: "env"}, wire.Image{Key: "k-snap", Mime: "image/png"}},
		ContextEpoch: &wire.ContextEpoch{MemoryFragments: []string{"m1"}, Layout: domain.ContextLayout}}
	user := wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "look"}, wire.Image{Key: "k-body", Mime: "image/png"}}}
	newAttempt := func(caps modeldomain.Capabilities) *attempt {
		a := &attempt{d: &Driver{registry: wire.NewRegistry(), log: slog.Default(), p: Ports{Attachments: stats}},
			snapshots: map[string]wire.ToolSnapshot{}, imageSizes: map[string]int64{},
			calls: map[domain.CallKey]callInfo{}, byWire: map[string]domain.CallKey{}}
		a.spec.Config.Caps = caps
		for i, e := range []wire.Entry{user, epoch} {
			if err := a.apply(wire.NodeRef{Branch: "b1", Seq: kernel.Seq(i + 2)}, int64(i+1), e, nil); err != nil {
				t.Fatal(err)
			}
		}
		return a
	}

	vision := newAttempt(modeldomain.Capabilities{})
	plan, err := domain.CompileContext(domain.CompileInput{Entries: vision.timeline(), Snapshots: vision.snapshots})
	if err != nil {
		t.Fatal(err)
	}
	vision.warmImageSizes(context.Background(), &plan)
	if !slices.Equal(stats.keys, []string{"k-snap", "k-body"}) {
		t.Fatalf("sized keys = %v, want the snapshot's then Body's", stats.keys)
	}

	textOnly := newAttempt(modeldomain.Capabilities{Modalities: modeldomain.Modalities{In: []modeldomain.Modality{modeldomain.ModalityText}}})
	msgs, _, err := textOnly.materialize(&plan, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("request = %d messages, want the snapshot and the user turn", len(msgs))
	}
	parts := msgs[0].UserInputMultiContent
	if len(parts) != 3 || parts[0].Text != "env" || parts[2].Text != domain.WrapSystemReminder("m1\n\n"+ambientNote) {
		t.Fatalf("snapshot parts = %+v, want env, the image note, then the memory", parts)
	}
	if parts[1].Type != schema.ChatMessagePartTypeText || !strings.Contains(parts[1].Text, "attachment:/e1/0") {
		t.Fatalf("snapshot image not folded to a note naming it: %+v", parts[1])
	}
}
