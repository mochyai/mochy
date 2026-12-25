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

// reportPresence sends one client's report on a question.
func reportPresence(t *testing.T, s *proc, questionID, client string, watching bool, seq int64) {
	t.Helper()
	s.call(http.MethodPost, "/api/questions/"+questionID+"/presence",
		map[string]any{"client": client, "watching": watching, "seq": seq}, http.StatusNoContent, nil)
}

// pendingQuestion is the one question branch lists as pending; it fails the
// test when there is none.
func pendingQuestion(t *testing.T, s *proc, branch string) askStatus {
	t.Helper()
	var out struct {
		Questions []askStatus `json:"questions"`
	}
	s.call(http.MethodGet, "/api/branches/"+branch+"/questions", nil, http.StatusOK, &out)
	if len(out.Questions) != 1 {
		t.Fatalf("%s lists %d pending questions, want 1", s.name, len(out.Questions))
	}
	return out.Questions[0]
}

// askPending accepts the pending ask_user_question event of call.
func askPending(call string) func(event) bool {
	return func(e event) bool {
		var v askStatus
		if e.Type != "CUSTOM" || e.Name != "ask_user_question" {
			return false
		}
		if err := json.Unmarshal(e.Value, &v); err != nil {
			return false
		}
		return v.Status == "pending" && v.ToolCallID == call
	}
}

// askLast is the last ask_user_question event of call in es.
func askLast(t *testing.T, es []event, call string) askStatus {
	t.Helper()
	var last askStatus
	found := false
	for _, e := range es {
		var v askStatus
		if e.Type != "CUSTOM" || e.Name != "ask_user_question" {
			continue
		}
		if err := json.Unmarshal(e.Value, &v); err != nil {
			t.Fatalf("ask_user_question %s: %v", e.Raw, err)
		}
		if v.ToolCallID == call {
			last, found = v, true
		}
	}
	if !found {
		t.Fatalf("no ask_user_question event for %s in %s", call, types(es))
	}
	return last
}

// cardStatuses are the ask_user_question cards of the history's tool results,
// in history order.
func cardStatuses(t *testing.T, s *proc, branch string) []string {
	t.Helper()
	var out []string
	for _, e := range s.history(branch) {
		if e.Body.Role != "tool" {
			continue
		}
		var d struct {
			Body struct {
				Display struct {
					Ask struct {
						Status string `json:"status"`
					} `json:"ask_user_question"`
				} `json:"display"`
			} `json:"body"`
		}
		if err := json.Unmarshal(e.Raw, &d); err != nil {
			t.Fatal(err)
		}
		if d.Body.Display.Ask.Status != "" {
			out = append(out, d.Body.Display.Ask.Status)
		}
	}
	return out
}

// A question outlives the process that asked it: two devices watch it, one
// leaves, the process restarts, and the other device answers it after the
// restart. The model asks again; a send-now replaces that second question
// and the run goes on with the sent message. The history keeps one card
// answered and the other superseded.
func TestAskLifecycleAcrossRestartAndSendNow(t *testing.T) {
	t.Parallel()
	for _, eng := range []engine{sqliteEngine, pgEngine} {
		t.Run(eng.name, func(t *testing.T) {
			askLifecycle(t, eng.dsn(t))
		})
	}
}

// askLifecycle is TestAskLifecycleAcrossRestartAndSendNow over dsn.
func askLifecycle(t *testing.T, dsn string) {
	dir := t.TempDir()
	up := fakeoai.New(t,
		fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_ask1", Name: "AskUserQuestion", Arguments: askArgs}}},
		fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_ask2", Name: "AskUserQuestion", Arguments: askArgs}}},
		fakeoai.Text("used the new request"))
	a := startServer(t, "A", dsn, filepath.Join(dir, "a"), answerFlags...)
	preset := a.configure(up, "interaction")
	adm := a.newTree(preset, "start a project")
	st := a.follow(adm, "")
	st.until(t, askPending("call_ask1"))

	// Two devices watch the question. The first leaves; the second still
	// watching keeps the away clock off, so no countdown is shown.
	q1 := waitPendingQuestion(t, a, adm.Branch)
	reportPresence(t, a, q1.ID, "device-a", true, 1)
	reportPresence(t, a, q1.ID, "device-b", true, 1)
	reportPresence(t, a, q1.ID, "device-a", false, 2)
	if q := pendingQuestion(t, a, adm.Branch); q.ToolCallID != "call_ask1" || q.ExpiresInMS != nil {
		t.Fatalf("pending question %+v: the watching device must hold the countdown off", q)
	}

	// The process that asked goes away; the next one finds the question.
	st.close()
	a.terminate()
	b := startServer(t, "B", dsn, filepath.Join(dir, "b"), answerFlags...)
	q1b := waitPendingQuestion(t, b, adm.Branch)

	// Device B answers the first question on the new process; the run goes
	// on and asks a second one.
	next := b.follow(adm, "")
	b.call(http.MethodPost, "/api/questions/"+q1b.ID+"/answer",
		answerOf("Postgres", "Auth"), http.StatusOK, nil)
	es := next.until(t, askPending("call_ask2"))
	if got := askLast(t, es, "call_ask1").Status; got != "answered" {
		t.Fatalf("the first question ended %q, want answered", got)
	}

	// A send-now on the parked run replaces the second question with the
	// message, and the run finishes with that message.
	b.call(http.MethodPost, "/api/branches/"+adm.Branch+"/send-now",
		message(preset, "never mind, use SQLite"), http.StatusAccepted, nil)
	es = append(es, next.toEnd(t)...)
	if end := es[len(es)-1]; end.Type != "RUN_FINISHED" || text(es) != "used the new request" {
		t.Fatalf("the run ended with %s, text %q", end.Raw, text(es))
	}
	if got := askLast(t, es, "call_ask2").Status; got != "superseded" {
		t.Fatalf("the second question ended %q, want superseded", got)
	}
	if got := cardStatuses(t, b, adm.Branch); len(got) != 2 || got[0] != "answered" || got[1] != "superseded" {
		t.Fatalf("history cards %v, want answered then superseded", got)
	}
	if n := pendingQuestions(t, b, adm.Branch); n != 0 {
		t.Fatalf("%d questions still pending", n)
	}

	reqs := up.ChatRequests()
	if len(reqs) != 3 {
		t.Fatalf("upstream calls = %d, want 3: the two questions and the reply after the send-now", len(reqs))
	}
	if tool := lastToolMessage(t, reqs[1].Body); !strings.Contains(tool, `"Which DB?"="Postgres"`) {
		t.Fatalf("the second call did not read the answer: %q", tool)
	}
	last := reqs[2].Body
	if tool := lastToolMessage(t, last); !strings.Contains(tool, "sent a new message instead of answering") {
		t.Fatalf("the third call's tool result %q, want the superseded question", tool)
	}
	if !strings.Contains(string(last), "never mind, use SQLite") {
		t.Fatalf("the third call did not carry the sent message: %s", last)
	}
}
