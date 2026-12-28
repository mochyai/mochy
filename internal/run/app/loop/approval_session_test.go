package loop_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/llm"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
)

// noted is a plain tool: it needs no environment and never asks.
var noted = tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No}

// conclude settles the one card the user sees with o, the way the timeout
// job and a send-now do.
func (h approvals) conclude(o inboxdomain.Outcome) {
	h.t.Helper()
	qs := h.cards()
	if len(qs) != 1 {
		h.t.Fatalf("%d cards, want one", len(qs))
	}
	h.mem.tx(func(ctx context.Context, _ store.Tx, l *actapp.Listing) error {
		_, err := inboxapp.ConcludeIn(ctx, h.mem.d.Exec, l, qs[0].ID(), qs[0].RootBranch(), o)
		return err
	})
}

// cardFor fails unless the one card the user sees is for machine.
func (h approvals) cardFor(machine string) {
	h.t.Helper()
	if qs := h.cards(); len(qs) != 1 || qs[0].Subject() != machine {
		h.t.Fatalf("cards %v, want one for %s", qs, machine)
	}
}

// resultOf is the one result every call of ids committed, the same for all.
func (h approvals) resultOf(ids ...string) string {
	h.t.Helper()
	got := h.toolResults()
	if len(got[ids[0]]) != 1 {
		h.t.Fatalf("call %s has results %v, want one", ids[0], got[ids[0]])
	}
	for _, id := range ids[1:] {
		if !slices.Equal(got[id], got[ids[0]]) {
			h.t.Fatalf("calls %s and %s have results %v and %v, want the same one", ids[0], id, got[ids[0]], got[id])
		}
	}
	return got[ids[0]][0]
}

// A session over two machines in one round: calls c0 and c3 need machine
// m1, c1 and c4 need m2, c2 needs neither. The user is asked one machine at
// a time in call order; the plain call never waits for either card; m1 is
// denied, which refuses both of its calls with one text; m2's card then ends
// three ways (nobody answers, a new message supersedes it, the user stops),
// and each of its calls has exactly one result either way.
func TestMultiMachineApprovalSession(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		// deniedOnM1 runs the round until m2's card is the one pending.
		deniedOnM1 := func(t *testing.T) approvals {
			h := withApprovals(newHarness(t, turn{calls: []llm.ToolCall{
				call("c0", "use", `{"machine":"m1"}`), call("c1", "use", `{"machine":"m2"}`), call("c2", "note", "{}"),
				call("c3", "use", `{"machine":"m1"}`), call("c4", "use", `{"machine":"m2"}`)}, stop: "tool_calls"}))
			h.tool("use", switcher, switching(h))
			h.tool("note", noted, reply("noted"))
			h.mustDrive(app.Parked)
			if got := h.toolResults(); len(got) != 1 || !slices.Equal(got["c2"], []string{"noted"}) {
				t.Fatalf("results %v, want the plain call's alone while m1's card is pending", got)
			}
			h.cardFor("m1")
			h.answer(false)
			h.mustDrive(app.Parked)
			if text := h.resultOf("c0", "c3"); !strings.Contains(text, "declined") {
				t.Fatalf("m1's calls read %q, want the refusal", text)
			}
			if got := h.toolResults(); len(got["c1"])+len(got["c4"]) != 0 {
				t.Fatalf("results %v, want m2's calls open until its card ends", got)
			}
			h.cardFor("m2")
			if n := h.model.calls(); n != 1 {
				t.Fatalf("model called %d times while calls were open, want 1", n)
			}
			return h
		}
		finish := func(t *testing.T, h approvals, modelCalls int) {
			t.Helper()
			if n := h.model.calls(); n != modelCalls {
				t.Fatalf("model called %d times, want %d", n, modelCalls)
			}
			if n := len(h.cards()); n != 0 {
				t.Fatalf("%d cards left after the run", n)
			}
			if n := h.execCount("note"); n != 1 {
				t.Fatalf("the plain call ran %d times, want once", n)
			}
			if got := h.toolResults(); !slices.Equal(got["c2"], []string{"noted"}) {
				t.Fatalf("results %v, want the plain call's result once", got)
			}
		}

		t.Run("m2 times out", func(t *testing.T) {
			h := deniedOnM1(t)
			h.conclude(inboxdomain.TimedOut())
			h.model.turns = []turn{{text: "done", stop: "stop"}}
			h.mustDrive(app.Ended)
			if text := h.resultOf("c1", "c4"); !strings.Contains(text, "did not answer") {
				t.Fatalf("m2's calls read %q, want the unanswered text", text)
			}
			finish(t, h, 2)
		})

		// The conclusion a send-now writes over the questions of its branch;
		// the message itself is not queued here. A superseded mount approval
		// reads as declined, as it did in the old system.
		t.Run("m2 superseded", func(t *testing.T) {
			h := deniedOnM1(t)
			h.conclude(inboxdomain.Superseded(""))
			h.model.turns = []turn{{text: "done", stop: "stop"}}
			h.mustDrive(app.Ended)
			if text := h.resultOf("c1", "c4"); !strings.Contains(text, "declined") {
				t.Fatalf("m2's calls read %q, want the refusal", text)
			}
			finish(t, h, 2)
		})

		t.Run("stopped with m2's card pending", func(t *testing.T) {
			h := deniedOnM1(t)
			res, err := h.drive(t.Context(), true)
			if err != nil || res.Kind != app.Stopped {
				t.Fatalf("drive = %+v, %v", res, err)
			}
			if text := h.resultOf("c1", "c4"); text != domain.TextQuestionStopped {
				t.Fatalf("m2's calls read %q, want %q", text, domain.TextQuestionStopped)
			}
			finish(t, h, 1)
		})
	})
}
