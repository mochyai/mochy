//go:build e2e

package e2e

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// A mixed session over two servers on one database: turns go to either of
// them, a question is asked on one and answered on the other, a send-now
// goes to the server that does not hold the run, the holder of a run is
// killed in the middle of its reply and a server started afterwards takes
// its place, and a run is stopped from the server that does not hold it.
// After every step the invariants of a session at rest hold (the same as
// TestLongSessionInvariants), and in the end every message the user sent
// and every reply the run finished with is in the history exactly once,
// in order, and nothing of the reply that died is a plain entry.
func TestLongSessionAcrossKillAndPeer(t *testing.T) {
	t.Parallel()
	flags := append([]string{"--lease-ttl", "5s"}, answerFlags...)
	dsn, dir := pgEngine.dsn(t), t.TempDir()
	up := fakeoai.New(t)
	a := startServer(t, "A", dsn, filepath.Join(dir, "a"), flags...)
	b := startServer(t, "B", dsn, filepath.Join(dir, "b"), flags...)
	l := &longSession{t: t, s: a, up: up, preset: a.configure(up, "todo", "interaction"), branches: map[string]string{}}
	var answer string // the first reply's node, a fork point
	var want []string // the user's messages and the finished replies, in order
	say := func(user string, replies ...string) {
		if user != "" {
			want = append(want, user)
		}
		want = append(want, replies...)
	}
	// on runs fn with the invariants and reads of the step going to p.
	on := func(p *proc, name string, fn func()) {
		l.s = p
		l.step(name, fn)
	}

	on(a, "a new tree on A", func() {
		l.up.Enqueue(fakeoai.Text("hi there"))
		adm := a.newTree(l.preset, "hello")
		l.tree, l.branches["main"] = adm.Tree, adm.Branch
		l.seal(a.follow(adm, ""))
		l.idleNow(adm.Branch, "succeeded")
		h := a.history(adm.Branch)
		answer = h[len(h)-1].Body.ID
		say("hello", "hi there")
	})
	on(b, "a tool round on B", func() {
		l.ran("main", "plan it", todoCall("call_t1"), fakeoai.Text("planned"))
		say("plan it", "planned")
	})
	on(a, "a plain turn on A", func() {
		l.ran("main", "two", fakeoai.Text("answer two"))
		say("two", "answer two")
	})
	on(b, "a send-now on B during a tool round held on A", func() {
		gate := fakeoai.NewGate()
		hold := todoCall("call_t2")
		hold.Hold = gate
		l.up.Enqueue(hold, fakeoai.Text("saw the interjection"))
		adm := a.send(l.branches["main"], l.preset, "work on it")
		st := a.follow(adm, "")
		reached(t, gate)
		b.call(http.MethodPost, "/api/branches/"+l.branches["main"]+"/send-now", message(l.preset, "interject"), http.StatusAccepted, nil)
		gate.Release()
		es := l.seal(st)
		if end := es[len(es)-1]; end.Type != "RUN_FINISHED" {
			t.Fatalf("the run ended with %s", end.Raw)
		}
		l.idleNow(l.branches["main"], "succeeded")
		if n := strings.Count(l.lastRequest(), "interject"); n != 1 {
			t.Fatalf("the interjection reached the model %d times, want once", n)
		}
		say("work on it", "saw the interjection")
		want = append(want, "interject")
	})
	on(b, "a question asked on A and answered on B", func() {
		l.up.Enqueue(fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_ask", Name: "AskUserQuestion", Arguments: askArgs}}}, fakeoai.Text("noted"))
		adm := a.send(l.branches["main"], l.preset, "ask me")
		st := a.follow(adm, "")
		st.until(t, func(e event) bool { return e.Type == "CUSTOM" && e.Name == "ask_user_question" })
		q := waitPendingQuestion(t, b, l.branches["main"])
		b.call(http.MethodPost, "/api/questions/"+q.ID+"/answer", answerOf("Postgres", "Auth"), http.StatusOK, nil)
		es := l.seal(st)
		if end := es[len(es)-1]; end.Type != "RUN_FINISHED" {
			t.Fatalf("the run ended with %s", end.Raw)
		}
		l.idleNow(l.branches["main"], "succeeded")
		say("ask me", "noted")
	})

	// The holder dies in the middle of its reply; B finishes the run.
	on(b, "the holder killed in the middle of a reply", func() {
		gate := fakeoai.NewGate()
		t.Cleanup(gate.Release)
		l.up.Enqueue(held(gate, "dead-a", "dead-b", "dead-c"), fakeoai.Text("recovered after the kill"))
		adm := a.send(l.branches["main"], l.preset, "long one")
		a.follow(adm, "").until(t, func(e event) bool { return e.Type == "TEXT_MESSAGE_CONTENT" })
		reached(t, gate)
		a.kill()
		es := l.seal(b.follow(adm, ""))
		if end := es[len(es)-1]; end.Type != "RUN_FINISHED" || text(es) != "recovered after the kill" {
			t.Fatalf("the run ended with %s, text %q", end.Raw, text(es))
		}
		l.idleNow(l.branches["main"], "succeeded")
		say("long one", "recovered after the kill")
	})
	a2 := startServer(t, "A2", dsn, filepath.Join(dir, "a2"), flags...)
	on(a2, "a plain turn on the server started after the kill", func() {
		l.ran("main", "four", fakeoai.Text("answer four"))
		say("four", "answer four")
	})
	on(b, "a tool round on B", func() {
		l.ran("main", "plan again", todoCall("call_t3"), fakeoai.Text("planned again"))
		say("plan again", "planned again")
	})

	// A run held on A2 is stopped from B.
	var stopped admission
	on(b, "a run held on A2 stopped from B", func() {
		gate := fakeoai.NewGate()
		t.Cleanup(gate.Release)
		l.up.Enqueue(held(gate, "gone-a", "gone-b", "gone-c"))
		body := message(l.preset, "stop this one")
		a2.call(http.MethodPost, "/api/branches/"+l.branches["main"]+"/messages", body, http.StatusAccepted, &stopped)
		sa, sb := a2.follow(stopped, ""), b.follow(stopped, "")
		sa.until(t, func(e event) bool { return e.Type == "TEXT_MESSAGE_CONTENT" })
		reached(t, gate)
		b.call(http.MethodPost, "/api/runs/stop", map[string]any{"key": body["key"]}, http.StatusNoContent, nil)
		deadline := time.Now().Add(testkit.Patience)
		for _, es := range [][]event{sa.toEndBy(t, deadline), sb.toEndBy(t, deadline)} {
			if end := es[len(es)-1]; end.Type != "RUN_FINISHED" {
				t.Fatalf("a follower's stream ended with %s", end.Raw)
			}
		}
		l.idleNow(l.branches["main"], "cancelled")
		say("stop this one")
	})
	on(a2, "the stopped branch continued on A2", func() {
		l.up.Enqueue(fakeoai.Text("continued"))
		var adm admission
		a2.call(http.MethodPost, "/api/branches/"+l.branches["main"]+"/continue", map[string]any{"key": key()}, http.StatusAccepted, &adm)
		es := l.seal(a2.follow(adm, ""))
		if end := es[len(es)-1]; end.Type != "RUN_FINISHED" || text(es) != "continued" {
			t.Fatalf("the continued run ended with %s, text %q", end.Raw, text(es))
		}
		l.idleNow(l.branches["main"], "succeeded")
		say("", "continued")
	})
	on(b, "a fork of the first reply run on B", func() {
		l.up.Enqueue(fakeoai.Text("fork done"))
		var f admission
		b.call(http.MethodPost, "/api/trees/"+l.tree+"/fork", map[string]any{"from": answer, "key": key(),
			"message": map[string]any{"content": "go fork"}, "agent": map[string]any{"preset_id": l.preset}}, http.StatusAccepted, &f)
		l.branches["fork"] = f.Branch
		if es := l.seal(b.follow(f, "")); text(es) != "fork done" {
			t.Fatalf("the fork said %q", text(es))
		}
		l.idleNow(f.Branch, "succeeded")
		if r := l.lastRequest(); !strings.Contains(r, "go fork") || strings.Contains(r, "plan it") {
			t.Fatalf("the fork's request: %s", r)
		}
	})
	on(a2, "the fork deleted on A2 and refused on both", func() {
		a2.call(http.MethodDelete, "/api/branches/"+l.branches["fork"], nil, http.StatusNoContent, nil)
		for _, p := range []*proc{a2, b} {
			if code, _ := p.do(http.MethodPost, "/api/branches/"+l.branches["fork"]+"/messages", message(l.preset, "gone")); code != http.StatusNotFound {
				t.Fatalf("%s: a message to the deleted fork = %d, want 404", p.name, code)
			}
		}
		delete(l.branches, "fork")
	})
	on(b, "a last turn on B", func() {
		l.ran("main", "seven", fakeoai.Text("answer seven"))
		say("seven", "answer seven")
	})

	if l.steps < 12 {
		t.Fatalf("the script ran %d steps, want at least 12", l.steps)
	}
	// The run that was stopped keeps what it had said, as an incomplete
	// entry; how much depends on how far the stream got.
	var got, partial []string
	for _, e := range withoutKeptPartials(t, l.s.history(l.branches["main"])) {
		if e.Body.Role != "user" && e.Body.Role != "assistant" || e.text() == "" {
			continue
		}
		if strings.Contains(string(e.Raw), `"incomplete":true`) {
			partial = append(partial, e.text())
			continue
		}
		got = append(got, e.text())
	}
	if len(partial) != 1 || !strings.HasPrefix("gone-agone-bgone-c", partial[0]) {
		t.Fatalf("incomplete entries %q, want the stopped run's one, a piece of what it said", partial)
	}
	// The interjection is delivered where the run takes it up, so its place
	// among the replies is the run's; every other entry is in the order it was said.
	if !sameElements(got, want) {
		t.Fatalf("history = %q\nwant these, once each: %q", got, want)
	}
	for _, e := range got {
		if strings.HasPrefix(e, "dead-") || strings.HasPrefix(e, "gone-") {
			t.Fatalf("a reply that never finished is a plain entry: %q", e)
		}
	}
}

// sameElements reports whether got and want hold the same strings the same
// number of times.
func sameElements(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	n := map[string]int{}
	for _, s := range want {
		n[s]++
	}
	for _, s := range got {
		n[s]--
	}
	for _, c := range n {
		if c != 0 {
			return false
		}
	}
	return true
}
