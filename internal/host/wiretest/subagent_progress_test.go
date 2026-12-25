package wiretest

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// refusedAgentCall is a sub-agent round whose Agent call is refused (no
// prompt): its result is an error and the round ends all the same.
func refusedAgentCall(id string) fakeoai.Reply {
	return agentCall(id, map[string]any{"description": "missing prompt"})
}

// heldBefore is r held at its start until g opens.
func heldBefore(r fakeoai.Reply, g *fakeoai.Gate) fakeoai.Reply {
	r.Hold, r.HoldBefore = g, 0
	return r
}

// frames reads s in the background; the channel closes at its end.
func (s *runStream) frames() <-chan frame {
	ch := make(chan frame, 64)
	go func() {
		defer close(ch)
		for f, ok := s.next(); ok; f, ok = s.next() {
			ch <- f
		}
	}()
	return ch
}

// awaitFrame reads ch through the first frame ok accepts; fs are the
// frames read, that one last.
func awaitFrame(t *testing.T, ch <-chan frame, what string, ok func(frame) bool) (fs []frame) {
	t.Helper()
	deadline := time.After(15 * time.Second)
	for {
		select {
		case f, open := <-ch:
			if !open {
				t.Fatalf("stream ended before %s: %v", what, types(fs))
			}
			fs = append(fs, f)
			if ok(f) {
				return fs
			}
		case <-deadline:
			t.Fatalf("no %s: %v", what, types(fs))
		}
	}
}

// progressOf is the round of a tool_progress frame for call, 0 for any
// other frame. It checks the transfer counts at 0 and no id.
func progressOf(t *testing.T, f frame, call string) int {
	t.Helper()
	v, _ := f.ev["value"].(map[string]any)
	if f.typ() != "CUSTOM" || f.ev["name"] != "tool_progress" || v["tool_call_id"] != call {
		return 0
	}
	for _, k := range []string{"done", "total", "bytes", "total_bytes"} {
		if v[k] != 0.0 {
			t.Fatalf("tool_progress %v: %s is not 0", v, k)
		}
	}
	if f.id != "" {
		t.Fatalf("tool_progress has id %q: the parent's cursor numbers its own chunks only", f.id)
	}
	r, _ := v["round"].(float64)
	return int(r)
}

func rounds(t *testing.T, fs []frame, call string) []int {
	t.Helper()
	var out []int
	for _, f := range fs {
		if r := progressOf(t, f, call); r > 0 {
			out = append(out, r)
		}
	}
	return out
}

// While a sub-agent runs in the foreground, each round it ends reaches the
// card of the call that delegated it as tool_progress with the round, after
// the call's start and before its result; a reconnect to the waiting parent at
// its cursor shows the rounds again from the sub-agent's stream.
func TestSubagentRoundsReachTheCard(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		hold := fakeoai.NewGate()
		up := fakeoai.New(t, agentCall("call_1", map[string]any{"description": "Explore", "prompt": "look around"}),
			refusedAgentCall("sub_1"), heldBefore(fakeoai.Text("child answer"), hold), fakeoai.Text("parent done"))
		p := subagentProc(t, db, up)
		adm, st := p.startRun("", agentChat("run-1", "q"))
		ch := st.frames()
		before := awaitFrame(t, ch, "round 1", func(f frame) bool { return progressOf(t, f, "call_1") == 1 })
		reached(t, hold)
		started := false
		for _, f := range before {
			started = started || f.typ() == "TOOL_CALL_START" && f.ev["toolCallId"] == "call_1"
			if f.typ() == "TOOL_CALL_RESULT" && f.ev["toolCallId"] == "call_1" {
				t.Fatalf("result before the round: %v", types(before))
			}
		}
		if !started {
			t.Fatalf("progress before the call started: %v", types(before))
		}

		// A reconnect while the parent waits: the same round, from the
		// child's stream, and nothing past it.
		again := p.open(p.request(http.MethodGet, fmt.Sprintf("/api/branches/%s/events?cursor=%s", adm.Branch, lastID(before)), nil)).frames()
		resumed := awaitFrame(t, again, "round 1 again", func(f frame) bool { return progressOf(t, f, "call_1") == 1 })
		if got := rounds(t, resumed, "call_1"); len(got) != 1 {
			t.Fatalf("reconnect rounds %v", got)
		}

		hold.Release()
		rest := awaitFrame(t, ch, "the run's end", func(f frame) bool { return f.typ() == "RUN_FINISHED" })
		all := append(before, rest...)
		if got := rounds(t, all, "call_1"); fmt.Sprint(got) != "[1 2]" {
			t.Fatalf("card rounds %v, want [1 2]: %v", got, types(all))
		}
		for i, f := range all {
			if f.typ() == "TOOL_CALL_RESULT" && f.ev["toolCallId"] == "call_1" {
				if r := rounds(t, all[i:], "call_1"); len(r) != 0 {
					t.Fatalf("progress %v after the result", r)
				}
			}
		}
	})
}

// taskRounds is the tree's one task as GET /api/trees/{tree}/tasks shows it.
type taskRounds struct {
	ID     string `json:"id"`
	Tool   string `json:"tool"`
	Status string `json:"status"`
	Rounds *int   `json:"rounds"`
}

func (p *wireProc) task(tree string) taskRounds {
	p.t.Helper()
	var body struct {
		Tasks []taskRounds `json:"tasks"`
	}
	p.call(http.MethodGet, "/api/trees/"+tree+"/tasks", nil, http.StatusOK, &body)
	if len(body.Tasks) != 1 {
		p.t.Fatalf("tasks %+v, want one", body.Tasks)
	}
	return body.Tasks[0]
}

func (t taskRounds) rounds() int {
	if t.Rounds == nil {
		return 0
	}
	return *t.Rounds
}

// version is tree's version in the activity snapshot.
func (p *wireProc) version(tree string) int64 {
	p.t.Helper()
	var a activitySnapshot
	p.call(http.MethodGet, activityPath, nil, http.StatusOK, &a)
	return a.Trees[tree].Version
}

// A sub-agent in the background shows its steps in the parent's task view
// as it takes them. Its branch is its own tree, so each round it ends also
// advances the parent's tree, whose task view readers follow. The card's
// stream stops showing them once the call moved there.
func TestBackgroundSubagentRoundsReachTheTaskView(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		first, second := fakeoai.NewGate(), fakeoai.NewGate()
		// Each reply goes to the one run that can ask then: the child holds
		// its round while the parent's turn goes on.
		up := fakeoai.New(t, agentCall("call_1", map[string]any{"description": "Slow task", "prompt": "take your time"}),
			heldBefore(refusedAgentCall("sub_1"), first), fakeoai.Text("parent turn"),
			heldBefore(fakeoai.Text("background answer"), second), fakeoai.Text("noted"))
		p := subagentProc(t, db, up)
		adm, st := p.startRun("", agentChat("run-1", "q"))
		ch := st.frames()
		awaitFrame(t, ch, "the Agent call", func(f frame) bool { return f.typ() == "TOOL_CALL_START" })
		reached(t, first)

		// Queue and promote to send-now, moving the waiting child to the background.
		var queued struct {
			Item string `json:"item"`
		}
		p.call(http.MethodPost, branchesPath+adm.Branch+"/messages", map[string]any{
			"key":     "meanwhile-1",
			"queue":   true,
			"deliver": "run_end",
			"message": map[string]any{"content": "meanwhile"},
		}, http.StatusAccepted, &queued)
		p.call(http.MethodPatch, "/api/inbox/"+queued.Item+"/delivery",
			map[string]any{"deliver": "now"}, http.StatusOK, nil)
		rest := awaitFrame(t, ch, "the parent's end", func(f frame) bool { return f.typ() == "RUN_FINISHED" })
		if got := rounds(t, rest, "call_1"); len(got) != 0 {
			t.Fatalf("card rounds %v before any ended", got)
		}
		if task := p.task(adm.Tree); task.Tool != "Agent" || task.Status != "running" || task.Rounds != nil {
			t.Fatalf("task before the first step %+v", task)
		}

		before := p.version(adm.Tree)
		first.Release()
		reached(t, second)
		testkit.EventuallyNoError(t, "the first round on the task and a newer parent tree", testkit.Patience, func() error {
			if n, v := p.task(adm.Tree).rounds(), p.version(adm.Tree); n != 1 || v == before {
				return fmt.Errorf("rounds %d, parent tree version %d -> %d", n, before, v)
			}
			return nil
		})
		if task := p.task(adm.Tree); task.Status != "running" {
			t.Fatalf("task %+v", task)
		}

		second.Release()
		testkit.EventuallyNoError(t, "the task to complete", testkit.Patience, func() error {
			if task := p.task(adm.Tree); task.Status != "completed" {
				return fmt.Errorf("task %+v", task)
			}
			return nil
		})
		if got := p.task(adm.Tree).rounds(); got != 2 {
			t.Fatalf("ended task rounds %d, want 2", got)
		}
	})
}
