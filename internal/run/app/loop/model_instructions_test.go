package loop_test

import (
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
)

// TestModelInstructionsEmittedAsDeveloperAfterSystem verifies that per-model
// supplemental instructions are emitted as a RoleDeveloper message immediately
// after the system prompt, without being mixed into persisted ContextEpoch
// instructions, and are omitted on pure-image runs.
func TestModelInstructionsEmittedAsDeveloperAfterSystem(t *testing.T) {
	t.Parallel()

	t.Run("text_run", func(t *testing.T) {
		t.Parallel()
		harnesses(t, func(t *testing.T, newHarness harnessFactory) {
			h := newHarness(t, turn{text: "done", stop: "stop"})
			h.system = "AGENT_SYSTEM"
			h.spec = func(s *app.AttemptSpec) {
				s.Config.ModelInstructions = "MODEL_SUPPLEMENT"
			}
			h.mem.Seed(msg.Node{
				ID:   "u1",
				Meta: msg.NodeMeta{Kind: wire.RoleUser, Origin: wire.Origin{Run: "r1"}},
				Msg:  schema.UserMessage("hello"),
			})

			res := h.mustDrive(app.Ended)
			if res.Outcome.Kind != domain.OutcomeDone {
				t.Fatalf("outcome = %+v, want done", res.Outcome)
			}
			if h.model.calls() != 1 {
				t.Fatalf("model calls = %d, want 1", h.model.calls())
			}
			req := h.model.input(0)
			if len(req) < 2 {
				t.Fatalf("request too short: %v", short(req))
			}
			if req[0].Role != schema.System || req[0].Content != "AGENT_SYSTEM" {
				t.Fatalf("req[0] = (%q, %q), want (system, AGENT_SYSTEM)", req[0].Role, req[0].Content)
			}
			if req[1].Role != msg.RoleDeveloper || req[1].Content != "MODEL_SUPPLEMENT" {
				t.Fatalf("req[1] = (%q, %q), want (developer, MODEL_SUPPLEMENT)", req[1].Role, req[1].Content)
			}

			// Verify ContextEpoch persisted instructions do NOT mix in MODEL_SUPPLEMENT,
			// while ContextEpoch.ModelInstructions freezes it for the epoch header.
			hist, err := h.mem.d.Stores.Conversation.ReadMessages(t.Context(), "b1")
			if err != nil {
				t.Fatal(err)
			}
			var sawEpoch bool
			for _, pe := range hist.View.Entries {
				if ep, ok := wire.ContextEpochOf(pe.Entry); ok {
					sawEpoch = true
					if strings.Contains(ep.Instructions, "MODEL_SUPPLEMENT") {
						t.Fatalf("ModelInstructions leaked into persisted ContextEpoch.Instructions: %q", ep.Instructions)
					}
					if ep.ModelInstructions != "MODEL_SUPPLEMENT" {
						t.Fatalf("ContextEpoch.ModelInstructions = %q, want MODEL_SUPPLEMENT", ep.ModelInstructions)
					}
				}
			}
			if !sawEpoch {
				t.Fatal("no ContextEpoch persisted")
			}
		})
	})

	t.Run("mid_conversation_change_appends_tail_delta_and_keeps_header_frozen", func(t *testing.T) {
		t.Parallel()
		harnesses(t, func(t *testing.T, newHarness harnessFactory) {
			m := &windowModel{window: 1_000_000}
			h := newHarness(t)
			h.system = "AGENT_SYSTEM"
			var purposes []string
			windowed(h, m, nil, &purposes)

			modelInstr := "MODEL_A"
			h.spec = func(s *app.AttemptSpec) {
				s.Config.ModelInstructions = modelInstr
			}

			// Turn 1: opens Epoch with MODEL_A at req[1].
			h.mem.AddInput("turn 1", 1)
			if _, err := h.driveRun(t.Context(), "r1", false); err != nil {
				t.Fatal(err)
			}
			req1 := lastRequest(t, m)
			if len(req1) < 2 || req1[0].Role != schema.System || req1[1].Role != msg.RoleDeveloper || req1[1].Content != "MODEL_A" {
				t.Fatalf("turn 1 header = %v, want [system, developer(MODEL_A)]", short(req1))
			}

			// Turn 2: unchanged MODEL_A -> 0 deltas, identical header.
			userTurn(h, "u2", "turn 2")
			if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
				t.Fatal(err)
			}
			var deltasBefore int
			for _, e := range h.mem.RawEntries() {
				if _, ok := wire.ContextDeltaOf(e.Entry); ok {
					deltasBefore++
				}
			}
			if deltasBefore != 0 {
				t.Fatalf("unchanged ModelInstructions emitted %d deltas, want 0", deltasBefore)
			}

			// Turn 3: change to MODEL_B -> header stays MODEL_A, tail delta announces MODEL_B.
			modelInstr = "MODEL_B"
			userTurn(h, "u3", "turn 3")
			if _, err := h.driveRun(t.Context(), "r3", false); err != nil {
				t.Fatal(err)
			}
			req3 := lastRequest(t, m)
			if req3[1].Role != msg.RoleDeveloper || req3[1].Content != "MODEL_A" {
				t.Fatalf("turn 3 mutated header req[1] = (%q, %q), want frozen MODEL_A", req3[1].Role, req3[1].Content)
			}
			var sawTailDelta bool
			for _, item := range req3[2:] {
				if item.Role == msg.RoleDeveloper && strings.Contains(item.Content, "<model_instructions>\nMODEL_B\n</model_instructions>") {
					sawTailDelta = true
				}
			}
			if !sawTailDelta {
				t.Fatalf("turn 3 missing tail developer delta for MODEL_B: %v", short(req3))
			}

			// Turn 4: clear to "" -> header still MODEL_A, tail delta retracts.
			modelInstr = ""
			userTurn(h, "u4", "turn 4")
			if _, err := h.driveRun(t.Context(), "r4", false); err != nil {
				t.Fatal(err)
			}
			req4 := lastRequest(t, m)
			if req4[1].Role != msg.RoleDeveloper || req4[1].Content != "MODEL_A" {
				t.Fatalf("turn 4 mutated header req[1] = (%q, %q), want frozen MODEL_A", req4[1].Role, req4[1].Content)
			}
			var sawRetract bool
			for _, item := range req4[2:] {
				if item.Role == msg.RoleDeveloper && strings.Contains(item.Content, "no longer apply") {
					sawRetract = true
				}
			}
			if !sawRetract {
				t.Fatalf("turn 4 missing retraction delta: %v", short(req4))
			}
		})
	})

	t.Run("pure_image_run_omits_model_instructions", func(t *testing.T) {
		t.Parallel()
		harnesses(t, func(t *testing.T, newHarness harnessFactory) {
			h := newHarness(t, turn{text: "image ok", stop: "stop"})
			h.system = "AGENT_SYSTEM"
			h.spec = func(s *app.AttemptSpec) {
				s.Config.ModelInstructions = "MODEL_SUPPLEMENT"
				s.Config.Caps = modeldomain.Capabilities{
					Modalities: modeldomain.Modalities{
						In:  []modeldomain.Modality{modeldomain.ModalityText},
						Out: []modeldomain.Modality{modeldomain.ModalityImage},
					},
				}
			}
			h.mem.Seed(msg.Node{
				ID:   "u1",
				Meta: msg.NodeMeta{Kind: wire.RoleUser, Origin: wire.Origin{Run: "r1"}},
				Msg:  schema.UserMessage("draw a cat"),
			})

			res := h.mustDrive(app.Ended)
			if res.Outcome.Kind != domain.OutcomeDone {
				t.Fatalf("outcome = %+v, want done", res.Outcome)
			}
			if h.model.calls() != 1 {
				t.Fatalf("model calls = %d, want 1", h.model.calls())
			}
			for i, item := range h.model.input(0) {
				if item.Role == schema.System || item.Role == msg.RoleDeveloper || strings.Contains(item.Content, "MODEL_SUPPLEMENT") {
					t.Fatalf("pure-image req[%d] unexpectedly emitted system/developer message: role=%q content=%q", i, item.Role, item.Content)
				}
			}
		})
	})
}
