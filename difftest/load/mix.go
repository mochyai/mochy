package load

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mochyai/difftest/fakeup"
)

var mixFlag = flag.Bool("mix", false, "run the mixed-action correctness gate (make load-mix)")

// mixWait is how long an action may take to show its effect: a stream to
// start or end, a branch to settle or leave the list, a queued message to
// be admitted. It is the scenario harness's per-step wait.
const mixWait = 30 * time.Second

// mixAction is one turn-shaped action of the mixed workload.
type mixAction int

const (
	actionSend mixAction = iota
	actionStop
	actionSendNow
	actionFork
	actionDelete
	actionAsk
)

func (a mixAction) String() string {
	switch a {
	case actionSend:
		return "send"
	case actionStop:
		return "stop"
	case actionSendNow:
		return "send-now"
	case actionFork:
		return "fork"
	case actionDelete:
		return "delete"
	case actionAsk:
		return "ask"
	}
	return "?"
}

// Mix is the workload's explicit ratio: how many of each action one cycle
// holds. Send must be positive, so every lane opens a conversation and a
// delete has a branch to take.
type Mix struct {
	Send, Stop, SendNow, Fork, Delete, Ask int
}

func (m Mix) total() int { return m.Send + m.Stop + m.SendNow + m.Fork + m.Delete + m.Ask }

func (m Mix) valid() bool { return m.Send > 0 && m.total() > 0 }

// cycle expands the weights into the shortest repeating order, send first
// in every round so the ratio's sends are spread through it.
func (m Mix) cycle() []mixAction {
	parts := []struct {
		a mixAction
		w int
	}{{actionSend, m.Send}, {actionStop, m.Stop}, {actionSendNow, m.SendNow},
		{actionFork, m.Fork}, {actionDelete, m.Delete}, {actionAsk, m.Ask}}
	maxw := 0
	for _, p := range parts {
		maxw = max(maxw, p.w)
	}
	var out []mixAction
	for i := range maxw {
		for _, p := range parts {
			if i < p.w {
				out = append(out, p.a)
			}
		}
	}
	return out
}

// schedule is the actions of each conversation: the ratio's cycle in order,
// with a send inserted after a delete, because a deleted branch leaves the
// lane without a conversation for the next action to use. That seed send is
// outside the ratio; every lane therefore starts with a send.
func (m Mix) schedule(convs, actions int) [][]mixAction {
	cyc := m.cycle()
	out := make([][]mixAction, convs)
	for c := range out {
		var seq []mixAction
		for ci := 0; len(seq) < actions; ci++ {
			a := cyc[ci%len(cyc)]
			if len(seq) > 0 && seq[len(seq)-1] == actionDelete && a != actionSend {
				seq = append(seq, actionSend)
				if len(seq) == actions {
					break
				}
			}
			seq = append(seq, a)
		}
		out[c] = seq
	}
	return out
}

// mixScale is how many conversations run and how many actions each takes.
type mixScale struct{ Conversations, Actions int }

// mixScaleFromEnv reads DIFFTEST_MIX_CONVERSATIONS and DIFFTEST_MIX_ACTIONS;
// a smoke run shrinks them.
func mixScaleFromEnv() (mixScale, error) {
	s := mixScale{Conversations: 5, Actions: 10}
	for _, f := range []struct {
		name string
		into *int
	}{{"DIFFTEST_MIX_CONVERSATIONS", &s.Conversations}, {"DIFFTEST_MIX_ACTIONS", &s.Actions}} {
		v := os.Getenv(f.name)
		if v == "" {
			continue
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return mixScale{}, fmt.Errorf("load: %s=%q: want a positive whole number", f.name, v)
		}
		*f.into = n
	}
	return s, nil
}

// mixResult is what the run's lanes reported, shared by their goroutines.
type mixResult struct {
	mu        sync.Mutex
	turns     int
	lost      int
	performed map[string]int
	errors    []string
}

func (r *mixResult) done(action mixAction) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.performed[action.String()]++
}

func (r *mixResult) turn() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.turns++
}

func (r *mixResult) lostTurn() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lost++
}

func (r *mixResult) fail(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.errors = append(r.errors, err.Error())
}

// mixReport is what the run writes to .cache/load.
type mixReport struct {
	Conversations          int            `json:"conversations"`
	ActionsPerConversation int            `json:"actions_per_conversation"`
	Ratio                  map[string]int `json:"ratio"`
	Performed              map[string]int `json:"performed"`
	Turns                  int            `json:"finished_turns"`
	Lost                   int            `json:"lost_turns"`
	Errors                 []string       `json:"errors"`
	NewTree                string         `json:"new_tree"`
	WallS                  float64        `json:"wall_s"`
}

// mixProblems is every way the mixed run failed its gate: an action whose
// effect was not shown, or a turn that never finished.
func mixProblems(rep mixReport) []string {
	out := append([]string(nil), rep.Errors...)
	if rep.Lost > 0 {
		out = append(out, fmt.Sprintf("%d turns never finished", rep.Lost))
	}
	return out
}

// admittedOnce is what a take-over's queued message breaks: its turn must
// reach the model exactly once, not zero (lost) and not twice (two runs).
func admittedOnce(n int) string {
	if n != 1 {
		return fmt.Sprintf("the queued message was admitted %d times, want 1", n)
	}
	return ""
}

// stopRetryProblem is what a stopped run breaks: cancelling it may not
// cause another model call.
func stopRetryProblem(before, after int) string {
	if after != before {
		return fmt.Sprintf("the stopped run made %d model calls, want the %d before the stop", after, before)
	}
	return ""
}

// resumeProblem is what an answered question breaks: the parked attempt
// and the resumed call both carry the turn, so fewer than two calls means
// the answer did not resume the run.
func resumeProblem(calls int) string {
	if calls < 2 {
		return fmt.Sprintf("the answered turn made %d model calls, want the question and its resume", calls)
	}
	return ""
}

// mixBranch is one branch as GET /activity/list shows it.
type mixBranch struct {
	Running     bool    `json:"running"`
	LastMessage string  `json:"last_message"`
	LatestRun   *mixRun `json:"latest_run"`
}

// mixRun is the branch's run as the list shows it: the client's run id
// when it sent one, and its recorded status.
type mixRun struct {
	RunID  string `json:"run_id"`
	Status string `json:"status"`
}

// mixRunner drives one conversation through its actions. The lane's fakeup
// replies are pushed just before the action that consumes them, so a fork
// or a take-over cannot read another action's script.
type mixRunner struct {
	ctx     context.Context
	p       *proc
	up      *fakeup.Server
	lane    string
	session string
	thread  string
	res     *mixResult
}

// run performs the lane's actions in order; the first failure ends the
// lane, since later actions need the branch it would have left.
func (r *mixRunner) run(actions []mixAction) {
	for i, a := range actions {
		var err error
		switch a {
		case actionSend:
			err = r.send(fmt.Sprintf("send-%s-%d", r.lane, i))
		case actionStop:
			err = r.stop(i)
		case actionSendNow:
			err = r.sendNow(i)
		case actionFork:
			err = r.fork(i)
		case actionDelete:
			err = r.delete()
		case actionAsk:
			err = r.ask(fmt.Sprintf("ask-%s-%d", r.lane, i))
		}
		if err != nil {
			r.res.fail(fmt.Errorf("%s action %d %s: %w", r.lane, i, a, err))
			if a == actionSend || a == actionAsk || a == actionFork {
				r.res.lostTurn()
			}
			return
		}
		r.res.done(a)
	}
}

// send is a normal turn: one model call, its answer, and the branch settled
// with that answer. It opens the lane's conversation when there is none.
func (r *mixRunner) send(token string) error {
	r.up.Push(r.lane, fakeup.Reply{Text: "answer " + token})
	st, q, run, err := r.openOnce(admitPath(r.session), func(run string) map[string]any {
		return chatBody(run, "turn "+token+r.marker(), false, "")
	})
	if err != nil {
		return err
	}
	if q != nil {
		// The branch still held its writer key: the turn waits for the
		// wake that delivers it, then the lane carries on.
		r.session = q.Branch
		if q.Tree != "" {
			r.thread = q.Tree
		}
		if err := r.waitRequests(token, 1); err != nil {
			return err
		}
		if err := r.idle(r.session); err != nil {
			return err
		}
		r.res.turn()
		return nil
	}
	defer st.close()
	session, thread, err := st.waitStarted()
	if err != nil {
		return err
	}
	if err := st.waitFinished(); err != nil {
		return err
	}
	r.session, r.thread = session, thread
	if err := r.finished(session, run); err != nil {
		return err
	}
	r.res.turn()
	return nil
}

// stop starts a run whose first model chunk is held, cancels it by admit key,
// and checks that the stream ends, the branch stops running and the model
// is not called again (no retry of a stopped run).
func (r *mixRunner) stop(step int) error {
	token := fmt.Sprintf("stop-%s-%d", r.lane, step)
	gate := "mix-gate-" + token
	r.up.Push(r.lane, fakeup.Reply{Text: "held " + token, Gate: gate})
	st, q, run, err := r.openOnce(admitPath(r.session), func(run string) map[string]any {
		return chatBody(run, "hold "+token+r.marker(), false, "")
	})
	if err != nil {
		return err
	}
	if q != nil {
		// The held turn queued behind the branch's writer key; the wake
		// runs it once the key frees, and it is stopped by its branch.
		session := q.Branch
		if err := r.waitGate(gate); err != nil {
			return err
		}
		before := r.up.Calls(r.lane)
		code, body, err := r.call(http.MethodPost, "/branches/"+session+"/cancel", nil)
		if err != nil {
			return err
		}
		if code != http.StatusNoContent && code != http.StatusOK {
			return fmt.Errorf("cancel branch: status %d %s", code, brief(body))
		}
		if err := r.up.Release(gate); err != nil {
			return err
		}
		if err := r.idle(session); err != nil {
			return err
		}
		got := r.up.Calls(r.lane)
		if p := stopRetryProblem(before, got); p != "" {
			return fmt.Errorf("%s", p)
		}
		return nil
	}
	defer st.close()
	if _, _, err := st.waitStarted(); err != nil {
		return err
	}
	if err := r.waitGate(gate); err != nil {
		return err
	}
	before := r.up.Calls(r.lane)
	code, body, err := r.call(http.MethodPost, "/runs/stop", map[string]any{"key": run})
	if err != nil {
		return err
	}
	if code != http.StatusNoContent && code != http.StatusOK {
		return fmt.Errorf("stop run: status %d %s", code, brief(body))
	}
	if err := r.up.Release(gate); err != nil {
		return err
	}
	if d := st.waitEnd(); d.err != nil {
		return d.err
	}
	if got := r.up.Calls(r.lane); stopRetryProblem(before, got) != "" {
		return fmt.Errorf("%s", stopRetryProblem(before, got))
	}
	return r.finished(r.session, run)
}

// sendNow queues a message and asks for it now while the run's first chunk
// is held, then checks that the message is admitted exactly once (one model
// call carrying it), that it answers, and that the held stream ended.
func (r *mixRunner) sendNow(step int) error {
	held := fmt.Sprintf("hold-%s-%d", r.lane, step)
	now := fmt.Sprintf("now-%s-%d", r.lane, step)
	gate := "mix-gate-" + held
	r.up.Push(r.lane, fakeup.Reply{Text: "held " + held, Gate: gate}, fakeup.Reply{Text: "answer " + now})
	st, q, _, err := r.openOnce(admitPath(r.session), func(run string) map[string]any {
		return chatBody(run, "hold "+held+r.marker(), false, "")
	})
	if err != nil {
		return err
	}
	session := r.session
	if q != nil {
		// The held turn queued behind the branch key and runs from its
		// wake; the take-over below does not need its stream.
		session = q.Branch
	} else {
		defer st.close()
		session, _, err = st.waitStarted()
		if err != nil {
			return err
		}
	}
	if err := r.waitGate(gate); err != nil {
		return err
	}
	queueBody := chatBody(runID(), "queued "+now+r.marker(), false, "")
	queueBody["queue"] = true
	code, raw, err := r.call(http.MethodPost, "/branches/"+session+"/messages", queueBody)
	if err != nil {
		return err
	}
	if code != http.StatusAccepted {
		return fmt.Errorf("queue: status %d %s", code, brief(raw))
	}
	var queued admitResp
	if err := json.Unmarshal(raw, &queued); err != nil || queued.Item == "" || !queued.Queued {
		return fmt.Errorf("queue: no item id in %.160s", raw)
	}
	code, raw, err = r.call(http.MethodPatch, "/inbox/"+queued.Item+"/delivery", map[string]any{"deliver": "now"})
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("send now: status %d %s", code, brief(raw))
	}
	if err := r.up.Release(gate); err != nil {
		return err
	}
	if st != nil {
		if d := st.waitEnd(); d.err != nil {
			return d.err
		}
	}
	if err := r.waitRequests(now, 1); err != nil {
		return err
	}
	if err := r.idle(session); err != nil {
		return err
	}
	if p := admittedOnce(requestsWith(r.up, now)); p != "" {
		return fmt.Errorf("%s", p)
	}
	return nil
}

// fork grows a branch from the conversation's last reply and checks that it
// is a different branch and that both stay in the list.
func (r *mixRunner) fork(step int) error {
	parent, err := r.lastReply()
	if err != nil {
		return err
	}
	token := fmt.Sprintf("fork-%s-%d", r.lane, step)
	r.up.Push(r.lane, fakeup.Reply{Text: "answer " + token})
	st, q, _, err := r.openOnce("/trees/"+r.thread+"/fork", func(run string) map[string]any {
		body := chatBody(run, "continue "+token+r.marker(), false, "")
		body["from_no"] = parent
		return body
	})
	if err != nil {
		return err
	}
	old := r.session
	if q != nil {
		// The fork queued behind the branch key; its wake opens the new
		// branch and answers there.
		if q.Branch == old {
			return fmt.Errorf("the queued fork stayed on branch %s", q.Branch)
		}
		r.session = q.Branch
		if q.Tree != "" {
			r.thread = q.Tree
		}
		if err := r.waitRequests(token, 1); err != nil {
			return err
		}
		if err := r.readableBranches(old, r.session); err != nil {
			return err
		}
		r.res.turn()
		return nil
	}
	defer st.close()
	session, thread, err := st.waitStarted()
	if err != nil {
		return err
	}
	if session == old {
		return fmt.Errorf("the fork stayed on branch %s", session)
	}
	if err := st.waitFinished(); err != nil {
		return err
	}
	r.session, r.thread = session, thread
	if err := r.readableBranches(old, session); err != nil {
		return err
	}
	r.res.turn()
	return nil
}

// delete removes the conversation and checks that it leaves the list and
// is gone from history; the lane's next action is the seeded send.
func (r *mixRunner) delete() error {
	session := r.session
	code, raw, err := r.call(http.MethodDelete, "/branches/"+session, nil)
	if err != nil {
		return err
	}
	if code != http.StatusNoContent && code != http.StatusOK {
		return fmt.Errorf("delete: status %d %s", code, brief(raw))
	}
	if err := r.waitGone(session); err != nil {
		return err
	}
	code, raw, err = r.call(http.MethodGet, "/branches/"+session+"/messages", nil)
	if err != nil {
		return err
	}
	if code != http.StatusNotFound {
		return fmt.Errorf("read deleted branch: status %d, want 404", code)
	}
	r.session, r.thread = "", ""
	return nil
}

// ask answers a question the run parks on and checks that it resumes: the
// run finishes and the model is called again with the answered turn.
func (r *mixRunner) ask(token string) error {
	r.up.Push(r.lane, mixAskReply(), fakeup.Reply{Text: "answer " + token})
	st, run, err := r.openRun(admitPath(r.session), func(run string) map[string]any {
		return chatBody(run, "ask "+token+r.marker(), false, "")
	})
	if err != nil {
		return err
	}
	defer st.close()
	session, thread, err := st.waitStarted()
	if err != nil {
		return err
	}
	ev, err := st.waitCustom("ask_user_question")
	if err != nil {
		return err
	}
	if ev.Value.QuestionID == "" {
		return fmt.Errorf("the question event names no question_id")
	}
	code, raw, err := r.call(http.MethodPost, "/questions/"+ev.Value.QuestionID+"/answer",
		map[string]any{"selections": []any{map[string]any{"labels": []any{"Postgres"}}}})
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("answer: status %d %s", code, brief(raw))
	}
	if err := st.waitFinished(); err != nil {
		return err
	}
	r.session, r.thread = session, thread
	if p := resumeProblem(requestsWith(r.up, token)); p != "" {
		return fmt.Errorf("%s", p)
	}
	if err := r.finished(session, run); err != nil {
		return err
	}
	r.res.turn()
	return nil
}

// mixAskReply parks the run on one single-choice question.
func mixAskReply() fakeup.Reply {
	args, _ := json.Marshal(map[string]any{"questions": []any{map[string]any{
		"question": "Which DB?", "header": "Database", "multiSelect": false,
		"options": []any{
			map[string]any{"label": "Postgres", "description": "Relational, open source"},
			map[string]any{"label": "MySQL", "description": "Relational, widely hosted"}}}}})
	return fakeup.Reply{Calls: []fakeup.Call{{Name: "AskUserQuestion", Args: string(args)}}}
}

func (r *mixRunner) marker() string { return " " + fakeup.Marker(r.lane) }

// openOnce sends one native chat admission request. A nil stream with a
// receipt means the branch's writer key was still held and the message queued
// for a wake.
func (r *mixRunner) openOnce(path string, body func(run string) map[string]any) (*mixStream, *mixQueued, string, error) {
	run := runID()
	st, q, err := openMixStream(r.ctx, r.p, path, body(run))
	return st, q, run, err
}

// openRun starts a run and retries when the branch's writer key is still
// held from the run before it: the server queues the message (queued: true),
// so the queued turn is withdrawn via DELETE /inbox/{item} and the request
// tried again under a new admit key. The queue's own path is send-now's to
// exercise.
func (r *mixRunner) openRun(path string, body func(run string) map[string]any) (*mixStream, string, error) {
	deadline := time.Now().Add(mixWait)
	for {
		run := runID()
		st, q, err := openMixStream(r.ctx, r.p, path, body(run))
		if err != nil {
			return nil, "", err
		}
		if q == nil {
			return st, run, nil
		}
		code, raw, err := r.call(http.MethodDelete, "/inbox/"+q.Item, nil)
		if err != nil {
			return nil, "", err
		}
		if code != http.StatusOK && code != http.StatusNoContent {
			return nil, "", fmt.Errorf("withdraw the queued turn: status %d %s", code, brief(raw))
		}
		if time.Now().After(deadline) {
			return nil, "", fmt.Errorf("the branch stayed held after the run before it for %s", mixWait)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (r *mixRunner) call(method, path string, body any) (int, []byte, error) {
	return mixCall(r.ctx, r.p, method, path, body)
}

// waitGate waits for the scripted reply holding at gate to be the one the
// model call reached.
func (r *mixRunner) waitGate(gate string) error {
	ch, err := r.up.Reached(gate)
	if err != nil {
		return err
	}
	select {
	case <-ch:
		return nil
	case <-time.After(mixWait):
		return fmt.Errorf("the model call never reached gate %s", gate)
	}
}

// terminalStatus is a run status the branch will not leave: the writer key
// the next send needs is released only once its run is recorded this way.
func terminalStatus(status string) bool {
	switch status {
	case "succeeded", "failed", "cancelled", "interrupted":
		return true
	}
	return false
}

// idle waits until the branch is not running and its latest run is terminal,
// so the run before the next action has released its writer key.
func (r *mixRunner) idle(session string) error {
	return r.waitBranch(session, func(b mixBranch) bool {
		return !b.Running && b.LatestRun != nil && terminalStatus(b.LatestRun.Status)
	})
}

// finished waits until the branch's latest run is the one the action sent
// and that run is terminal, so a stopped or finished run has finalized.
func (r *mixRunner) finished(session, run string) error {
	return r.waitBranch(session, func(b mixBranch) bool {
		return !b.Running && b.LatestRun != nil && b.LatestRun.RunID == run && terminalStatus(b.LatestRun.Status)
	})
}

// waitRequests waits until at least n model calls carry token, so a queued
// message's take-over is seen to reach the model before its branch is read
// as idle.
func (r *mixRunner) waitRequests(token string, n int) error {
	deadline := time.Now().Add(mixWait)
	for {
		if requestsWith(r.up, token) >= n {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the turn carrying %s did not reach the model within %s", token, mixWait)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// readableBranches checks the fork left both branches readable: the new
// one exists and the old one was not replaced. The activity projection may
// not show a branch the moment it is created, so history is the proof.
func (r *mixRunner) readableBranches(branches ...string) error {
	for _, b := range branches {
		code, raw, err := r.call(http.MethodGet, "/branches/"+b+"/messages", nil)
		if err != nil {
			return err
		}
		if code != http.StatusOK {
			return fmt.Errorf("branch %s is not readable after the fork: status %d %s", b, code, brief(raw))
		}
	}
	return nil
}

// waitBranch polls the activity list until want holds for session.
func (r *mixRunner) waitBranch(session string, want func(b mixBranch) bool) error {
	deadline := time.Now().Add(mixWait)
	var last mixBranch
	var seen bool
	for {
		b, ok, err := r.branch(session)
		if err != nil {
			return err
		}
		last, seen = b, ok
		if ok && want(b) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("branch %s did not show the expected state within %s (last seen %+v, listed %v)",
				session, mixWait, last, seen)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// waitGone polls the activity list until the branch is no longer there.
func (r *mixRunner) waitGone(session string) error {
	deadline := time.Now().Add(mixWait)
	for {
		_, ok, err := r.branch(session)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("branch %s stayed in the list for %s after the delete", session, mixWait)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// branch reads one branch from the activity snapshot.
func (r *mixRunner) branch(session string) (mixBranch, bool, error) {
	code, raw, err := r.call(http.MethodGet, "/activity/list", nil)
	if err != nil {
		return mixBranch{}, false, err
	}
	if code != http.StatusOK {
		return mixBranch{}, false, fmt.Errorf("activity: status %d %s", code, brief(raw))
	}
	var doc struct {
		Trees map[string]struct {
			Deleted  bool `json:"deleted"`
			Branches []struct {
				BranchID    string  `json:"branch_id"`
				Running     bool    `json:"running"`
				LastMessage string  `json:"last_message"`
				LatestRun   *mixRun `json:"latest_run"`
			} `json:"branches"`
		} `json:"trees"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return mixBranch{}, false, fmt.Errorf("activity: %w", err)
	}
	for _, tree := range doc.Trees {
		if tree.Deleted {
			continue
		}
		for _, b := range tree.Branches {
			if b.BranchID == session {
				return mixBranch{Running: b.Running, LastMessage: b.LastMessage, LatestRun: b.LatestRun}, true, nil
			}
		}
	}
	return mixBranch{}, false, nil
}

// lastReply is the conversation's newest assistant message No, the parent a
// fork grows from.
func (r *mixRunner) lastReply() (int64, error) {
	code, raw, err := r.call(http.MethodGet, "/branches/"+r.session+"/messages", nil)
	if err != nil {
		return 0, err
	}
	if code != http.StatusOK {
		return 0, fmt.Errorf("history: status %d %s", code, brief(raw))
	}
	var doc struct {
		Messages []struct {
			No   int64 `json:"no"`
			Node struct {
				Role string `json:"role"`
			} `json:"node"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return 0, fmt.Errorf("history: %w", err)
	}
	for i := len(doc.Messages) - 1; i >= 0; i-- {
		if doc.Messages[i].Node.Role == "assistant" && doc.Messages[i].No != 0 {
			return doc.Messages[i].No, nil
		}
	}
	return 0, fmt.Errorf("branch %s has no reply to fork from", r.session)
}

// mixStream is one chat stream read by the action that opened it.
type mixStream struct {
	body    io.ReadCloser
	cancel  context.CancelFunc
	started chan struct{}
	customs chan mixEvent
	done    chan mixDone

	startOnce   sync.Once
	customsOnce sync.Once
	mu          sync.Mutex
	session     string
	thread      string
}

type mixEvent struct {
	Type      string `json:"type"`
	SessionID string `json:"sessionId"`
	ThreadID  string `json:"threadId"`
	Name      string `json:"name"`
	Code      string `json:"code"`
	Value     struct {
		QuestionID string `json:"question_id"`
		ToolCallID string `json:"tool_call_id"`
	} `json:"value"`
}

type mixDone struct {
	finished bool
	code     string
	err      error
}

// mixQueued is the queued 202 receipt of a message queued because the
// branch's writer key is still held from the run before it.
type mixQueued struct {
	Item   string
	Branch string
	Tree   string
}

func openMixStream(ctx context.Context, p *proc, path string, body map[string]any) (*mixStream, *mixQueued, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, nil, err
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, p.api+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	p.auth(req)
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	admitRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		return nil, nil, fmt.Errorf("admit %s: status %d %s", path, resp.StatusCode, brief(admitRaw))
	}
	var admitted admitResp
	if err := json.Unmarshal(admitRaw, &admitted); err != nil || admitted.Branch == "" {
		return nil, nil, fmt.Errorf("admit %s: bad receipt %s", path, brief(admitRaw))
	}
	if admitted.Queued {
		if admitted.Item == "" {
			return nil, nil, fmt.Errorf("admit %s: queued receipt without item %s", path, brief(admitRaw))
		}
		return nil, &mixQueued{Item: admitted.Item, Branch: admitted.Branch, Tree: admitted.Tree}, nil
	}
	if admitted.Run == "" {
		return nil, nil, fmt.Errorf("admit %s: missing run id in %s", path, brief(admitRaw))
	}
	streamCtx, cancel := context.WithCancel(ctx)
	sreq, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, p.api+"/branches/"+admitted.Branch+"/events?run="+admitted.Run, nil)
	sreq.Header.Set("Accept", "text/event-stream")
	p.auth(sreq)
	sresp, err := client.Do(sreq)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	if sresp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(sresp.Body)
		sresp.Body.Close()
		cancel()
		return nil, nil, fmt.Errorf("events: status %d %s", sresp.StatusCode, brief(b))
	}
	st := &mixStream{body: sresp.Body, cancel: cancel, started: make(chan struct{}),
		customs: make(chan mixEvent, 8), done: make(chan mixDone, 1)}
	go st.read()
	return st, nil, nil
}

func (st *mixStream) read() {
	var done mixDone
	sent := false
	err := readSSE(st.body, func(data []byte) bool {
		var ev mixEvent
		if json.Unmarshal(data, &ev) != nil {
			return true
		}
		switch ev.Type {
		case "RUN_STARTED":
			st.mu.Lock()
			if ev.SessionID != "" {
				st.session = ev.SessionID
			}
			if ev.ThreadID != "" {
				st.thread = ev.ThreadID
			}
			st.mu.Unlock()
			st.startOnce.Do(func() { close(st.started) })
		case "CUSTOM":
			select {
			case st.customs <- ev:
			default: // only a question has a consumer; never block the reader
			}
		case "RUN_FINISHED":
			done.finished = true
			sent = true
			st.done <- done
			return false
		case "RUN_ERROR":
			done.code = ev.Code
			sent = true
			st.done <- done
			return false
		}
		return true
	})
	if !sent {
		done.err = fmt.Errorf("stream ended without a terminal event: %v", err)
		st.done <- done
	}
	st.startOnce.Do(func() { close(st.started) })
	st.customsOnce.Do(func() { close(st.customs) })
}

func (st *mixStream) close() {
	st.cancel()
	_ = st.body.Close()
}

func (st *mixStream) waitStarted() (string, string, error) {
	select {
	case <-st.started:
		st.mu.Lock()
		defer st.mu.Unlock()
		if st.session == "" {
			return "", "", fmt.Errorf("the stream ended before RUN_STARTED")
		}
		return st.session, st.thread, nil
	case <-time.After(mixWait):
		return "", "", fmt.Errorf("no RUN_STARTED within %s", mixWait)
	}
}

func (st *mixStream) waitFinished() error {
	d := st.waitEnd()
	if d.err != nil {
		return d.err
	}
	if !d.finished {
		return fmt.Errorf("the run ended with %s", d.code)
	}
	return nil
}

// waitEnd waits for the stream to end, however it ended; only a timeout is
// an error, so a stopped or taken-over run counts as ended.
func (st *mixStream) waitEnd() mixDone {
	select {
	case d := <-st.done:
		return d
	case <-time.After(mixWait):
		return mixDone{err: fmt.Errorf("the stream did not end within %s", mixWait)}
	}
}

func (st *mixStream) waitCustom(name string) (mixEvent, error) {
	deadline := time.After(mixWait)
	for {
		select {
		case ev, ok := <-st.customs:
			if !ok {
				return mixEvent{}, fmt.Errorf("the stream ended before the %s event", name)
			}
			if ev.Type == "CUSTOM" && ev.Name == name {
				return ev, nil
			}
		case <-deadline:
			return mixEvent{}, fmt.Errorf("no %s event within %s", name, mixWait)
		}
	}
}

func mixCall(ctx context.Context, p *proc, method, path string, body any) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.api+path, rd)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	p.auth(req)
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, err
}

// requestsWith counts the upstream requests whose conversation carries
// token: one request per model call of a turn that names it.
func requestsWith(up *fakeup.Server, token string) int {
	n := 0
	for _, req := range up.Requests() {
		for _, m := range req.Messages {
			if strings.Contains(m.Text, token) {
				n++
				break
			}
		}
	}
	return n
}

func brief(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	if len(s) > 160 {
		s = s[:160]
	}
	return s
}
