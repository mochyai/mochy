//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// askArgs are the old AskUserQuestion arguments of S8.
const askArgs = `{"questions":[` +
	`{"question":"Which DB?","header":"Database","multiSelect":false,"options":[` +
	`{"label":"Postgres","description":"Relational, open source"},{"label":"MySQL","description":"Relational, widely hosted"}]},` +
	`{"question":"Which features?","header":"Features","multiSelect":true,"options":[` +
	`{"label":"Auth","description":"Sign-in and accounts"},{"label":"Billing","description":"Plans and invoices"}]}]}`

// askStatus is the value of one ask_user_question event or pending question row.
type askStatus struct {
	ID          string `json:"id"`
	ToolCallID  string `json:"tool_call_id"`
	Status      string `json:"status"`
	ExpiresInMS *int64 `json:"expires_in_ms"`
}

func askStatuses(t *testing.T, es []event) []askStatus {
	t.Helper()
	var out []askStatus
	for _, e := range es {
		if e.Type != "CUSTOM" || e.Name != "ask_user_question" {
			continue
		}
		var v askStatus
		if err := json.Unmarshal(e.Value, &v); err != nil {
			t.Fatalf("ask_user_question %s: %v", e.Raw, err)
		}
		out = append(out, v)
	}
	return out
}

// askScenario starts a server whose model asks AskUserQuestion, then
// answers "Postgres with auth and billing"; it returns the server, the
// admission and the stream up to the pending question.
func askScenario(t *testing.T, eng engine, extra ...string) (*proc, *fakeoai.Server, admission, *stream, askStatus) {
	return askOn(t, "server", eng.dsn(t), filepath.Join(t.TempDir(), "state"), extra...)
}

// askOn is askScenario on a server named name over dsn and stateDir.
func askOn(t *testing.T, name, dsn, stateDir string, extra ...string) (*proc, *fakeoai.Server, admission, *stream, askStatus) {
	up := fakeoai.New(t,
		fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_ask", Name: "AskUserQuestion", Arguments: askArgs}}},
		fakeoai.Text("noted"))
	s := startServer(t, name, dsn, stateDir, extra...)
	adm := s.newTree(s.configure(up, "interaction"), "start a project")
	st := s.follow(adm, "")
	es := st.until(t, func(e event) bool { return e.Type == "CUSTOM" && e.Name == "ask_user_question" })
	asks := askStatuses(t, es)
	if len(asks) != 1 || asks[0].Status != "pending" || asks[0].ToolCallID != "call_ask" || asks[0].ExpiresInMS == nil {
		t.Fatalf("first question event %+v", asks)
	}
	return s, up, adm, st, asks[0]
}

// lastToolMessage is the content of the last tool message of an upstream
// request body.
func lastToolMessage(t *testing.T, body []byte) string {
	t.Helper()
	var req struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatal(err)
	}
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "tool" {
			return req.Messages[i].Content
		}
	}
	t.Fatalf("no tool message in %s", body)
	return ""
}

// cardStatus is the ask_user_question card on the history's result of
// call, "" when there is none.
func cardStatus(t *testing.T, history []entry) string {
	t.Helper()
	for _, e := range history {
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
		return d.Body.Display.Ask.Status
	}
	return ""
}

// The answer posted through the native question route reaches the model's
// next request, the stream shows pending then answered, and history's card
// is answered.
func TestAskUserAnswerResumesModel(t *testing.T) {
	t.Parallel()
	for _, eng := range []engine{sqliteEngine, pgEngine} {
		t.Run(eng.name, func(t *testing.T) {
			s, up, adm, st, ask := askScenario(t, eng)
			listPath := "/api/branches/" + adm.Branch + "/questions"
			var pending struct {
				Questions []askStatus `json:"questions"`
			}
			eventually(t, "the pending question", func() bool {
				s.call(http.MethodGet, listPath, nil, http.StatusOK, &pending)
				return len(pending.Questions) == 1
			})
			q := pending.Questions[0]
			if q.ID == "" || q.ToolCallID != ask.ToolCallID || q.Status != "pending" {
				t.Fatalf("pending %+v", pending.Questions)
			}
			s.call(http.MethodPost, "/api/questions/"+q.ID+"/presence",
				map[string]any{"client": "e2e-tab", "watching": true, "seq": 1}, http.StatusNoContent, nil)
			answers := map[string]any{"selections": []any{
				map[string]any{"labels": []string{"MySQL"}},
				map[string]any{"labels": []string{"Auth", "Billing"}}}}
			var got struct {
				Outcome struct {
					Kind string `json:"kind"`
				} `json:"outcome"`
			}
			s.call(http.MethodPost, "/api/questions/"+q.ID+"/answer", answers, http.StatusOK, &got)
			if got.Outcome.Kind != "answered" {
				t.Fatalf("answer = %+v", got)
			}
			if code, _ := s.do(http.MethodPost, "/api/questions/"+q.ID+"/answer", answers); code != http.StatusConflict {
				t.Fatalf("second answer = %d, want 409", code)
			}
			es := st.toEnd(t)
			h := s.checkCompleted(adm, es, "noted")
			// A reader may see the pending frame again when the stream is
			// reread; the statuses go pending, then answered, and end there.
			asks := askStatuses(t, es)
			if len(asks) == 0 || asks[len(asks)-1].Status != "answered" {
				t.Fatalf("question events after the park %+v, want answered last", asks)
			}
			for _, a := range asks[:len(asks)-1] {
				if a.Status != "pending" {
					t.Fatalf("question events %+v, want pending before answered", asks)
				}
			}
			reqs := up.Requests()
			if len(reqs) != 2 {
				t.Fatalf("upstream calls = %d, want 2", len(reqs))
			}
			tool := lastToolMessage(t, reqs[1].Body)
			for _, want := range []string{`"Which DB?"="MySQL"`, `"Which features?"="Auth, Billing"`} {
				if !strings.Contains(tool, want) {
					t.Fatalf("second request's tool message %q lacks %s", tool, want)
				}
			}
			if got := cardStatus(t, h); got != "answered" {
				t.Fatalf("history card %q, want answered", got)
			}
			s.call(http.MethodGet, listPath, nil, http.StatusOK, &pending)
			if len(pending.Questions) != 0 {
				t.Fatalf("still pending %+v", pending.Questions)
			}
		})
	}
}

// Row 31: with a 150ms away timeout and nobody watching, the question
// times out; the model reads that the user was away and the card says
// timed_out.
func TestAskUserAwayTimesOut(t *testing.T) {
	t.Parallel()
	for _, eng := range []engine{sqliteEngine, pgEngine} {
		t.Run(eng.name, func(t *testing.T) {
			s, up, adm, st, _ := askScenario(t, eng, "--ask-away-timeout", (150 * time.Millisecond).String())
			es := st.toEnd(t)
			if asks := askStatuses(t, es); len(asks) == 0 || asks[len(asks)-1].Status != "timed_out" {
				t.Fatalf("question events %+v, want timed_out last", asks)
			}
			reqs := up.Requests()
			if len(reqs) != 2 {
				t.Fatalf("upstream calls = %d, want 2", len(reqs))
			}
			tool := lastToolMessage(t, reqs[1].Body)
			if !strings.Contains(tool, "No response: the user was away") || strings.Contains(tool, "User has answered") {
				t.Fatalf("timed-out tool message %q", tool)
			}
			checkTimeoutReply(t, s, adm, es)
		})
	}
}

func checkTimeoutReply(t *testing.T, s *proc, adm admission, es []event) {
	t.Helper()
	h := s.checkCompleted(adm, es, "noted")
	if got := cardStatus(t, h); got != "timed_out" {
		t.Fatalf("history card %q, want timed_out", got)
	}
	if n := pendingQuestions(t, s, adm.Branch); n != 0 {
		t.Fatalf("%d questions still pending after timeout", n)
	}
}
