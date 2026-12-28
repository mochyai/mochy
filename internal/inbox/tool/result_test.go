package tool_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/inbox/domain"
	inboxtool "github.com/mochyai/mochy/internal/inbox/tool"
	"github.com/mochyai/mochy/internal/llm"
)

func asked(t *testing.T, in domain.AskIntent) domain.Question {
	t.Helper()
	s := domain.AskSpec{Owner: "o1", Branch: "b1", RootBranch: "b1", Run: "r1", RootRun: "r1",
		ToolCallID: "c1", Policy: domain.AwayPolicy{AwayTimeout: 30 * time.Second}, Intent: in}
	q, _, err := domain.Ask("q1", s, domain.NewPresence(domain.PresenceKey{Owner: "o1", RootRun: "r1"}), t0)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	return q
}

var dbQuestions = domain.AskIntent{Kind: domain.KindQuestion, Prompts: []domain.Prompt{
	{Text: "Which DB?", Options: []domain.Option{{Label: "Postgres"}, {Label: "MySQL"}}},
	{Text: "Which features?", Options: []domain.Option{{Label: "Auth"}, {Label: "Billing"}}, MultiSelect: true},
}}

// settle concludes q, returning the outcome its question execution keeps.
type settle func(q *domain.Question) (domain.Outcome, error)

func answer(a domain.Answer) settle {
	return func(q *domain.Question) (domain.Outcome, error) { return domain.AnswerOf(*q, a) }
}

func timeout(*domain.Question) (domain.Outcome, error) { return domain.TimedOut(), nil }

func engagedTimeout(q *domain.Question) (domain.Outcome, error) {
	q.Engage()
	return timeout(q)
}

func abandon(reason string) settle {
	return func(*domain.Question) (domain.Outcome, error) { return domain.Abandoned(reason), nil }
}

func supersede(*domain.Question) (domain.Outcome, error) { return domain.Superseded("it1"), nil }

// Ports of TestFormatAskUserResult and TestQuestionResultMessage (row 17):
// each status has its fixed text, and no unanswered one reads like a
// choice: no "User has answered", no option label, no "(default)".
func TestResultText(t *testing.T) {
	answered := "User has answered your questions: \"Which DB?\"=\"MySQL\", \"Which features?\"=\"Auth, Billing, Audit log\". " +
		"You can now continue with the user's answers in mind."
	proceed := ". Proceed using your best judgment based on the context so far, tell the user what you assumed, and re-ask later if it is still relevant."
	for _, c := range []struct {
		name     string
		settle   settle
		want     string
		answered bool
	}{
		{"answered", answer(domain.Answer{Selections: []domain.Selection{{Labels: []string{"MySQL"}},
			{Labels: []string{"Auth", "Billing"}, Other: " Audit log "}}}), answered, true},
		{"timed out", timeout, "No response: the user was away for 30s without answering" + proceed, false},
		{"timed out engaged", engagedTimeout,
			"No response: the user started answering but left without submitting and was away for 30m" + proceed, false},
		{"superseded", supersede, "No answer: the user sent a new message instead of answering these questions. " +
			"Follow that message; re-ask only if it still leaves the question open.", false},
		{"cancelled by the user", abandon(app.ReasonUserStop), "No answer: the user stopped the run before answering these questions.", false},
		{"cancelled otherwise", abandon(app.ReasonRunEnded), "No answer: the run ended before the user answered these questions.", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			q := asked(t, dbQuestions)
			if _, ok := inboxtool.Result(q, domain.Outcome{}); ok {
				t.Fatal("Result of a pending question reported settled")
			}
			out, err := c.settle(&q)
			if err != nil {
				t.Fatalf("settle: %v", err)
			}
			o, ok := inboxtool.Result(q, out)
			if !ok || o.IsError || o.Result == nil || len(o.Result.Parts) != 1 || o.Result.Parts[0].Type != llm.ToolPartTypeText {
				t.Fatalf("Result = %+v, %v", o, ok)
			}
			if got := o.Result.Parts[0].Text; got != c.want {
				t.Fatalf("text\n got %q\nwant %q", got, c.want)
			}
			if c.answered {
				return
			}
			for _, bad := range []string{"User has answered", "Postgres", "(default)"} {
				if strings.Contains(c.want, bad) {
					t.Errorf("unanswered text contains %q", bad)
				}
			}
		})
	}
}

// The model reads an unanswered approval apart from a refusal: a timeout
// says nobody answered and access stays denied by default. Both name the
// machine by its stored name.
func TestApprovalText(t *testing.T) {
	approval := domain.AskIntent{Kind: domain.KindApproval,
		Subject: &domain.ApprovalSubject{Kind: domain.MountMachine, Target: "m1", Label: "Alice Mac"}}
	verdict := func(v domain.Verdict) settle { return answer(domain.Answer{Verdict: &v}) }
	for _, c := range []struct {
		name   string
		settle settle
		isErr  bool
		want   string
	}{
		{"approved", verdict(domain.Approve(domain.ScopeOnce)), false, "approved mounting machine m1"},
		{"denied", verdict(domain.Deny()), true, `the user declined to let this conversation use their computer "Alice Mac"`},
		{"timed out", timeout, true, `could not get permission to use "Alice Mac": the user was away and did not answer, so access stays denied`},
		{"run ended", abandon(app.ReasonRunEnded), true, "withdrawn"},
	} {
		q := asked(t, approval)
		o, err := c.settle(&q)
		if err != nil {
			t.Fatal(err)
		}
		if text, isErr := inboxtool.Text(q, o); isErr != c.isErr || !strings.Contains(text, c.want) {
			t.Errorf("%s: %q %v", c.name, text, isErr)
		}
	}
}

// Port of TestFormatAskTimeout.
func TestDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{30 * time.Second: "30s", 30 * time.Minute: "30m",
		90 * time.Minute: "1h30m", 2 * time.Hour: "2h", 150 * time.Millisecond: "0s", 90 * time.Second: "1m30s"} {
		if got := inboxtool.Duration(d); got != want {
			t.Errorf("Duration(%s) = %q, want %q", d, got, want)
		}
	}
}

// Port of TestShowQuestionKeepsTheToolsDisplay: the card joins the display
// the tool wrote.
func TestDisplayKeepsTheToolsKeys(t *testing.T) {
	q := asked(t, dbQuestions)
	o, err := answer(domain.Answer{Selections: []domain.Selection{{Labels: []string{"MySQL"}}, {Other: "Audit"}}})(&q)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(inboxtool.Display(json.RawMessage(`{"tool_output":{"x":1}}`), o), &got); err != nil {
		t.Fatal(err)
	}
	if string(got["tool_output"]) != `{"x":1}` {
		t.Errorf("tool_output lost: %s", got["tool_output"])
	}
	want := `{"status":"answered","answers":[{"selected":["MySQL"]},{"selected":[],"other":"Audit"}]}`
	if string(got[inboxtool.CardKey]) != want {
		t.Errorf("card %s, want %s", got[inboxtool.CardKey], want)
	}
	if got := string(inboxtool.Display(nil, domain.TimedOut())); got != `{"ask_user_question":{"status":"timed_out"}}` {
		t.Errorf("timed-out display %s", got)
	}
}

// The pending event shows a countdown only while nobody watches and the
// user has not started answering (ask_user_question value).
func TestStatusEvent(t *testing.T) {
	q := asked(t, dbQuestions)
	p := domain.NewPresence(q.PresenceKey())
	v := app.QuestionStatusEvent(q, "call_1", p, t0.Add(10*time.Second))
	if v.ToolCallID != "call_1" || v.Status != "pending" || v.ExpiresInMS == nil || *v.ExpiresInMS != 20000 || v.TimeoutMS != 30000 {
		t.Fatalf("away event %+v", v)
	}
	if _, _, err := p.Report(domain.ClientReport{Client: "tab", Watching: true}, t0); err != nil {
		t.Fatal(err)
	}
	if v := app.QuestionStatusEvent(q, "call_1", p, t0.Add(time.Second)); v.ExpiresInMS != nil || v.TimeoutMS != 0 {
		t.Fatalf("watched event shows a countdown: %+v", v)
	}
	q.Engage()
	if v := app.QuestionStatusEvent(q, "call_1", p, t0.Add(time.Hour)); !v.Engaged || v.ExpiresInMS != nil {
		t.Fatalf("engaged event %+v", v)
	}
}
