package wiretest

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// A foreground batch resumes the model only when all children settle. A
// completed child survives the intermediate repark; a stopped sibling is
// delivered once alongside it on the final resume.
func TestForegroundChildrenJoinAfterOneCompletesAndOneStops(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		a, b := fakeoai.NewGate(), fakeoai.NewGate()
		calls := agentCall("child-a", map[string]any{"description": "A", "prompt": "inspect A"})
		calls.ToolCalls = append(calls.ToolCalls, agentCall("child-b", map[string]any{"description": "B", "prompt": "inspect B"}).ToolCalls...)
		up := fakeoai.New(t, calls, heldBefore(fakeoai.Text("child completed"), a), heldBefore(fakeoai.Text("must be stopped"), b), fakeoai.Text("parent joined"))
		p := subagentProc(t, db, up)
		adm, st := p.startRun("", agentChat("two-children", "join both"))
		stream := st.frames()
		awaitFrame(t, stream, "run start", func(f frame) bool { return f.typ() == "RUN_STARTED" })
		branch := adm.Branch
		reached(t, a)
		reached(t, b)
		parkedAttempt := func() int {
			t.Helper()
			var seq int
			if err := db.Read(t.Context(), func(_ context.Context, s store.Snapshot) error {
				return query.Of(s).QueryRow(`SELECT COALESCE(MAX(seq),0) FROM work_items WHERE kind = 'run.attempt' AND fence_key = ? AND state IN (1, 3)`, "branch:"+branch).Scan(&seq)
			}); err != nil {
				t.Fatal(err)
			}
			return seq
		}
		testkit.Eventually(t, "parent parked for both children", 10*time.Second, func() bool { return parkedAttempt() > 0 })
		before := parkedAttempt()
		a.Release()
		testkit.Eventually(t, "parent reparks after the first settlement", 10*time.Second, func() bool { return parkedAttempt() > before })
		if n := len(up.Requests()); n != 3 {
			t.Fatalf("model calls after one child = %d, want parent and two children", n)
		}
		var pending string
		if err := db.Read(t.Context(), func(_ context.Context, s store.Snapshot) error {
			return query.Of(s).QueryRow(`SELECT e.id FROM execution_executions e JOIN execution_runs r ON r.id = e.id WHERE e.kind = 'run' AND e.parent IS NOT NULL AND e.state = 'live'`).Scan(&pending)
		}); err != nil {
			t.Fatal(err)
		}
		p.call(http.MethodPost, "/api/executions/"+pending+"/cancel", nil, http.StatusOK, nil)
		ended := awaitFrame(t, stream, "parent completion", func(f frame) bool { return f.typ() == "RUN_FINISHED" })
		counts := map[string]int{}
		for _, f := range ended {
			if f.typ() == "TOOL_CALL_RESULT" {
				id, _ := f.ev["toolCallId"].(string)
				counts[id]++
			}
		}
		for _, id := range []string{"child-a", "child-b"} {
			if counts[id] != 1 {
				t.Errorf("%s results = %d, want one", id, counts[id])
			}
		}
		requests := upRequests(t, up)
		if len(requests) != 4 {
			t.Fatalf("model calls = %d, want one parent continuation", len(requests))
		}
		if !requests[3].has("child completed") || !requests[3].has("status: cancelled") {
			t.Fatalf("parent missed a settlement: %+v", requests[3].Messages)
		}
	})
}
