package loop_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/blob"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/llm"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

// When turn 1 fails with FailureImageUndeliverable (e.g. a > 32 MiB or missing
// image), turn 2 on the same branch automatically omits that now-historical
// image via warmImageSizes + Step A so the branch is never locked.
func TestTurn1ImageUndeliverableDoesNotLockTurn2(t *testing.T) {
	t.Parallel()
	imgErr := &modelapp.CallError{
		Class: modeldomain.FailBadRequest,
		Kind:  runevent.FailureImageUndeliverable,
		Err:   &modelapp.ImageUndeliverable{Index: 1, Reason: modelapp.ImageReasonNotFound},
	}

	// Turn 1: current turn carries a missing blob; model returns FailureImageUndeliverable.
	h1 := newMemHarness(t, turn{err: imgErr})
	badPart := llm.MessageInputPart{Type: llm.ChatMessagePartTypeImageURL, Image: &llm.MessageInputImage{
		MessagePartCommon: llm.MessagePartCommon{MIMEType: "image/png"},
	}}
	msg.SetInputBlobKey(&badPart, "u/o1/deleted.png")
	h1.mem.Seed(msg.Node{
		ID:   "u1",
		Meta: msg.NodeMeta{Kind: wire.RoleUser, Origin: wire.Origin{Run: "r1"}},
		Msg: &llm.Message{Role: llm.User, UserInputMultiContent: []llm.MessageInputPart{
			{Type: llm.ChatMessagePartTypeText, Text: "see this"}, badPart,
		}},
	})
	h1.spec = func(s *app.AttemptSpec) {
		s.Run = "r1"
		s.Config.Mode = "chat"
		s.Config.Caps = modeldomain.Capabilities{Modalities: modeldomain.Modalities{
			In: []modeldomain.Modality{modeldomain.ModalityText, modeldomain.ModalityImage}, Out: []modeldomain.Modality{modeldomain.ModalityText}}}
	}
	res1 := h1.mustDrive(app.Ended)
	if res1.Outcome.Kind != domain.OutcomeFailed || res1.Outcome.Failure != runevent.FailureImageUndeliverable {
		t.Fatalf("turn 1 outcome = %+v, want Failed/image_undeliverable", res1.Outcome)
	}
	if !strings.Contains(res1.Outcome.Reason, "缺失") || strings.Contains(res1.Outcome.Reason, "服务端内部错误") {
		t.Fatalf("turn 1 reason = %q, want clear Chinese missing-image notice", res1.Outcome.Reason)
	}

	// Turn 2 on the same history: warmImageSizes records u/o1/deleted.png as
	// missing, so the projection omits it from u1 and turn 2 succeeds, also
	// on a route that could send it as a link (signing a missing object
	// fails, or yields a link the upstream cannot fetch) and in Agent mode.
	for _, c := range []struct {
		name    string
		links   bool
		agent   bool
		statErr error
	}{
		{"chat, must inline", false, false, filesdomain.ErrNotFound},
		{"chat, takes links", true, false, filesdomain.ErrNotFound},
		{"agent, must inline", false, true, filesdomain.ErrNotFound},
		{"agent, takes links", true, true, filesdomain.ErrNotFound},
		{"committed attachment lost its blob", true, false, blob.ErrNotFound},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h2 := newMemHarness(t, turn{text: "recovered", stop: "stop"})
			h2.linksImages = c.links
			if c.agent {
				h2.tool(toolsdomain.ToolRead, safeRead, reply("unused"))
			}
			h2.mem.Seed(
				msg.Node{
					ID:   "u1",
					Meta: msg.NodeMeta{Kind: wire.RoleUser, Origin: wire.Origin{Run: "r1"}},
					Msg: &llm.Message{Role: llm.User, UserInputMultiContent: []llm.MessageInputPart{
						{Type: llm.ChatMessagePartTypeText, Text: "see this"}, badPart,
					}},
				},
				msg.Node{
					ID:   "u2",
					Meta: msg.NodeMeta{Kind: wire.RoleUser, Origin: wire.Origin{Run: "r2"}},
					Msg:  llm.UserMessage("continue without the broken image"),
				},
			)
			h2.spec = func(s *app.AttemptSpec) {
				s.Run = "r2"
				s.Config.Mode = "chat"
				s.Config.Caps = modeldomain.Capabilities{Modalities: modeldomain.Modalities{
					In: []modeldomain.Modality{modeldomain.ModalityText, modeldomain.ModalityImage}, Out: []modeldomain.Modality{modeldomain.ModalityText}}}
			}
			h2.ports = func(p *app.Ports) {
				p.Attachments = &failingAttachments{base: h2.mem, statErr: map[string]error{"u/o1/deleted.png": c.statErr}}
			}
			res2 := h2.mustDrive(app.Ended)
			if res2.Outcome.Kind != domain.OutcomeDone {
				t.Fatalf("turn 2 outcome = %+v, want OutcomeDone", res2.Outcome)
			}
			var histUser *llm.Message
			for _, m := range h2.model.input(0) {
				if m.Role == llm.User && strings.Contains(m.Content, "see this") {
					histUser = m
					break
				}
			}
			if histUser == nil {
				t.Fatalf("historical user message not found in model input: %+v", h2.model.input(0))
			}
			if len(histUser.UserInputMultiContent) != 0 || !strings.Contains(histUser.Content, "no longer available") {
				t.Fatalf("turn 2 historical user msg = %+v, want missing image omitted cleanly", histUser)
			}
		})
	}
}

func TestHistoryImageStatRecoversNextRound(t *testing.T) {
	t.Parallel()
	const key = "u/o1/history.png"
	store := &failingAttachments{
		statErr: map[string]error{key: errors.New("temporary storage failure")},
		sizes:   map[string]int64{key: 1024},
	}
	h := newMemHarness(t,
		turn{calls: []llm.ToolCall{call("c1", "probe", "{}")}, stop: "tool_calls", hook: func() {
			if got := store.stats.Load(); got != 1 {
				t.Errorf("first round Stat calls = %d, want 1", got)
			}
			delete(store.statErr, key)
		}},
		turn{text: "done", stop: "stop"},
	)
	h.tool("probe", safeRead, reply("ok"))
	h.ports = func(p *app.Ports) { p.Attachments = store }
	image := llm.MessageInputPart{Type: llm.ChatMessagePartTypeImageURL, Image: &llm.MessageInputImage{
		MessagePartCommon: llm.MessagePartCommon{MIMEType: "image/png"},
	}}
	msg.SetInputBlobKey(&image, key)
	h.mem.Seed(
		msg.Node{ID: "old", Meta: msg.NodeMeta{Kind: wire.RoleUser, Origin: wire.Origin{Run: "previous"}},
			Msg: &llm.Message{Role: llm.User, UserInputMultiContent: []llm.MessageInputPart{image}}},
		msg.Node{ID: "now", Meta: msg.NodeMeta{Kind: wire.RoleUser, Origin: wire.Origin{Run: "r1"}},
			Msg: llm.UserMessage("describe the earlier image")},
	)
	if res := h.mustDrive(app.Ended); res.Outcome.Kind != domain.OutcomeDone {
		t.Fatalf("outcome = %+v", res.Outcome)
	}
	if got := store.stats.Load(); got != 2 {
		t.Fatalf("Stat calls = %d, want one in each round", got)
	}
	for round := range 2 {
		found := false
		for _, m := range h.model.input(round) {
			for _, part := range m.UserInputMultiContent {
				if k, ok := msg.InputBlobKey(part); ok && k == key && part.Image != nil {
					found = true
				}
			}
		}
		if !found {
			t.Fatalf("round %d lost the historical image", round+1)
		}
	}
}

// ProjectAgentLazyRead runs warmImageSizes, omits > 32 MiB historical images on
// inline-only channels without emitting Read(...) or "10 MiB", and marks
// quoted references to > 32 MiB originals as unreadable without Read(...).
func TestAgentLazyReadOversizedHistoryAndQuotedRef(t *testing.T) {
	t.Parallel()
	entries := []wire.PathEntry{
		{Entry: wire.Node{
			ID: "u_old", Role: wire.RoleUser, Origin: wire.Origin{Run: "r1"},
			Parts: wire.Parts{
				wire.Text{Text: "huge upload"},
				wire.Image{Key: "u/o1/huge.png", Mime: "image/png"},
			},
		}},
		{Entry: wire.Node{
			ID: "u_quote", Role: wire.RoleUser, Origin: wire.Origin{Run: "r2"},
			Parts: wire.Parts{
				wire.Text{Text: "check quote"},
				wire.Image{Key: "u/o1/huge.png", Mime: "image/png", QuotedRef: resourceuri.AttachmentRef{Node: "u_old", Index: 0}},
				wire.Image{Key: "u/o1/ok.png", Mime: "image/png", QuotedRef: resourceuri.AttachmentRef{Node: "u_ok", Index: 0}},
			},
		}},
	}
	body := []domain.Shown{{Kind: domain.ShowNode, Index: 0}, {Kind: domain.ShowNode, Index: 1}}
	sizes := map[string]int64{"u/o1/huge.png": filesdomain.MaxFitSourceBytes + 1, "u/o1/ok.png": 100 << 10}

	// Normal Agent Lazy Read: historical huge image omitted, quoted huge image has no Read(),
	// quoted <= 32 MiB image keeps Read() hint.
	res := domain.ProjectContextImages(domain.ImageProjectionInput{
		Mode:       domain.ProjectAgentLazyRead,
		CurrentRun: "r2",
		Entries:    entries,
		Body:       body,
		ImageSizes: sizes,
	})
	if res.OversizedCount != 1 {
		t.Fatalf("OversizedCount = %d, want 1", res.OversizedCount)
	}
	oldText := res.Entries[0].Node.Parts[0].(wire.Text).Text
	if !strings.Contains(oldText, "exceeds 32 MiB") || strings.Contains(oldText, "10 MiB") || strings.Contains(oldText, "Read(") {
		t.Fatalf("historical oversized note = %q", oldText)
	}
	quoteText := res.Entries[1].Node.Parts[0].(wire.Text).Text
	if !strings.Contains(quoteText, "exceeds 32 MiB size limit and cannot be read") {
		t.Fatalf("quoted huge note missing unreadable wording: %q", quoteText)
	}
	if strings.Contains(quoteText, `Read("attachment:/u_old/0")`) {
		t.Fatalf("quoted huge image emitted dead Read() hint: %q", quoteText)
	}
	if !strings.Contains(quoteText, `Read("attachment:/u_ok/0")`) {
		t.Fatalf("quoted readable image missing Read() hint: %q", quoteText)
	}

	// Compaction mode (DisableReadHint=true): suppresses Read() hint even on readable quoted images.
	compactRes := domain.ProjectContextImages(domain.ImageProjectionInput{
		Mode:            domain.ProjectAgentLazyRead,
		CurrentRun:      "r2",
		DisableReadHint: true,
		Entries:         entries,
		Body:            body,
		ImageSizes:      sizes,
	})
	compactQuoteText := compactRes.Entries[1].Node.Parts[0].(wire.Text).Text
	if strings.Contains(compactQuoteText, "Read(") {
		t.Fatalf("compaction projection must suppress Read() hint: %q", compactQuoteText)
	}

	// LinksImages=true preserves the historical > 32 MiB user image untouched in Agent mode.
	linked := domain.ImageProjectionInput{
		Mode:        domain.ProjectAgentLazyRead,
		CurrentRun:  "r2",
		LinksImages: true,
		Entries:     entries,
		Body:        body,
		ImageSizes:  sizes,
	}
	linkedRes := domain.ProjectContextImages(linked)
	if linkedRes.OversizedCount != 0 {
		t.Fatalf("linked Agent OversizedCount = %d, want 0", linkedRes.OversizedCount)
	}
	hasImage := false
	for _, p := range linkedRes.Entries[0].Node.Parts {
		if _, ok := p.(wire.Image); ok {
			hasImage = true
		}
	}
	if !hasImage {
		t.Fatal("linked Agent mode dropped historical user image despite LinksImages=true")
	}

	// A private legacy image has no link even on this route.
	linked.InlineOnlyImages = map[string]bool{"u/o1/huge.png": true}
	legacy := domain.ProjectContextImages(linked)
	if legacy.OversizedCount != 1 || !strings.Contains(legacy.Entries[0].Node.Parts[0].(wire.Text).Text, "exceeds 32 MiB") {
		t.Fatalf("private legacy image did not degrade: %+v", legacy)
	}

	// Missing quoted image in Agent mode degrades to unavailable note without Read()
	// and does NOT increment OversizedCount.
	missingQuoteEntries := []wire.PathEntry{{Entry: wire.Node{
		ID: "u_miss_quote", Role: wire.RoleUser, Origin: wire.Origin{Run: "r3"},
		Parts: wire.Parts{
			wire.Text{Text: "look at deleted quote"},
			wire.Image{Key: "u/o1/gone.png", Mime: "image/png", QuotedRef: resourceuri.AttachmentRef{Node: "u_gone", Index: 0}},
		},
	}}}
	missingQuoteRes := domain.ProjectContextImages(domain.ImageProjectionInput{
		Mode:          domain.ProjectAgentLazyRead,
		CurrentRun:    "r3",
		Entries:       missingQuoteEntries,
		Body:          []domain.Shown{{Kind: domain.ShowNode, Index: 0}},
		MissingImages: map[string]bool{"u/o1/gone.png": true},
	})
	if missingQuoteRes.OversizedCount != 0 {
		t.Fatalf("missing quoted OversizedCount = %d, want 0", missingQuoteRes.OversizedCount)
	}
	mqText := missingQuoteRes.Entries[0].Node.Parts[0].(wire.Text).Text
	if !strings.Contains(mqText, "no longer available") || strings.Contains(mqText, "Read(") {
		t.Fatalf("missing quoted note = %q", mqText)
	}
	_ = toolsdomain.ToolRead
}
