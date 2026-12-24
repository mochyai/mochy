package loop_test

import (
	"encoding/json"
	"testing"

	"github.com/mochyai/mochy/internal/msg/wire"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
)

// Ports the "hidden reminder ignored" row of TestLastUserMessageID: a
// delivered notice is a user-role node, but a regeneration with no anchor
// forks at the last user turn before it, not at the notice.
func TestRegenerateSkipsTrailingNotice(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w := answered(t, d, "1")
		notice := wire.Node{ID: "n1", Role: wire.RoleUser, Origin: wire.Origin{Run: w.Ref.Run},
			Display: json.RawMessage(`{"system_reminder":true,"source":"background_task:x1","status":"completed"}`),
			Parts:   wire.Parts{wire.Text{Text: "task done"}}}
		got, err := writes(d).ClaimInputs(ctx, w, loopdomain.ClaimPlan{}, []wire.Node{notice}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Entries) != 1 {
			t.Fatalf("claimed entries = %d, want 1", len(got.Entries))
		}
		if persisted, ok := got.Entries[0].Entry.(wire.Node); !ok || !persisted.ContinuesRun {
			t.Fatalf("persisted notice = %+v, want wire.Node with ContinuesRun=true", got.Entries[0].Entry)
		}
		if got := branchRender(t, d, w.Branch); !equal(got, []string{"user:hi 1", "assistant:ok a1", "user:task done"}) {
			t.Fatalf("source branch %v", got)
		}
		p := regen(t, "g", w, rundomain.Regenerate(w.Branch, "", 0))
		if _, err := d.Admit(ctx, p); err != nil {
			t.Fatal(err)
		}
		if got := branchRender(t, d, p.Branch); !equal(got, []string{"user:hi 1"}) {
			t.Fatalf("regenerated input %v, want it to end at the user turn", got)
		}
	})
}
