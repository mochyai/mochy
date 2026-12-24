package loop_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/toolrt"
)

// When one selected skill is unreadable at a round boundary while another is
// readable, the readable skill still appears on epoch 1 and picks up edits or
// removal (such as disable-model-invocation), while only the unresolved skill
// retains its folded summary.
func TestPartialSkillListingUpdatesReadableSkillsAndKeepsUnresolvedFolded(t *testing.T) {
	t.Parallel()
	listErr := errors.New("skill B unreadable")
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		t.Run("first boundary keeps readable skill when another is unreadable", func(t *testing.T) {
			t.Parallel()
			cat := &fakeLiveCatalog{
				skills:     []wire.SkillSummary{{Name: "alpha", Description: "readable alpha"}},
				unresolved: []string{"beta"},
				listErr:    listErr,
			}
			logs := &lockedLog{}
			h := newHarness(t, turn{text: "done", stop: "stop"})
			h.catalog = cat
			h.log = slog.New(slog.NewTextHandler(logs, nil))
			h.spec = func(s *app.AttemptSpec) { s.Config.Selection.Skills = []string{"alpha", "beta"} }
			h.tool("activate_skill", idem, reply("ok"))
			h.mustDrive(app.Ended)

			r1 := strings.Join(render(h.model.input(0)), "\n")
			if !strings.Contains(r1, "readable alpha") || strings.Contains(r1, "beta") {
				t.Fatalf("epoch 1 must show readable alpha and omit unreadable beta:\n%s", r1)
			}
			if got := logs.String(); !strings.Contains(got, "list skills failed") || !strings.Contains(got, listErr.Error()) {
				t.Fatalf("partial listing failure not logged: %q", got)
			}
		})

		t.Run("later boundary applies edits and disable-model-invocation to readable skill", func(t *testing.T) {
			t.Parallel()
			cat := &fakeLiveCatalog{skills: []wire.SkillSummary{
				{Name: "alpha", Description: "alpha v1"},
				{Name: "beta", Description: "beta v1"},
			}}
			h := newHarness(t,
				turn{calls: []schema.ToolCall{call("c1", "lookup", "{}")}, stop: "tool_calls"},
				turn{text: "run1 done", stop: "stop"},
			)
			h.catalog = cat
			h.log = slog.New(slog.NewTextHandler(io.Discard, nil))
			h.spec = func(s *app.AttemptSpec) { s.Config.Selection.Skills = []string{"alpha", "beta"} }
			h.tool("activate_skill", idem, reply("ok"))
			h.tool("lookup", idem, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
				// beta becomes unreadable while alpha is edited to v2.
				cat.setPartialListErr([]wire.SkillSummary{{Name: "alpha", Description: "alpha v2"}}, []string{"beta"}, listErr)
				return reply("ok")(ctx, inv)
			})
			h.mustDrive(app.Ended)

			r2 := strings.Join(render(h.model.input(1)), "\n")
			if !strings.Contains(r2, "alpha v2") || strings.Contains(r2, "Skills removed") {
				t.Fatalf("round 2 must update readable alpha while keeping unreadable beta:\n%s", r2)
			}

			// Now alpha sets disable-model-invocation (resolved but excluded from
			// resolved summaries) while beta stays unreadable: alpha is removed,
			// beta remains folded.
			cat.setPartialListErr(nil, []string{"beta"}, listErr)
			h.mem.Seed(msg.Node{ID: "u2", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("next")})
			h.model.turns = []turn{{text: "run2 done", stop: "stop"}}
			if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
				t.Fatalf("driveRun r2: %v", err)
			}
			r3 := strings.Join(render(h.model.input(2)), "\n")
			if !strings.Contains(r3, "Skills removed (no longer available): alpha.") {
				t.Fatalf("round 3 must remove disabled readable alpha while keeping unreadable beta:\n%s", r3)
			}
			var lastDelta *wire.ContextDelta
			for _, e := range h.mem.RawEntries() {
				if d, ok := e.Entry.(wire.ContextDeltaEntry); ok {
					cp := d.ContextDelta
					lastDelta = &cp
				}
			}
			if lastDelta == nil || !slices.Equal(lastDelta.SkillsRemoved, []string{"alpha"}) {
				t.Fatalf("last delta SkillsRemoved = %+v, want [alpha]", lastDelta)
			}
		})
	})
}

// Context cancellation during boundary skill listing stops immediately with
// context.Cause(ctx), without logging a skill-store outage or advancing into
// the next model round.
func TestLiveSkillsPropagatesContextCancellation(t *testing.T) {
	t.Parallel()
	cancelCause := errors.New("attempt canceled")
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)

		logs := &lockedLog{}
		cat := &fakeLiveCatalog{
			skills: []wire.SkillSummary{{Name: "alpha", Description: "alpha v1"}},
		}
		h := newHarness(t,
			turn{calls: []schema.ToolCall{call("c1", "lookup", "{}")}, stop: "tool_calls"},
			turn{text: "round 2 must not run", stop: "stop"},
		)
		h.catalog = cat
		h.log = slog.New(slog.NewTextHandler(logs, nil))
		h.spec = func(s *app.AttemptSpec) { s.Config.Selection.Skills = []string{"alpha"} }
		h.tool("activate_skill", idem, reply("ok"))
		h.tool("lookup", idem, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			// Cancel on round 2's ListSkills (ReconcileNoop mid-run boundary with
			// no CloudSpace and no CommitBoundary).
			cat.mu.Lock()
			cat.listErr = context.Canceled
			cat.onList = func(context.Context) { cancel(cancelCause) }
			cat.mu.Unlock()
			return reply("ok")(ctx, inv)
		})

		_, err := h.drive(ctx, false)
		if !errors.Is(err, cancelCause) {
			t.Fatalf("Drive err = %v, want %v", err, cancelCause)
		}
		if got := len(h.model.inputs); got != 1 {
			t.Fatalf("model calls = %d, want 1 (must not invoke round 2 after cancellation)", got)
		}
		if got := logs.String(); strings.Contains(got, "list skills failed") {
			t.Fatalf("canceled context logged skill-store outage: %q", got)
		}
	})
}
