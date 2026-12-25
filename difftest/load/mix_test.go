package load

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/difftest/fakeup"
	"github.com/mochyai/difftest/newsys"
)

// TestLoadMix runs the plan's mixed actions as an explicit ratio: sends,
// stops, send-now deliveries, forks, deletes and questions, each with the
// effect it must show. An action that does not show its effect, an errored
// turn, or a turn that never finishes fails the run. Only make load-mix
// runs it; DIFFTEST_MIX_CONVERSATIONS and DIFFTEST_MIX_ACTIONS shrink it.
func TestLoadMix(t *testing.T) {
	if !*mixFlag {
		t.Skip("mixed-action gate: run with -mix (make load-mix)")
	}
	mix := Mix{Send: 5, Stop: 1, SendNow: 1, Fork: 1, Delete: 1, Ask: 1}
	if !mix.valid() {
		t.Fatal("the mixed workload has no send")
	}
	scale, err := mixScaleFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	admin := adminForTest(t)
	cache, _ := filepath.Abs(filepath.Join("..", ".cache"))
	bin, tree := newServer(t, cache)
	out, stamp, cfg := setup(t, cache, admin)
	up, err := fakeup.Start(model)
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	dsn, drop, err := newsys.CreateDB(context.Background(), admin, "load_mix_"+stamp)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drop(context.Background()) }()
	p, err := startNew(bin, filepath.Join(cfg.WorkDir, "server"), dsn, up.URL())
	if err != nil {
		t.Fatal(err)
	}
	defer p.stop(30 * time.Second)

	res := &mixResult{performed: map[string]int{}}
	sched := mix.schedule(scale.Conversations, scale.Actions)
	begin := time.Now()
	var wg sync.WaitGroup
	for c := range sched {
		r := &mixRunner{ctx: context.Background(), p: p, up: up, lane: fmt.Sprintf("mix%d", c), res: res}
		wg.Go(func() { r.run(sched[c]) })
	}
	wg.Wait()
	rep := mixReport{Conversations: scale.Conversations, ActionsPerConversation: scale.Actions,
		Ratio: map[string]int{"send": mix.Send, "stop": mix.Stop, "send-now": mix.SendNow, "fork": mix.Fork,
			"delete": mix.Delete, "ask": mix.Ask},
		Performed: res.performed, Turns: res.turns, Lost: res.lost, Errors: res.errors,
		NewTree: tree, WallS: time.Since(begin).Seconds()}
	for _, p := range mixProblems(rep) {
		t.Error(p)
	}
	t.Logf("%d conversations of %d actions (%v): %d finished turns, %d lost, wall %.1fs",
		rep.Conversations, rep.ActionsPerConversation, rep.Performed, rep.Turns, rep.Lost, rep.WallS)
	body, _ := json.MarshalIndent(rep, "", "  ")
	path := filepath.Join(out, "mix-"+stamp+".json")
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Error(err)
	}
	t.Logf("results: %s", path)
}

// The cycle carries exactly the weights of the ratio, so the mixed run's
// action mix is the one it declares.
func TestMixCycleHoldsRatio(t *testing.T) {
	m := Mix{Send: 5, Stop: 2, SendNow: 1, Fork: 3, Delete: 1, Ask: 2}
	got := map[mixAction]int{}
	for _, a := range m.cycle() {
		got[a]++
	}
	for _, c := range []struct {
		action mixAction
		want   int
	}{{actionSend, 5}, {actionStop, 2}, {actionSendNow, 1}, {actionFork, 3}, {actionDelete, 1}, {actionAsk, 2}} {
		if got[c.action] != c.want {
			t.Errorf("%s appears %d times in the cycle, want %d", c.action, got[c.action], c.want)
		}
	}
	if len(m.cycle()) != m.total() {
		t.Fatalf("the cycle is %d actions, the weights add to %d", len(m.cycle()), m.total())
	}
}

// Every lane opens with a send, and a delete never leaves the next action
// without a branch: the schedule inserts the seed send.
func TestMixScheduleStartsAndReseedsAfterDelete(t *testing.T) {
	m := Mix{Send: 5, Stop: 1, SendNow: 1, Fork: 1, Delete: 1, Ask: 1}
	for c, actions := range m.schedule(4, 12) {
		if len(actions) != 12 {
			t.Fatalf("lane %d has %d actions, want 12", c, len(actions))
		}
		if actions[0] != actionSend {
			t.Fatalf("lane %d opens with %s, want send", c, actions[0])
		}
		for i := 1; i < len(actions); i++ {
			if actions[i-1] == actionDelete && actions[i] != actionSend {
				t.Fatalf("lane %d follows delete with %s, want the seed send", c, actions[i])
			}
		}
	}
}

// A schedule long enough for one cycle runs every action, so the gate
// covers the whole ratio.
func TestMixScheduleRunsEveryAction(t *testing.T) {
	m := Mix{Send: 5, Stop: 1, SendNow: 1, Fork: 1, Delete: 1, Ask: 1}
	actions := m.schedule(1, 12)[0]
	for _, a := range []mixAction{actionSend, actionStop, actionSendNow, actionFork, actionDelete, actionAsk} {
		if !slices.Contains(actions, a) {
			t.Errorf("a 12-action schedule never runs %s: %v", a, actions)
		}
	}
}

// A workload without a send has no conversation to act on and is refused.
func TestMixNeedsASend(t *testing.T) {
	if (Mix{Stop: 1, Ask: 1}).valid() {
		t.Fatal("a ratio with no send passed validation")
	}
	if !(Mix{Send: 1}).valid() {
		t.Fatal("a send-only ratio failed validation")
	}
}

// The take-over gate catches both a lost message and one admitted twice.
func TestAdmittedOnceRejectsLostAndDoubled(t *testing.T) {
	if p := admittedOnce(1); p != "" {
		t.Fatalf("one admission failed: %s", p)
	}
	for _, n := range []int{0, 2, 3} {
		if admittedOnce(n) == "" {
			t.Errorf("%d admissions passed the exactly-once gate", n)
		}
	}
}

// A stopped run may not make another model call: a retry is a failure.
func TestStopRetryRejectsExtraCall(t *testing.T) {
	if p := stopRetryProblem(3, 3); p != "" {
		t.Fatalf("no retry failed: %s", p)
	}
	if stopRetryProblem(3, 4) == "" {
		t.Fatal("a retry after the stop passed the gate")
	}
}

// An answered question resumes only when the parked attempt and the
// resumed call both reach the model.
func TestResumeProblemRejectsUnanswered(t *testing.T) {
	if p := resumeProblem(2); p != "" {
		t.Fatalf("the two calls of an answered question failed: %s", p)
	}
	for _, n := range []int{0, 1} {
		if resumeProblem(n) == "" {
			t.Errorf("%d model calls passed the resume gate", n)
		}
	}
}

// The report's problems are the lane errors plus the turns that never
// finished, so a lost turn fails the run even when the lane said nothing.
func TestMixProblemsNameErrorsAndLostTurns(t *testing.T) {
	got := mixProblems(mixReport{Errors: []string{"lane0: boom"}, Lost: 2})
	if !slices.Contains(got, "lane0: boom") || !slices.Contains(got, "2 turns never finished") {
		t.Fatalf("problems %q do not name the error and the lost turns", got)
	}
}

// A message sent while the previous run still holds the branch's writer
// key is queued (queued: true); the driver withdraws it and retries under
// a new key, so the action still runs its own stream.
func TestMixWithdrawsAQueuedTurnAndRetries(t *testing.T) {
	var posts, deletes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/branches/s/messages":
			w.WriteHeader(http.StatusAccepted)
			if posts.Add(1) == 1 {
				_, _ = io.WriteString(w, `{"item":"inb_7","branch":"s","queued":true}`)
				return
			}
			_, _ = io.WriteString(w, `{"run":"run_1","branch":"s","queued":false}`)
		case r.Method == http.MethodGet && r.URL.Path == "/branches/s/events" && r.URL.Query().Get("run") == "run_1":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"RUN_STARTED\",\"sessionId\":\"s\"}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"RUN_FINISHED\"}\n\n")
		case r.Method == http.MethodDelete && r.URL.Path == "/inbox/inb_7":
			deletes.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	r := &mixRunner{ctx: context.Background(), p: &proc{api: srv.URL}}
	st, run, err := r.openRun("/branches/s/messages", func(run string) map[string]any { return map[string]any{"key": run} })
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	if err := st.waitFinished(); err != nil {
		t.Fatal(err)
	}
	if run == "" || posts.Load() != 2 || deletes.Load() != 1 {
		t.Fatalf("run %q, %d posts, %d deletes; want one queued post withdrawn and one retry", run, posts.Load(), deletes.Load())
	}
}
