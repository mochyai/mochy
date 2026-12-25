//go:build e2e

package e2e

import (
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// answerFlags keeps a question open for as long as a test runs: these tests
// are about who settles it, not about the away clock.
var answerFlags = []string{"--ask-away-timeout", "10m"}

// answerOf is the native answer body that picks db and one feature.
func answerOf(db, feature string) map[string]any {
	return map[string]any{"selections": []any{
		map[string]any{"labels": []string{db}},
		map[string]any{"labels": []string{feature}}}}
}

// outcome is one racer's response.
type outcome struct {
	code int
	body []byte
}

// postTogether sends bodies[i] to paths[i] on ps[i], all at once, and
// returns what each answered.
func postTogether(t *testing.T, ps []*proc, path string, bodies []any) []outcome {
	t.Helper()
	reqs := make([]*http.Request, len(ps))
	for i, p := range ps {
		reqs[i] = p.request(http.MethodPost, path, bodies[i])
	}
	out := make([]outcome, len(ps))
	errs := make([]error, len(ps))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range ps {
		wg.Go(func() {
			<-start
			resp, err := ps[i].http.Do(reqs[i])
			if err != nil {
				errs[i] = err
				return
			}
			defer resp.Body.Close()
			out[i].code = resp.StatusCode
			out[i].body, errs[i] = io.ReadAll(resp.Body)
		})
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("racer %d: POST %s: %v", i, path, err)
		}
	}
	return out
}

// pendingQuestions is how many questions of branch p lists as pending.
func pendingQuestions(t *testing.T, p *proc, branch string) int {
	t.Helper()
	var out struct {
		Questions []askStatus `json:"questions"`
	}
	p.call(http.MethodGet, "/api/branches/"+branch+"/questions", nil, http.StatusOK, &out)
	return len(out.Questions)
}

// waitPendingQuestion waits until p lists one pending question on branch and
// returns it.
func waitPendingQuestion(t *testing.T, p *proc, branch string) askStatus {
	t.Helper()
	var out struct {
		Questions []askStatus `json:"questions"`
	}
	eventually(t, "the question pending on "+p.name, func() bool {
		p.call(http.MethodGet, "/api/branches/"+branch+"/questions", nil, http.StatusOK, &out)
		return len(out.Questions) == 1
	})
	return out.Questions[0]
}

// Two instances over one database answer the same question at once, each
// with a different answer. One answer is accepted and the other finds the
// question already settled; the model goes on once, and what it reads is
// the accepted answer only. Both instances then list nothing pending and
// show the card answered. B, which did not start the run, follows it in
// profile 3 from before the answer and gets the answered question as one
// TOOL_CALL_RESULT carrying its card.
func TestAskAnsweredOnBothInstances(t *testing.T) {
	t.Parallel()
	dsn := pgEngine.dsn(t)
	dir := t.TempDir()
	a, up, adm, st, ask := askOn(t, "A", dsn, filepath.Join(dir, "a"), answerFlags...)
	b := startServer(t, "B", dsn, filepath.Join(dir, "b"), answerFlags...)
	q := waitPendingQuestion(t, b, adm.Branch)
	onB := b.follow(adm, "")

	path := "/api/questions/" + q.ID + "/answer"
	got := postTogether(t, []*proc{a, b}, path, []any{answerOf("Postgres", "Auth"), answerOf("MySQL", "Billing")})
	winner := -1
	for i, o := range got {
		switch o.code {
		case http.StatusOK:
			if winner >= 0 {
				t.Fatalf("both answers were accepted: %d %s, %d %s", got[0].code, got[0].body, got[1].code, got[1].body)
			}
			winner = i
			var v struct {
				Outcome struct {
					Kind string `json:"kind"`
				} `json:"outcome"`
			}
			if err := json.Unmarshal(o.body, &v); err != nil || v.Outcome.Kind != "answered" {
				t.Fatalf("accepted answer body %s", o.body)
			}
		case http.StatusConflict:
		default:
			t.Fatalf("racer %d answered %d: %s", i, o.code, o.body)
		}
	}
	if winner < 0 {
		t.Fatalf("no answer was accepted: %d %s, %d %s", got[0].code, got[0].body, got[1].code, got[1].body)
	}

	es := st.toEnd(t)
	esB := onB.toEnd(t)
	results, metadata := resultsOf(t, esB, ask.ToolCallID)
	if len(results) != 1 || metadata != 0 {
		t.Fatalf("B: %d results and %d metadata events for the question, want one result: %s", len(results), metadata, types(esB))
	}
	var card struct {
		Ask struct {
			Status string `json:"status"`
		} `json:"ask_user_question"`
	}
	if err := json.Unmarshal(results[0].Metadata["mochy.display"], &card); err != nil || card.Ask.Status != "answered" {
		t.Fatalf("B: the question's result %s, want the answered card in mochy.display", results[0].Raw)
	}
	reqs := up.Requests()
	if len(reqs) != 2 {
		t.Fatalf("upstream calls = %d, want 2: the model goes on once", len(reqs))
	}
	db, feature := []string{"Postgres", "MySQL"}[winner], []string{"Auth", "Billing"}[winner]
	other, otherFeature := []string{"Postgres", "MySQL"}[1-winner], []string{"Auth", "Billing"}[1-winner]
	tool := lastToolMessage(t, reqs[1].Body)
	if n := strings.Count(tool, `"Which DB?"=`); n != 1 || !strings.Contains(tool, `"Which DB?"="`+db+`"`) ||
		!strings.Contains(tool, `"Which features?"="`+feature+`"`) ||
		strings.Contains(tool, other) || strings.Contains(tool, otherFeature) {
		t.Fatalf("the model read %q, want the answer of racer %d (%s, %s) once", tool, winner, db, feature)
	}
	for p, events := range map[*proc][]event{a: es, b: esB} {
		h := p.checkCompleted(adm, events, "noted")
		if n := pendingQuestions(t, p, adm.Branch); n != 0 {
			t.Fatalf("%s still lists %d pending", p.name, n)
		}
		if got := cardStatus(t, h); got != "answered" {
			t.Fatalf("%s: history card %q, want answered", p.name, got)
		}
	}
}

// A question left open when the server stops is still open on the next
// one: the answer that arrives after the restart settles it, the run goes
// on from where it parked and ends, and the history card says answered. A
// second answer finds it settled.
func TestLateAnswerAfterRestart(t *testing.T) {
	t.Parallel()
	for _, eng := range []engine{sqliteEngine, pgEngine} {
		t.Run(eng.name, func(t *testing.T) {
			dsn := eng.dsn(t)
			dir := t.TempDir()
			a, up, adm, st, ask := askOn(t, "A", dsn, filepath.Join(dir, "a"), answerFlags...)
			st.close()
			a.terminate()

			b := startServer(t, "B", dsn, filepath.Join(dir, "b"), answerFlags...)
			q := waitPendingQuestion(t, b, adm.Branch)
			if q.ToolCallID != ask.ToolCallID {
				t.Fatalf("pending question %+v, want call %s", q, ask.ToolCallID)
			}
			if got := cardStatus(t, b.history(adm.Branch)); got == "answered" {
				t.Fatalf("the card is %q before the answer", got)
			}
			path := "/api/questions/" + q.ID + "/answer"
			var settled struct {
				Outcome struct {
					Kind string `json:"kind"`
				} `json:"outcome"`
			}
			b.call(http.MethodPost, path, answerOf("MySQL", "Billing"), http.StatusOK, &settled)
			if settled.Outcome.Kind != "answered" {
				t.Fatalf("late answer = %+v", settled)
			}
			if code, _ := b.do(http.MethodPost, path, answerOf("Postgres", "Auth")); code != http.StatusConflict {
				t.Fatalf("second answer = %d, want 409", code)
			}

			es := b.follow(adm, "").toEnd(t)
			h := b.checkCompleted(adm, es, "noted")
			asks := askStatuses(t, es)
			if len(asks) == 0 || asks[len(asks)-1].Status != "answered" {
				t.Fatalf("question events %+v, want answered last", asks)
			}
			if i := slices.IndexFunc(asks, func(s askStatus) bool { return s.Status == "answered" }); i != len(asks)-1 {
				t.Fatalf("question events %+v: answered is not the last", asks)
			}
			reqs := up.Requests()
			if len(reqs) != 2 {
				t.Fatalf("upstream calls = %d, want 2: the parked round is not asked again", len(reqs))
			}
			tool := lastToolMessage(t, reqs[1].Body)
			for _, want := range []string{`"Which DB?"="MySQL"`, `"Which features?"="Billing"`} {
				if !strings.Contains(tool, want) {
					t.Fatalf("the model read %q, lacks %s", tool, want)
				}
			}
			if got := cardStatus(t, h); got != "answered" {
				t.Fatalf("history card %q, want answered", got)
			}
			if n := pendingQuestions(t, b, adm.Branch); n != 0 {
				t.Fatalf("%d still pending", n)
			}
		})
	}
}
