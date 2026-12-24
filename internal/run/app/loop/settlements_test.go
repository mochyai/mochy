package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdata "github.com/mochyai/mochy/internal/inbox/data"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/tool"
)

// TestLoopReaders runs the production SettlementReader on both engines.
func TestLoopReaders(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{inboxdata.Migrations()}, func(t *testing.T, db store.DB) {
		t.Run("Answers", func(t *testing.T) { testAnswers(t, db) })
	})
}

// discard is the fact sink of a test Tx that folds no list.
type discard struct{}

func (discard) Publish(context.Context, inboxapp.Fact) error { return nil }

func newInbox(db store.DB) *inboxdata.Store {
	return inboxdata.New(db)
}

func inboxTx(t *testing.T, db store.DB, in *inboxdata.Store, fn func(context.Context, inboxapp.Repos) error) {
	t.Helper()
	if err := db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error { return fn(ctx, in.Bind(tx, discard{})) }); err != nil {
		t.Fatal(err)
	}
}

// testAnswers: each asked call maps to one settlement, concluded by its
// question execution's result slot; a call that asked nothing is
// omitted.
func testAnswers(t *testing.T, db store.DB) {
	in := newInbox(db)
	const run = kernel.RunID("an-r")
	key := func(o int) loopdomain.CallKey { return loopdomain.CallKey{Node: "an-n", Ordinal: o} }
	ask := func(o int, approval bool) inboxdomain.AskSpec {
		s := inboxdomain.AskSpec{Owner: "o1", Branch: "an-b", RootBranch: "an-b", Run: run, RootRun: run,
			ToolCallID: loopdomain.CallID(key(o)), Policy: inboxdomain.AwayPolicy{AwayTimeout: time.Minute},
			Intent: inboxdomain.AskIntent{Kind: inboxdomain.KindQuestion,
				Prompts: []inboxdomain.Prompt{{Text: "pick", Options: []inboxdomain.Option{{Label: "a"}, {Label: "b"}}}}}}
		if approval {
			s.Intent = inboxdomain.AskIntent{Kind: inboxdomain.KindApproval,
				Subject: &inboxdomain.ApprovalSubject{Kind: inboxdomain.MountMachine, Target: "m1"},
				Approval: &inboxdomain.ApprovalPrompt{Question: "Use m1?", Header: "Computer",
					Options: []inboxdomain.Option{{Label: "Allow"}, {Label: "Deny"}}, Default: "Deny"}}
		}
		return s
	}
	var ids []inboxdomain.QuestionID
	inboxTx(t, db, in, func(ctx context.Context, r inboxapp.Repos) error {
		now := time.Now()
		for o, approval := range []bool{false, false, true, true, true} {
			s := ask(o, approval)
			if o == 4 {
				// Shares call 2's card: it shows none of its own.
				s.Intent.Approval, s.Intent.Shares = nil, string(loopdomain.CallID(key(2)))
			}
			q, _, err := inboxdomain.Ask(inboxdomain.QuestionIDFor(s.Run, s.ToolCallID), s,
				inboxdomain.NewPresence(inboxdomain.PresenceKey{Owner: s.Owner, RootRun: s.RootRun}), now)
			if err != nil {
				return err
			}
			if _, _, err := r.Questions.InsertIfAbsent(ctx, q); err != nil {
				return err
			}
			ids = append(ids, q.ID())
		}
		return nil
	})
	// The question executions' result slots: 0 live, 1 answered, 2
	// approved, 3 interrupted by its run's end (an empty slot).
	slot := func(o inboxdomain.Outcome) execapp.Settlement {
		b, err := json.Marshal(o)
		if err != nil {
			t.Fatal(err)
		}
		return execapp.Settlement{Ended: ended(execdomain.Completed), Result: execdomain.ResultRef{Inline: b}}
	}
	approve := inboxdomain.Approve(inboxdomain.ScopeOnce)
	ex := execResults{
		inboxapp.QuestionExec(ids[0]): {},
		inboxapp.QuestionExec(ids[1]): slot(inboxdomain.Answered(inboxdomain.Answer{Selections: []inboxdomain.Selection{{Labels: []string{"a"}}}})),
		inboxapp.QuestionExec(ids[2]): slot(inboxdomain.Answered(inboxdomain.Answer{Verdict: &approve})),
		inboxapp.QuestionExec(ids[3]): {Ended: ended(execdomain.Interrupted)},
	}
	got, err := app.Settlements{Inbox: inboxapp.NewService(in.Bind, in), Exec: ex}.Answers(t.Context(), run, []loopdomain.CallKey{key(0), key(1), key(2), key(3), key(4), key(5)})
	if err != nil {
		t.Fatal(err)
	}
	byKey := make(map[loopdomain.CallKey]loopdomain.Settlement, len(got))
	for _, s := range got {
		byKey[s.Key] = s
	}
	if len(got) != 5 || len(byKey) != 5 {
		t.Fatalf("Answers = %+v, want one settlement per asked call", got)
	}
	if _, ok := byKey[key(5)]; ok {
		t.Error("a call that asked nothing has a settlement")
	}
	for _, c := range []struct {
		name string
		k    loopdomain.CallKey
		want loopdomain.Settlement
		text string
	}{
		{"pending", key(0), loopdomain.Settlement{Kind: loopdomain.SettleAsked, Intent: loopdomain.IntentQuestion}, ""},
		{"answered", key(1), loopdomain.Settlement{Kind: loopdomain.SettleAnswer, Intent: loopdomain.IntentQuestion,
			Child: inboxapp.QuestionExec(ids[1])}, `"pick"="a"`},
		{"approved", key(2), loopdomain.Settlement{Kind: loopdomain.SettleAnswer, Intent: loopdomain.IntentApproval,
			Approved: true, Child: inboxapp.QuestionExec(ids[2])}, "approved mounting machine m1"},
		{"abandoned", key(3), loopdomain.Settlement{Kind: loopdomain.SettleCancelled, Intent: loopdomain.IntentApproval,
			IsError: true, Child: inboxapp.QuestionExec(ids[3])}, "withdrawn"},
		{"sharing", key(4), loopdomain.Settlement{Kind: loopdomain.SettleAnswer, Intent: loopdomain.IntentApproval,
			Approved: true}, "approved mounting machine m1"},
	} {
		s := byKey[c.k]
		payload, display, status := s.Payload, s.Display, s.Status
		s.Payload, s.Display, s.Status, c.want.Key = "", nil, nil, c.k
		if !reflect.DeepEqual(s, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, s, c.want)
		}
		if !strings.Contains(payload, c.text) || (c.text == "") != (payload == "") {
			t.Errorf("%s: payload %q, want it to contain %q", c.name, payload, c.text)
		}
		// A settled question or approval carries its card and status event;
		// an approval's card is its own prompt, with the option it ended on.
		switch c.name {
		case "pending", "sharing":
			if display != nil || status != nil {
				t.Errorf("%s: display %s status %s", c.name, display, status)
			}
		case "answered":
			if string(display) != `{"ask_user_question":{"status":"answered","answers":[{"selected":["a"]}]}}` ||
				!strings.Contains(string(status), `"status":"answered"`) {
				t.Errorf("answered: display %s status %s", display, status)
			}
		case "approved":
			checkApprovalCard(t, display, status, "answered", []string{"Allow"})
		case "abandoned":
			checkApprovalCard(t, display, status, "cancelled", nil)
		}
	}
}

// checkApprovalCard checks a settled approval's card on its result and its
// status event: both say how it ended and carry the prompt, and the card
// names the option the answer picked.
func checkApprovalCard(t *testing.T, display, status json.RawMessage, want string, picked []string) {
	t.Helper()
	var d struct {
		Card struct {
			Status  string `json:"status"`
			Answers []struct {
				Selected []string `json:"selected"`
			} `json:"answers"`
			Prompt struct {
				Kind     string `json:"kind"`
				Question string `json:"question"`
				Default  string `json:"default"`
			} `json:"prompt"`
		} `json:"ask_user_question"`
	}
	if err := json.Unmarshal(display, &d); err != nil {
		t.Fatalf("display %s: %v", display, err)
	}
	c := d.Card
	if c.Status != want || c.Prompt.Kind != string(inboxdomain.MountMachine) || c.Prompt.Question != "Use m1?" || c.Prompt.Default != "Deny" {
		t.Errorf("card %s, want status %s with its prompt", display, want)
	}
	var got []string
	for _, a := range c.Answers {
		got = append(got, a.Selected...)
	}
	if !reflect.DeepEqual(got, picked) {
		t.Errorf("card picked %v, want %v", got, picked)
	}
	var ev struct {
		Status string          `json:"status"`
		Prompt json.RawMessage `json:"prompt"`
	}
	if err := json.Unmarshal(status, &ev); err != nil || ev.Status != want || len(ev.Prompt) == 0 {
		t.Errorf("status event %s, want %s with the prompt", status, want)
	}
}

type execResults map[kernel.ExecID]execapp.Settlement

func (e execResults) ReadResult(_ context.Context, id kernel.ExecID) (execapp.Settlement, error) {
	if id == "broken" {
		return execapp.Settlement{}, errBroken
	}
	st, ok := e[id]
	if !ok {
		return execapp.Settlement{}, execapp.ErrNotFound
	}
	return st, nil
}

var errBroken = errors.New("broken")

func ended(s execdomain.Status) *execdomain.ExecutionEnded {
	return &execdomain.ExecutionEnded{Outcome: execdomain.Outcome{Status: s}}
}

// TestReadResult: no result while the child runs; an ended child's
// inline result is the payload, an error unless it completed, and its card
// shows how the sub-agent ended.
func TestReadResult(t *testing.T) {
	t.Parallel()
	ex := execResults{
		"running": {},
		"done":    {Ended: ended(execdomain.Completed), Result: execdomain.ResultRef{Inline: []byte("ok")}},
		"failed":  {Ended: ended(execdomain.Failed), Result: execdomain.ResultRef{Inline: []byte("boom")}},
	}
	for _, c := range []struct {
		exec   kernel.ExecID
		want   loopdomain.Settlement
		exists bool
		err    error
	}{
		{"missing", loopdomain.Settlement{}, false, nil},
		{"running", loopdomain.Settlement{}, true, nil},
		{"done", loopdomain.Settlement{Kind: loopdomain.SettleDelegation, Payload: "ok",
			Display: json.RawMessage(`{"subagent":{"background_work_pending":false,"run_id":"done","status":"completed"}}`)}, true, nil},
		{"failed", loopdomain.Settlement{Kind: loopdomain.SettleDelegation, Payload: "boom", IsError: true,
			Display: json.RawMessage(`{"subagent":{"background_work_pending":false,"run_id":"failed","status":"error"}}`)}, true, nil},
		{"broken", loopdomain.Settlement{}, false, errBroken},
	} {
		got, exists, err := app.Settlements{Exec: ex}.ReadResult(t.Context(), c.exec, tool.DeferDelegation)
		if !reflect.DeepEqual(got, c.want) || exists != c.exists || !errors.Is(err, c.err) {
			t.Errorf("ReadResult(%s) = %+v, exists=%v, %v; want %+v, exists=%v, %v", c.exec, got, exists, err, c.want, c.exists, c.err)
		}
		has, herr := app.Settlements{Exec: ex}.HasExec(t.Context(), c.exec)
		if has != c.exists || !errors.Is(herr, c.err) {
			t.Errorf("HasExec(%s) = %v, %v; want %v, %v", c.exec, has, herr, c.exists, c.err)
		}
	}
}

func TestReadMessageReceipt(t *testing.T) {
	t.Parallel()
	for _, status := range []execdomain.Status{execdomain.Completed, execdomain.Failed} {
		result := `{"success":true}`
		if status == execdomain.Failed {
			result = `{"success":false,"error":"unknown session"}`
		}
		ex := execResults{"sent": {Ended: ended(status), Result: execdomain.ResultRef{Inline: []byte(result)}}}
		got, exists, err := (app.Settlements{Exec: ex}).ReadResult(t.Context(), "sent", tool.DeferSessionMessage)
		if err != nil || !exists || got.Kind != loopdomain.SettleDelegation || got.Payload != result || got.IsError != (status == execdomain.Failed) || got.Display != nil {
			t.Fatalf("%s: result %+v, exists=%v, err %v", status, got, exists, err)
		}
	}
}
