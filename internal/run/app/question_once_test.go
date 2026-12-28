package app_test

import (
	"errors"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	"strings"
	"testing"
	"time"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// askedQuestion is a run claimed on d that asked one structured question,
// with the attempt write past it.
func askedQuestion(t *testing.T, d fx) (loopapp.Write, loopapp.ResultWrite, inboxdomain.Question) {
	t.Helper()
	return askedQuestionOn(t, d, "1")
}

// askedQuestionOn is askedQuestion for run id.
func askedQuestionOn(t *testing.T, d fx, id string) (loopapp.Write, loopapp.ResultWrite, inboxdomain.Question) {
	t.Helper()
	w, _ := claimed(t, d, id, time.Minute)
	rs := adopted(t, d, &w, 2)
	rs[0].Effect, rs[0].Node = loopapp.EffectEnd, result(w, rs[0], "done", false)
	askQuestion(t, w, rs)
	h, err := writes(d).RecordResults(ctx, w, rs)
	if err != nil {
		t.Fatal(err)
	}
	w.Expected = h.Head
	q, ok := question(t, d, w, rs[1])
	if !ok {
		t.Fatal("no question")
	}
	return w, rs[1], q
}

// resume is what the woken attempt's takeover writes for the asked call:
// its settlement read from the question execution, as one result node that
// claims the question's result.
func resume(t *testing.T, d fx, w loopapp.Write, r loopapp.ResultWrite) (loopdomain.Settlement, kernel.Seq, error) {
	t.Helper()
	ss, err := loopapp.Settlements{Inbox: d.Stores.Inbox, Exec: d.Exec}.Answers(ctx, w.Ref.Run, []loopdomain.CallKey{r.Key})
	if err != nil || len(ss) != 1 {
		t.Fatalf("settlements %+v, %v", ss, err)
	}
	s := ss[0]
	n := result(w, r, s.Payload, s.IsError)
	res := n.Parts[0].(wire.ToolResult)
	res.CallID = r.WireID
	n.Display, n.Parts[0] = s.Display, res
	h, err := writes(d).RecordResults(ctx, w, []loopapp.ResultWrite{{Key: r.Key, Exec: r.Exec, WireID: r.WireID,
		Node: n, Status: s.Status, Delivers: s.Child}})
	return s, h.Head, err
}

// deliveredOnce checks that q's result went to its parent exactly once:
// one tool result node for the call on the branch after from, and a second
// claim refused.
func deliveredOnce(t *testing.T, d fx, w loopapp.Write, r loopapp.ResultWrite, q inboxdomain.Question, from kernel.Seq) {
	t.Helper()
	e := execution(t, d, inboxapp.QuestionExec(q.ID()))
	if e.State() != execdomain.StateDelivered || e.Route() != execdomain.ToParent {
		t.Fatalf("question execution %s %s, want delivered to its parent", e.State(), e.Route())
	}
	err := d.Exec.ClaimDelivery(ctx, inboxapp.QuestionExec(q.ID()), execdomain.ToParent)
	if !errors.Is(err, execdomain.ErrAlreadyDelivered) {
		t.Fatalf("second claim: %v, want ErrAlreadyDelivered", err)
	}
	n := 0
	for _, x := range entries(t, d, w.Branch, from) {
		if node, ok := x.(wire.Node); ok && node.Role == wire.RoleTool {
			for _, p := range node.Parts {
				if tr, ok := p.(wire.ToolResult); ok && tr.CallID == r.WireID {
					n++
				}
			}
		}
	}
	if n != 1 {
		t.Fatalf("%d result nodes for the call, want 1", n)
	}
}

// A question times out once: before its deadline the job only
// moves itself; at it the question execution ends timed out and the run is
// woken; a rerun does nothing. The woken attempt writes one result, with
// the timed-out status as its one terminal event, and its result is
// delivered once.
func TestQuestionTimeoutDeliversOnce(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		clock := logicalclock.New(time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC))
		d.Stores.Clock, d.Away = clock, inboxdomain.AwayPolicy{AwayTimeout: time.Minute}
		w, r, q := askedQuestion(t, d)
		job := questions(d)
		if err := job.TimeOut(ctx, q.ID()); err != nil {
			t.Fatal(err)
		}
		if o := concluded(t, d, q); !o.Pending() {
			t.Fatalf("timed out before the deadline: %+v", o)
		}
		gen := attemptItem(t, d, w.Ref.Run).WaitGen
		clock.AdvanceTo(q.AskedAt().Add(time.Minute))
		for range 2 {
			if err := job.TimeOut(ctx, q.ID()); err != nil {
				t.Fatal(err)
			}
		}
		if o := concluded(t, d, q); o.Kind != inboxdomain.OutcomeTimedOut {
			t.Fatalf("outcome %+v, want timed out", o)
		}
		if e := execution(t, d, inboxapp.QuestionExec(q.ID())); e.Outcome().Status != execdomain.TimedOut {
			t.Fatalf("question execution %+v", e.Outcome())
		}
		if got := attemptItem(t, d, w.Ref.Run).WaitGen; got != gen+1 {
			t.Fatalf("WaitGen %d -> %d, want the run woken once", gen, got)
		}
		s, h, err := resume(t, d, w, r)
		if err != nil {
			t.Fatal(err)
		}
		wantStatus := `{"question_id":"` + string(q.ID()) + `","tool_call_id":"` + r.WireID + `","status":"timed_out"}`
		if s.Kind != loopdomain.SettleTimeout || string(s.Status) != wantStatus {
			t.Fatalf("settlement %+v %s", s, s.Status)
		}
		from := w.Expected
		deliveredOnce(t, d, w, r, q, from)
		w.Expected = h
		if _, _, err := resume(t, d, w, r); err == nil {
			t.Fatal("a second resume wrote the call's result again")
		}
		deliveredOnce(t, d, w, r, q, from)
	})
}

// Send-now supersedes a pending question once: its Turn ends the
// question execution superseded by it and wakes the run once; a second
// send-now finds nothing to supersede and an answer is refused. The woken
// attempt writes one result, superseded, delivered once.
func TestSendNowSupersedesQuestionOnce(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		w, r, q := askedQuestion(t, d)
		gen := attemptItem(t, d, w.Ref.Run).WaitGen
		if err := runapp.Release(d.Stores, ctx, sendNowPlan(t, d, w.Ref.Run, w.Branch, "k-now", "do this instead")); err != nil {
			t.Fatal(err)
		}
		o := concluded(t, d, q)
		if o.Kind != inboxdomain.OutcomeSuperseded || o.By == "" {
			t.Fatalf("outcome %+v, want superseded by the Turn", o)
		}
		if got := attemptItem(t, d, w.Ref.Run).WaitGen; got != gen+1 {
			t.Fatalf("WaitGen %d -> %d, want the run woken once", gen, got)
		}
		if err := runapp.Release(d.Stores, ctx, sendNowPlan(t, d, w.Ref.Run, w.Branch, "k-again", "and this")); err != nil {
			t.Fatal(err)
		}
		if again := concluded(t, d, q); again != o {
			t.Fatalf("a second send-now changed the outcome: %+v", again)
		}
		if _, err := questions(d).Answer(ctx, p1, q.ID(), pickDB("Postgres")); !errors.Is(err, inboxapp.ErrAlreadySettled) {
			t.Fatalf("answer after supersede: %v", err)
		}
		s, _, err := resume(t, d, w, r)
		if err != nil || s.Kind != loopdomain.SettleCancelled || !strings.Contains(string(s.Status), runevent.QuestionSuperseded) {
			t.Fatalf("settlement %+v %s, %v", s, s.Status, err)
		}
		deliveredOnce(t, d, w, r, q, w.Expected)
	})
}

// The run's end interrupts its pending question once: the end Tx
// gives the call its one result node and its one cancelled event and claims
// the question's result, so nothing delivers it again; an answer after is
// refused.
func TestRunEndInterruptsQuestionOnce(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		w, in := claimed(t, d, "1", time.Minute)
		rs := adopted(t, d, &w, 2)
		rs[0].Effect, rs[0].Node = loopapp.EffectEnd, result(w, rs[0], "done", false)
		askQuestion(t, w, rs)
		h, err := writes(d).RecordResults(ctx, w, rs)
		if err != nil {
			t.Fatal(err)
		}
		w.Expected = h.Head
		q, _ := question(t, d, w, rs[1])
		if err := d.Stores.EndRun(ctx, endPlan(t, d, w.Ref.Run, in.Lease, rundomain.Completed())); err != nil {
			t.Fatal(err)
		}
		if o := concluded(t, d, q); o != inboxdomain.Abandoned("run_ended") {
			t.Fatalf("outcome %+v", o)
		}
		deliveredOnce(t, d, w, rs[1], q, w.Expected)
		n := 0
		for _, e := range askEvents(t, chunks(t, d, w)) {
			if e.Status == runevent.QuestionCancelled {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("%d cancelled events, want 1", n)
		}
		if _, err := questions(d).Answer(ctx, p1, q.ID(), pickDB("Postgres")); !errors.Is(err, inboxapp.ErrAlreadySettled) {
			t.Fatalf("answer after the run end: %v", err)
		}
	})
}

// pickDB answers askQuestion's one prompt with label.
func pickDB(label string) inboxdomain.Answer {
	return inboxdomain.Answer{Selections: []inboxdomain.Selection{{Labels: []string{label}}}}
}
