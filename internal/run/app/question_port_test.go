package app_test

import (
	"context"
	"errors"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/tool"
)

var q0 = time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)

// askTwo is a run claimed on d whose calls 1 and 2 asked a question each,
// on a logical clock at q0 and an away timeout of one minute.
func askTwo(t *testing.T, d *fx) (*logicalclock.Clock, loopapp.Write, inboxdomain.Question, inboxdomain.Question) {
	t.Helper()
	clock := logicalclock.New(q0)
	d.Stores.Clock, d.Away = clock, inboxdomain.AwayPolicy{AwayTimeout: time.Minute}
	w, _ := claimed(t, *d, "1", time.Minute)
	rs := adopted(t, *d, &w, 2)
	askQuestion(t, w, rs)
	rs[0].Effect, rs[0].WireID = loopapp.EffectAsk, loopdomain.CallID(rs[0].Key)
	rs[0].Deferred = &tool.Deferred{Kind: tool.DeferQuestion, Exec: rs[0].Exec, Pos: rs[0].Key.Pos(), Intent: rs[1].Deferred.Intent}
	h, err := writes(*d).RecordResults(ctx, w, rs)
	if err != nil {
		t.Fatal(err)
	}
	w.Expected = h.Head
	a, _ := question(t, *d, w, rs[1])
	b, _ := question(t, *d, w, rs[0])
	return clock, w, a, b
}

// Port of TestReportPresence (memory-1#28, code:inbox#21): a watching
// report moves the timeout of every pending question of the root run; a
// stop starts the clock; an older report and someone else's change
// nothing.
func TestReportPresenceMovesTimeouts(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		clock, _, q, other := askTwo(t, &d)
		u := questions(d)
		report := func(seq int64, watching, engaged bool) error {
			return u.ReportPresence(ctx, p1, q.ID(), inboxdomain.ClientReport{Client: "tab", Watching: watching, Engaged: engaged, Seq: seq})
		}
		clock.AdvanceTo(q0.Add(20 * time.Second))
		if err := report(1, true, false); err != nil {
			t.Fatal(err)
		}
		want := q0.Add(20*time.Second + inboxdomain.PresenceLease + time.Minute)
		for _, x := range []inboxdomain.Question{q, other} {
			if got := timeoutDue(t, d, x); !got.Equal(want) {
				t.Errorf("%s: timeout %s, want %s", x.ID(), got, want)
			}
		}
		if err := report(2, true, true); err != nil {
			t.Fatal(err)
		}
		if got := timeoutDue(t, d, q); !got.Equal(q0.Add(20*time.Second + inboxdomain.PresenceLease + inboxdomain.EngagedWindow)) {
			t.Errorf("engaged timeout %s", got)
		}
		clock.AdvanceTo(q0.Add(25 * time.Second))
		if err := report(3, false, false); err != nil {
			t.Fatal(err)
		}
		stopped := q0.Add(25*time.Second + time.Minute)
		if got := timeoutDue(t, d, other); !got.Equal(stopped) {
			t.Errorf("after stop: timeout %s, want %s", got, stopped)
		}
		if err := report(2, true, false); err != nil || !timeoutDue(t, d, other).Equal(stopped) {
			t.Errorf("older report applied: %v", err)
		}
		for name, c := range map[string]struct {
			p    kernel.Principal
			r    inboxdomain.ClientReport
			want error
		}{
			"someone else": {kernel.Principal{Owner: "o2"}, inboxdomain.ClientReport{Client: "tab", Watching: true}, inboxapp.ErrNotFound},
			"no client":    {p1, inboxdomain.ClientReport{Watching: true}, inboxdomain.ErrInvalidPresence},
		} {
			if err := u.ReportPresence(ctx, c.p, q.ID(), c.r); !errors.Is(err, c.want) {
				t.Errorf("%s: %v, want %v", name, err, c.want)
			}
		}
	})
}

// Port of TestRestartAwayClocks (docs-3#58): a starting process restarts
// the clock of every pending question, so one asked long before gets a
// full window; a concluded one is left alone.
func TestRestartAwayClocksOfPendingQuestions(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		clock, _, q, done := askTwo(t, &d)
		u := questions(d)
		if _, err := u.Answer(ctx, p1, done.ID(), pickDB("MySQL")); err != nil {
			t.Fatal(err)
		}
		start := q0.Add(29 * time.Minute)
		clock.AdvanceTo(start)
		if err := u.RestartAwayClocks(ctx); err != nil {
			t.Fatal(err)
		}
		if got := timeoutDue(t, d, q); !got.Equal(start.Add(time.Minute)) {
			t.Fatalf("timeout %s, want start + window", got)
		}
		if err := u.TimeOut(ctx, q.ID()); err != nil || !concluded(t, d, q).Pending() {
			t.Fatalf("timed out before the restarted window: %v", err)
		}
	})
}

// A process that started beside a live peer leaves every away clock as it
// is: the peer kept serving presence, so no time went unobserved and the
// earliest deadline stands.
func TestRestartAwayClocksBesideLivePeer(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		clock, _, q, other := askTwo(t, &d)
		d.Stores.Process = besideProcess{d.DB.Process()}
		clock.AdvanceTo(q0.Add(29 * time.Minute))
		if err := questions(d).RestartAwayClocks(ctx); err != nil {
			t.Fatal(err)
		}
		for _, x := range []inboxdomain.Question{q, other} {
			if got := timeoutDue(t, d, x); !got.Equal(q0.Add(time.Minute)) {
				t.Fatalf("%s: timeout %s, want the asked window kept", x.ID(), got)
			}
		}
		if err := questions(d).TimeOut(ctx, q.ID()); err != nil || concluded(t, d, q).Pending() {
			t.Fatalf("the kept deadline did not time out: %v", err)
		}
	})
}

// A question another writer saved while a starting process restarts the
// clocks keeps that write; the start does not fail and restarts the rest.
func TestRestartAwayClocksKeepsConcurrentWrite(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		clock, _, q, other := askTwo(t, &d)
		d.Stores.Inbox = inboxapp.NewService(racedBind(d.Inbox.Bind, q.ID()), d.Inbox)
		start := q0.Add(29 * time.Minute)
		clock.AdvanceTo(start)
		if err := questions(d).RestartAwayClocks(ctx); err != nil {
			t.Fatalf("a concurrent write failed the start: %v", err)
		}
		if got := timeoutDue(t, d, q); !got.Equal(q0.Add(time.Minute)) {
			t.Errorf("raced question: timeout %s, want the other writer's", got)
		}
		if got := timeoutDue(t, d, other); !got.Equal(start.Add(time.Minute)) {
			t.Errorf("other question: timeout %s, want start + window", got)
		}
	})
}

// besideProcess is a process that started beside a live peer.
type besideProcess struct{ store.Process }

func (besideProcess) StartedAlone() bool { return false }

// racedBind binds question repos on which another writer saves question
// raced, unchanged, just before each Save of it.
func racedBind(bind inboxapp.Binder, raced inboxdomain.QuestionID) inboxapp.Binder {
	return func(tx store.Tx, facts inboxapp.FactSink) inboxapp.Repos {
		repos := bind(tx, facts)
		repos.Questions = racedQuestions{QuestionRepo: repos.Questions, raced: raced}
		return repos
	}
}

type racedQuestions struct {
	inboxapp.QuestionRepo
	raced inboxdomain.QuestionID
}

func (r racedQuestions) Save(ctx context.Context, q inboxdomain.Question, version int64) error {
	if q.ID() == r.raced {
		cur, ver, err := r.Get(ctx, q.ID())
		if err != nil {
			return err
		}
		if err := r.QuestionRepo.Save(ctx, cur, ver); err != nil {
			return err
		}
	}
	return r.QuestionRepo.Save(ctx, q, version)
}

// Port of testLatestApproval: the latest approval
// is the newest pending or decided one; a newer one that decided nothing
// cannot erase an earlier grant.
func TestLatestApprovalSkipsVoid(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		clock := logicalclock.New(q0)
		d.Stores.Clock = clock
		w, _ := claimed(t, d, "1", time.Minute)
		rs := adopted(t, d, &w, 2)
		asked := make([]inboxdomain.Question, 2)
		for i := range rs {
			rs[i].Effect, rs[i].Approval = loopapp.EffectAsk, "m1"
			clock.AdvanceTo(q0.Add(time.Duration(i) * time.Second))
			h, err := writes(d).RecordResults(ctx, w, rs[i:i+1])
			if err != nil {
				t.Fatal(err)
			}
			w.Expected = h.Head
			asked[i], _ = question(t, d, w, rs[i])
		}
		u := questions(d)
		latest := func() (inboxdomain.ApprovalRef, inboxdomain.ApprovalState) {
			t.Helper()
			ref, st, err := u.LatestApproval(ctx, owner, w.Branch, "m1")
			if err != nil {
				t.Fatal(err)
			}
			return ref, st
		}
		if ref, st := latest(); ref != asked[1].Ref() || st.Status != inboxdomain.ApprovalPending {
			t.Fatalf("pending: %+v %+v", ref, st)
		}
		if _, err := u.Answer(ctx, p1, asked[0].ID(), approve(inboxdomain.ScopeSession)); err != nil {
			t.Fatal(err)
		}
		conclude(t, d, asked[1], inboxdomain.Superseded(""))
		if ref, st := latest(); ref != asked[0].Ref() || st != (inboxdomain.ApprovalState{Status: inboxdomain.ApprovalApproved, Scope: inboxdomain.ScopeSession}) {
			t.Fatalf("after the void one: %+v %+v, want the grant", ref, st)
		}
		for _, b := range []struct {
			branch  kernel.BranchID
			subject string
		}{{w.Branch, "m2"}, {"b-other", "m1"}} {
			if _, st, _ := u.LatestApproval(ctx, owner, b.branch, b.subject); st.Status != inboxdomain.ApprovalNone {
				t.Fatalf("%s/%s: %+v", b.branch, b.subject, st)
			}
		}
	})
}

// conclude ends q with o as the run's own Txs do.
func conclude(t *testing.T, d fx, q inboxdomain.Question, o inboxdomain.Outcome) {
	t.Helper()
	err := d.Loop().InTx(ctx, func(ctx context.Context, _ store.Tx, l *actapp.Listing) error {
		_, err := inboxapp.ConcludeIn(ctx, d.Exec, l, q.ID(), q.RootBranch(), o)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Port of testRetryDoesNotSupersede and TestEnqueueInSupersedes: only a
// new SendNow Turn supersedes the branch's questions, naming itself; a
// plain send waits behind the question, and a retry of a Turn's key is no
// new turn, so it supersedes nothing.
func TestSendNowTurnSupersedes(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		_, w, q, other := askTwo(t, &d)
		queue := func(key string, m inboxdomain.Mode) (inboxdomain.Item, bool) {
			t.Helper()
			var it inboxdomain.Item
			var inserted bool
			err := d.Loop().InTx(ctx, func(ctx context.Context, _ store.Tx, l *actapp.Listing) error {
				var err error
				it, inserted, err = runapp.QueueInput(d.Stores, ctx, l, inboxapp.NewItem{Owner: owner, Branch: w.Branch,
					Kind: inboxdomain.Turn, Mode: m, Content: inboxdomain.Content{Text: key}, Key: inboxdomain.IdempotencyKey(key)})
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			return it, inserted
		}
		queue("plain", inboxdomain.NextCall)
		if !concluded(t, d, q).Pending() {
			t.Fatal("a plain send superseded the question")
		}
		first, _ := queue("now", inboxdomain.SendNow)
		for _, x := range []inboxdomain.Question{q, other} {
			if o := concluded(t, d, x); o.Kind != inboxdomain.OutcomeSuperseded || o.By != first.ID() {
				t.Fatalf("%s: outcome %+v, want superseded by %s", x.ID(), o, first.ID())
			}
		}
		before := execution(t, d, inboxapp.QuestionExec(q.ID())).Snapshot()
		if _, inserted := queue("now", inboxdomain.SendNow); inserted {
			t.Fatal("a retry inserted a second turn")
		}
		if after := execution(t, d, inboxapp.QuestionExec(q.ID())).Snapshot(); after.EndedAt != before.EndedAt ||
			string(after.Result.Inline) != string(before.Result.Inline) {
			t.Fatal("a retry concluded the question again")
		}
	})
}
