//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// longSession is one tree driven through a mixed script on one server.
// Every step ends with the invariants of a session at rest.
type longSession struct {
	t        *testing.T
	s        *proc
	up       *fakeoai.Server
	preset   string
	tree     string
	branches map[string]string // live branches by name
	steps    int
}

// step runs fn and then checks the invariants.
func (l *longSession) step(name string, fn func()) {
	l.t.Helper()
	l.t.Logf("step %d: %s", l.steps+1, name)
	fn()
	l.steps++
	l.invariants(name)
}

// seal reads st to its terminal event, requires exactly one and nothing
// after it, and returns the events.
func (l *longSession) seal(st *stream) []event {
	l.t.Helper()
	es := st.toEnd(l.t)
	st.requireEOF(l.t)
	return es
}

// idleNow requires the list, read the moment the stream ended, to show
// branch idle with its latest run in the given status: the run's end and
// its list entry are one commit.
func (l *longSession) idleNow(branch, latest string) {
	l.t.Helper()
	b, ok := l.s.activity()[branch]
	if !ok || b.Running || b.ActiveRun != nil || b.Status != "idle" || b.LatestRun == nil || b.LatestRun.Status != latest {
		l.t.Fatalf("the list at the moment the run ended: %+v, want idle with the latest run %s", b, latest)
	}
}

// ran sends text to branch with replies scripted, follows the run to its
// end and returns its events; the run must finish.
func (l *longSession) ran(branch, text string, replies ...fakeoai.Reply) []event {
	l.t.Helper()
	l.up.Enqueue(replies...)
	adm := l.s.send(l.branches[branch], l.preset, text)
	es := l.seal(l.s.follow(adm, ""))
	if end := es[len(es)-1]; end.Type != "RUN_FINISHED" {
		l.t.Fatalf("%s: the run ended with %s", text, end.Raw)
	}
	l.idleNow(l.branches[branch], "succeeded")
	return es
}

// invariants are the facts of a session at rest, after every step.
func (l *longSession) invariants(after string) {
	l.t.Helper()
	var act struct {
		Runs []struct {
			Branch string `json:"branch"`
		} `json:"runs"`
	}
	l.s.call(http.MethodGet, "/api/runs/active", nil, http.StatusOK, &act)
	if len(act.Runs) != 0 {
		l.t.Fatalf("after %q: %d runs still active", after, len(act.Runs))
	}
	listed := l.s.activity()
	for name, id := range l.branches {
		if b := listed[id]; b.Running || b.ActiveRun != nil {
			l.t.Fatalf("after %q: the list shows %s running: %+v", after, name, b)
		}
		var inbox struct {
			Items []struct {
				Status string `json:"status"`
			} `json:"items"`
		}
		l.s.call(http.MethodGet, "/api/branches/"+id+"/inbox", nil, http.StatusOK, &inbox)
		for _, item := range inbox.Items {
			if item.Status == "queued" {
				l.t.Fatalf("after %q: %s has queued inbox item at rest: %+v", after, name, inbox.Items)
			}
		}
		oneResultPerCall(l.t, l.s, after, name, id)
	}
}

// oneResultPerCall requires every tool call of the branch's history to
// have exactly one result, and every result a call.
func oneResultPerCall(t *testing.T, s *proc, after, name, id string) {
	t.Helper()
	calls, results := map[string]int{}, map[string]int{}
	for _, e := range s.history(id) {
		var n struct {
			Body struct {
				Parts []struct {
					T    string `json:"t"`
					Call string `json:"call"`
				} `json:"parts"`
			} `json:"body"`
		}
		if err := json.Unmarshal(e.Raw, &n); err != nil {
			t.Fatal(err)
		}
		for _, p := range n.Body.Parts {
			switch p.T {
			case "tool_call":
				calls[p.Call]++
			case "tool_result":
				results[p.Call]++
			}
		}
	}
	for c, n := range calls {
		if n != 1 || results[c] != 1 {
			t.Fatalf("after %q: %s: call %s appears %d times with %d results", after, name, c, n, results[c])
		}
	}
	for c := range results {
		if calls[c] != 1 {
			t.Fatalf("after %q: %s: a result for call %s has no call", after, name, c)
		}
	}
}

// lastRequest is the last chat request the upstream got, as text.
func (l *longSession) lastRequest() string {
	chat := l.up.ChatRequests()
	if len(chat) == 0 {
		return ""
	}
	return string(chat[len(chat)-1].Body)
}

func todoCall(id string) fakeoai.Reply {
	return fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: id, Name: "update_plan", Arguments: todoArgs}}}
}

// Release-gate net: a long mixed session on one tree, 25 or more steps on
// both engines: sends, tool rounds, a send-now during a tool round, a
// question answered, a run stopped mid-stream and continued, a regeneration,
// a fork run beside its parent, a deleted branch and the follow-ups. After
// every step no run is active, every branch's inbox is empty, every tool
// call has exactly one result, each stream had one terminal event, the
// list shows nothing running, and at the moment a run's stream ended the
// list already shows its branch idle with that run's status.
func TestLongSessionInvariants(t *testing.T) {
	t.Parallel()
	for _, eng := range []engine{sqliteEngine, pgEngine} {
		t.Run(eng.name, func(t *testing.T) {
			up := fakeoai.New(t)
			s := startServer(t, "server", eng.dsn(t), filepath.Join(t.TempDir(), "state"))
			l := &longSession{t: t, s: s, up: up, preset: s.configure(up, "todo", "interaction"), branches: map[string]string{}}
			l.script()
			if l.steps < 25 {
				t.Fatalf("the script ran %d steps, want at least 25", l.steps)
			}
		})
	}
}

func (l *longSession) script() {
	t, s := l.t, l.s
	var answer string // the first answer's node, a fork point
	l.step("a new tree", func() {
		l.up.Enqueue(fakeoai.Text("hi there"))
		adm := s.newTree(l.preset, "hello")
		l.tree, l.branches["main"] = adm.Tree, adm.Branch
		l.seal(s.follow(adm, ""))
		l.idleNow(adm.Branch, "succeeded")
		h := s.history(adm.Branch)
		answer = h[len(h)-1].Body.ID
	})
	l.step("a tool round", func() {
		es := l.ran("main", "plan it", todoCall("call_t1"), fakeoai.Text("planned"))
		if got := text(es); got != "planned" {
			t.Fatalf("text = %q", got)
		}
	})
	for _, q := range []string{"two", "three", "four", "five"} {
		l.step("a plain turn "+q, func() { l.ran("main", q, fakeoai.Text("answer "+q)) })
	}
	l.step("send-now during a tool round", func() {
		gate := fakeoai.NewGate()
		hold := todoCall("call_t2")
		hold.Hold = gate
		l.up.Enqueue(hold, fakeoai.Text("saw the interjection"))
		adm := s.send(l.branches["main"], l.preset, "work on it")
		st := s.follow(adm, "")
		reached(t, gate)
		var now admission
		s.call(http.MethodPost, "/api/branches/"+l.branches["main"]+"/send-now", message(l.preset, "interject"), http.StatusAccepted, &now)
		gate.Release()
		es := l.seal(st)
		if end := es[len(es)-1]; end.Type != "RUN_FINISHED" {
			t.Fatalf("the run ended with %s", end.Raw)
		}
		l.idleNow(l.branches["main"], "succeeded")
		if n := strings.Count(l.lastRequest(), "interject"); n != 1 {
			t.Fatalf("the interjection reached the model %d times, want once", n)
		}
	})
	l.step("a question answered", func() {
		l.up.Enqueue(fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_ask", Name: "AskUserQuestion", Arguments: askArgs}}}, fakeoai.Text("noted"))
		adm := s.send(l.branches["main"], l.preset, "ask me")
		st := s.follow(adm, "")
		st.until(t, func(e event) bool { return e.Type == "CUSTOM" && e.Name == "ask_user_question" })
		q := waitPendingQuestion(t, s, l.branches["main"])
		s.call(http.MethodPost, "/api/questions/"+q.ID+"/answer", answerOf("Postgres", "Auth"), http.StatusOK, nil)
		es := l.seal(st)
		if end := es[len(es)-1]; end.Type != "RUN_FINISHED" {
			t.Fatalf("the run ended with %s", end.Raw)
		}
		l.idleNow(l.branches["main"], "succeeded")
	})
	l.step("a turn after the question", func() { l.ran("main", "six", fakeoai.Text("answer six")) })
	var stopped admission
	l.step("a run stopped mid-stream", func() {
		gate := fakeoai.NewGate()
		l.up.Enqueue(held(gate, "par", "tial", "ly"))
		body := message(l.preset, "a long one")
		s.call(http.MethodPost, "/api/branches/"+l.branches["main"]+"/messages", body, http.StatusAccepted, &stopped)
		st := s.follow(stopped, "")
		st.until(t, func(e event) bool { return e.Type == "TEXT_MESSAGE_CONTENT" })
		s.call(http.MethodPost, "/api/runs/stop", map[string]any{"key": body["key"]}, http.StatusNoContent, nil)
		l.seal(st)
		l.idleNow(l.branches["main"], "cancelled")
	})
	l.step("the stopped branch continued", func() {
		l.up.Enqueue(fakeoai.Text("continued"))
		var adm admission
		s.call(http.MethodPost, "/api/branches/"+l.branches["main"]+"/continue", map[string]any{"key": key()}, http.StatusAccepted, &adm)
		es := l.seal(s.follow(adm, ""))
		if end := es[len(es)-1]; end.Type != "RUN_FINISHED" {
			t.Fatalf("the continued run ended with %s", end.Raw)
		}
		l.idleNow(l.branches["main"], "succeeded")
	})
	l.step("a turn after the continue", func() { l.ran("main", "seven", fakeoai.Text("answer seven")) })
	l.step("a regeneration", func() {
		l.up.Enqueue(fakeoai.Text("regenerated"))
		var adm admission
		s.call(http.MethodPost, "/api/branches/"+l.branches["main"]+"/regenerate", map[string]any{"key": key()}, http.StatusAccepted, &adm)
		l.branches["regen"] = adm.Branch
		es := l.seal(s.follow(adm, ""))
		if end := es[len(es)-1]; end.Type != "RUN_FINISHED" || text(es) != "regenerated" {
			t.Fatalf("the regeneration ended with %s, text %q", end.Raw, text(es))
		}
		l.idleNow(adm.Branch, "succeeded")
	})
	l.step("a turn on the regenerated branch", func() { l.ran("regen", "eight", fakeoai.Text("answer eight")) })
	l.step("a fork and its parent run at once", func() {
		gm, gf := fakeoai.NewGate(), fakeoai.NewGate()
		l.up.Enqueue(fakeoai.Reply{Content: []string{"main done"}, Hold: gm}, fakeoai.Reply{Content: []string{"fork done"}, Hold: gf})
		before := len(l.up.Requests())
		m := s.send(l.branches["main"], l.preset, "go main")
		reached(t, gm)
		var f admission
		s.call(http.MethodPost, "/api/trees/"+l.tree+"/fork", map[string]any{"from": answer, "key": key(),
			"message": map[string]any{"content": "go fork"}, "agent": map[string]any{"preset_id": l.preset}}, http.StatusAccepted, &f)
		reached(t, gf)
		l.branches["fork"] = f.Branch
		ms, fs := s.follow(m, ""), s.follow(f, "")
		gf.Release()
		gm.Release()
		mes, fes := l.seal(ms), l.seal(fs)
		if text(mes) != "main done" || text(fes) != "fork done" {
			t.Fatalf("texts: main %q, fork %q", text(mes), text(fes))
		}
		reqs := l.up.Requests()[before:]
		if b := string(reqs[0].Body); !strings.Contains(b, "go main") || strings.Contains(b, "go fork") {
			t.Fatalf("the main request saw the fork: %s", b)
		}
		if b := string(reqs[1].Body); !strings.Contains(b, "go fork") || strings.Contains(b, "go main") {
			t.Fatalf("the fork request saw the main branch: %s", b)
		}
		l.idleNow(l.branches["main"], "succeeded")
		l.idleNow(l.branches["fork"], "succeeded")
	})
	l.step("a turn on the fork", func() { l.ran("fork", "nine", fakeoai.Text("answer nine")) })
	l.step("a tool round on the fork", func() { l.ran("fork", "plan the fork", todoCall("call_t3"), fakeoai.Text("fork planned")) })
	l.step("the fork deleted", func() {
		s.call(http.MethodDelete, "/api/branches/"+l.branches["fork"], nil, http.StatusNoContent, nil)
		if _, ok := s.activity()[l.branches["fork"]]; ok {
			t.Fatal("the deleted branch is still in the list")
		}
		if code, _ := s.do(http.MethodPost, "/api/branches/"+l.branches["fork"]+"/messages", message(l.preset, "gone")); code != http.StatusNotFound {
			t.Fatalf("a message to the deleted branch = %d, want 404", code)
		}
		delete(l.branches, "fork")
	})
	l.step("a turn on main after the delete", func() { l.ran("main", "ten", fakeoai.Text("answer ten")) })
	l.step("a turn on the regenerated branch after the delete", func() { l.ran("regen", "eleven", fakeoai.Text("answer eleven")) })
	l.step("a second tool round on main", func() { l.ran("main", "plan again", todoCall("call_t4"), fakeoai.Text("planned again")) })
	l.step("a fork from the root", func() {
		l.up.Enqueue(fakeoai.Text("from the root"))
		var adm admission
		s.call(http.MethodPost, "/api/trees/"+l.tree+"/fork", map[string]any{"from_root": true, "key": key(),
			"message": map[string]any{"content": "start over"}, "agent": map[string]any{"preset_id": l.preset}}, http.StatusAccepted, &adm)
		l.branches["root"] = adm.Branch
		if es := l.seal(s.follow(adm, "")); text(es) != "from the root" {
			t.Fatalf("text = %q", text(es))
		}
		l.idleNow(adm.Branch, "succeeded")
		if got := texts(s.history(adm.Branch)); got != "start over|from the root" {
			t.Fatalf("the root fork's history = %q", got)
		}
	})
	l.step("the same request sent twice", func() {
		l.up.Enqueue(fakeoai.Text("once"))
		body := message(l.preset, "only once")
		var first, again reply
		s.call(http.MethodPost, "/api/branches/"+l.branches["main"]+"/messages", body, http.StatusAccepted, &first)
		l.seal(s.follow(first.admission, ""))
		s.call(http.MethodPost, "/api/branches/"+l.branches["main"]+"/messages", body, http.StatusAccepted, &again)
		if first.Replayed || !again.Replayed || again.Run != first.Run {
			t.Fatalf("first %+v, again %+v: want the same run replayed", first, again)
		}
		if n := strings.Count(l.lastRequest(), "only once"); n != 1 {
			t.Fatalf("the model was sent the message %d times", n)
		}
	})
	l.step("send-now during a tool round on the regenerated branch", func() {
		gate := fakeoai.NewGate()
		hold := todoCall("call_t5")
		hold.Hold = gate
		l.up.Enqueue(hold, fakeoai.Text("saw it too"))
		adm := s.send(l.branches["regen"], l.preset, "work on it too")
		st := s.follow(adm, "")
		reached(t, gate)
		s.call(http.MethodPost, "/api/branches/"+l.branches["regen"]+"/send-now", message(l.preset, "interject again"), http.StatusAccepted, nil)
		gate.Release()
		l.seal(st)
		l.idleNow(l.branches["regen"], "succeeded")
		if n := strings.Count(l.lastRequest(), "interject again"); n != 1 {
			t.Fatalf("the interjection reached the model %d times, want once", n)
		}
	})
	l.step("the root fork deleted twice", func() {
		for range 2 {
			s.call(http.MethodDelete, "/api/branches/"+l.branches["root"], nil, http.StatusNoContent, nil)
		}
		delete(l.branches, "root")
	})
	l.step("a last turn on main", func() { l.ran("main", "twelve", fakeoai.Text("answer twelve")) })
	l.step("a last turn on the regenerated branch", func() { l.ran("regen", "thirteen", fakeoai.Text("answer thirteen")) })
}
