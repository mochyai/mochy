package wiretest

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// The rest of a sub-agent's life through the Agent tool and the native routes,
// each reply read by the run it was written for (routedUpstream): a child
// that goes to the background without being asked to, a child that asks the
// user, and a stop of the parent.

// A foreground sub-agent that is still running when the foreground window
// ends, or when the user sends a message meanwhile, moves to the background
// on its own: the parent's call settles with the receipt that says how, the
// parent goes on at once, and the child's report reaches the parent once, as
// a notification in the run it wakes. That a call stays in the foreground
// until the window ends is the run domain's rule, on a logical clock in
// run/app; here the window option only has to reach the run.
func TestSubagentGoesToTheBackground(t *testing.T) {
	t.Parallel()
	const window = time.Second
	const hurry = "stop waiting for it"
	rows := []struct {
		name    string
		fg      time.Duration
		receipt string
		// sent is how often the user's message is in the history the parent
		// reads from its next request on.
		sent int
		move func(p *wireProc, branch string)
	}{
		{"past the window", window, "Task was moved to the background after running for over ", 0, func(*wireProc, string) {}},
		{"send-now while parked", 0, "Task was moved to the background (ID: ", 1, func(p *wireProc, branch string) {
			var queued struct {
				Item string `json:"item"`
			}
			p.call(http.MethodPost, branchesPath+branch+"/messages", map[string]any{
				"key":     "hurry-1",
				"queue":   true,
				"deliver": "run_end",
				"message": map[string]any{"content": hurry},
			}, http.StatusAccepted, &queued)
			p.call(http.MethodPatch, "/api/inbox/"+queued.Item+"/delivery",
				map[string]any{"deliver": "now"}, http.StatusOK, nil)
		}},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
				hold := fakeoai.NewGate()
				parent := fakeoai.New(t, agentCall("call_1", map[string]any{"description": "Slow", "prompt": "slow work"}),
					fakeoai.Text("parent carried on"), fakeoai.Text("parent saw the report"))
				child := fakeoai.New(t, heldBefore(fakeoai.Text("slow report"), hold))
				p := routedProc(t, db, row.fg, route{fromSubagent("slow work"), child}, route{anyRequest, parent})
				adm, st := p.startRun("", agentChat("run-1", "q"))
				stream := st.frames()
				started := awaitFrame(t, stream, "run start", func(f frame) bool { return f.typ() == "RUN_STARTED" })
				branch := adm.Branch
				reached(t, hold)
				row.move(p, branch)
				ended := awaitFrame(t, stream, "the parent's end", func(f frame) bool { return f.typ() == "RUN_FINISHED" })
				results := 0
				for _, f := range append(started, ended...) {
					if id, _ := f.ev["toolCallId"].(string); f.typ() == "TOOL_CALL_RESULT" && id == "call_1" {
						results++
					}
				}
				if results != 1 {
					t.Fatalf("the Agent call has %d results in the stream, want one", results)
				}
				rs := upRequests(t, parent)
				if len(rs) != 2 {
					t.Fatalf("parent requests %d, want the delegating round and one more", len(rs))
				}
				second := rs[1]
				if receipt := second.toolResult(); !strings.HasPrefix(receipt, row.receipt) || !strings.Contains(receipt, "You will be notified when it completes.") {
					t.Fatalf("the parent read %q, want the receipt starting %q", receipt, row.receipt)
				}
				if n := second.count(hurry); n != row.sent {
					t.Fatalf("the user's message is in the parent's next request %d times, want %d", n, row.sent)
				}
				if n := len(upRequests(t, child)); n != 1 {
					t.Fatalf("child requests %d before its report, want its one held request", n)
				}

				hold.Release()
				testkit.Eventually(t, "the wake run's request", testkit.Patience, func() bool { return len(upRequests(t, parent)) == 3 })
				testkit.Eventually(t, "the wake run to end", testkit.Patience, func() bool { return !p.running(branch) })
				rs = upRequests(t, parent)
				third := rs[2]
				if len(rs) != 3 || third.count("slow report") != 1 || !third.has("task_notification") || !third.has("status: completed") {
					t.Fatalf("parent requests %d; the wake run read the report %d times, want one notification: %+v",
						len(rs), third.count("slow report"), third.Messages)
				}
				if n := third.count(hurry); n != row.sent {
					t.Fatalf("the user's message is in the wake run's history %d times, want %d", n, row.sent)
				}
			})
		})
	}
}

// A sub-agent's question belongs to its own branch: it is listed and
// answered there, the parent waits without another model call until the
// answer, and the answer reaches the child's model, whose final message
// then settles the parent's call.
func TestSubagentQuestionIsAnsweredOnItsOwnBranch(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		parent := fakeoai.New(t, agentCall("call_1", map[string]any{"description": "Ask", "prompt": "pick a database"}),
			fakeoai.Text("parent saw the choice"))
		child := fakeoai.New(t, askCall("ask_1"), fakeoai.Text("child used MySQL"))
		p := routedProc(t, db, 0, route{fromSubagent("pick a database"), child}, route{anyRequest, parent})
		adm, st := p.startRun("", agentChat("run-1", "q"))
		stream := st.frames()
		awaitFrame(t, stream, "run start", func(f frame) bool { return f.typ() == "RUN_STARTED" })
		branch := adm.Branch
		var kid string
		var pending []pendingQuestion
		testkit.Eventually(t, "the sub-agent's pending question", testkit.Patience, func() bool {
			c, ok := p.children(branch)["call_1"]
			if !ok {
				return false
			}
			kid, pending = c.Branch, p.pendingQuestions(c.Branch)
			return len(pending) == 1
		})
		if pending[0].Status != "pending" || pending[0].ToolCallID == "" || pending[0].ID == "" {
			t.Fatalf("pending question %+v", pending)
		}
		if n := len(upRequests(t, parent)); n != 1 {
			t.Fatalf("parent requests %d while its child waits for an answer, want only the delegating round", n)
		}

		path := "/api/questions/" + pending[0].ID + "/answer"
		answers := map[string]any{"selections": []any{
			map[string]any{"labels": []string{"MySQL"}},
			map[string]any{"labels": []string{"Auth", "Billing"}}}}
		var got struct {
			Outcome struct {
				Kind string `json:"kind"`
			} `json:"outcome"`
		}
		p.call(http.MethodPost, path, answers, http.StatusOK, &got)
		if got.Outcome.Kind != "answered" {
			t.Fatalf("answer = %+v", got)
		}
		awaitFrame(t, stream, "the parent's end", func(f frame) bool { return f.typ() == "RUN_FINISHED" })
		p.call(http.MethodPost, path, answers, http.StatusConflict, nil)

		cs := upRequests(t, child)
		if len(cs) != 2 {
			t.Fatalf("child requests %d, want the question and its continuation", len(cs))
		}
		for _, want := range []string{`"Which DB?"="MySQL"`, `"Which features?"="Auth, Billing"`} {
			if !strings.Contains(cs[1].toolResult(), want) {
				t.Fatalf("the child read %q, want %s", cs[1].toolResult(), want)
			}
		}
		ps := upRequests(t, parent)
		if len(ps) != 2 || !strings.Contains(ps[1].toolResult(), "child used MySQL") || !strings.Contains(ps[1].toolResult(), "status: completed") {
			t.Fatalf("parent requests %d; it read %q", len(ps), ps[len(ps)-1].toolResult())
		}
		if left := p.pendingQuestions(kid); len(left) != 0 {
			t.Fatalf("questions still listed after the answer: %+v", left)
		}
	})
}

// parentParkedAgain waits until the run on branch has been woken by its
// background child's receipt and parked on the foreground call again: its
// second attempt is over and no third is due.
func parentParkedAgain(t *testing.T, db store.DB, branch string) {
	t.Helper()
	testkit.Eventually(t, "the parent to park again", testkit.Patience, func() bool {
		var seq, state int
		if err := db.Read(t.Context(), func(_ context.Context, s store.Snapshot) error {
			return query.Of(s).QueryRow(`SELECT seq, state FROM work_items WHERE kind = 'run.attempt' AND fence_key = ? ORDER BY seq DESC LIMIT 1`,
				"branch:"+branch).Scan(&seq, &state)
		}); err != nil {
			t.Fatal(err)
		}
		// Scheduled (a parked run waiting for its foreground deadline) or
		// parked, after the second attempt.
		return seq >= 2 && (state == 1 || state == 3)
	})
}

// Stopping the parent ends the sub-agent it waits for and only that one: a
// sub-agent that went to the background keeps running, and its report still
// reaches the parent's branch, once, in a run of its own.
func TestParentStopEndsOnlyTheForegroundChild(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		fgHold, bgHold := fakeoai.NewGate(), fakeoai.NewGate()
		calls := agentCall("fg", map[string]any{"description": "Foreground", "prompt": "fg work"})
		calls.ToolCalls = append(calls.ToolCalls,
			agentCall("bg", map[string]any{"description": "Background", "prompt": "bg work", "run_in_background": true}).ToolCalls...)
		parent := fakeoai.New(t, calls, fakeoai.Text("parent saw the background report"))
		fgUp := fakeoai.New(t, heldBefore(fakeoai.Text("fg report"), fgHold))
		bgUp := fakeoai.New(t, heldBefore(fakeoai.Text("bg report"), bgHold))
		p := routedProc(t, db, 0, route{fromSubagent("fg work"), fgUp}, route{fromSubagent("bg work"), bgUp}, route{anyRequest, parent})
		adm, st := p.startRun("", agentChat("run-1", "q"))
		stream := st.frames()
		awaitFrame(t, stream, "run start", func(f frame) bool { return f.typ() == "RUN_STARTED" })
		branch := adm.Branch
		reached(t, fgHold)
		reached(t, bgHold)
		if n := len(upRequests(t, parent)); n != 1 {
			t.Fatalf("parent requests %d while its foreground child runs, want only the delegating round", n)
		}
		// The background receipt wakes the parent once, which re-parks on the
		// foreground call; the stop comes after that.
		parentParkedAgain(t, db, branch)

		p.call(http.MethodPost, branchesPath+branch+"/cancel", nil, http.StatusNoContent, nil)
		ended := awaitFrame(t, stream, "the parent's end", func(f frame) bool { return f.typ() == "RUN_ERROR" || f.typ() == "RUN_FINISHED" })
		if end := ended[len(ended)-1]; end.typ() != "RUN_ERROR" || end.ev["code"] != "cancelled" {
			t.Fatalf("the stopped parent ended with %v", end.ev)
		}
		testkit.Eventually(t, "the foreground child to end cancelled", testkit.Patience, func() bool {
			c := p.children(branch)["fg"]
			return !c.Running && c.LatestRun != nil && c.LatestRun.Status == "cancelled"
		})
		if bg := p.children(branch)["bg"]; !bg.Running {
			t.Fatalf("the stop ended the background child: %+v", bg)
		}

		bgHold.Release()
		testkit.Eventually(t, "the background report to wake the parent", testkit.Patience, func() bool { return len(upRequests(t, parent)) == 2 })
		testkit.Eventually(t, "the wake run to end", testkit.Patience, func() bool { return !p.running(branch) })
		rs := upRequests(t, parent)
		second := rs[1]
		if len(rs) != 2 || second.count("bg report") != 1 || !second.has("task_notification") || !second.has("status: completed") {
			t.Fatalf("parent requests %d; the wake run read the background report %d times, want one notification: %+v",
				len(rs), second.count("bg report"), second.Messages)
		}
		if n := len(upRequests(t, fgUp)); n != 1 {
			t.Fatalf("foreground child requests %d, want its one held request and none after the stop", n)
		}
	})
}
