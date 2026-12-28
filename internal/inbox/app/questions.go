package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// Work is the work.Queue commands a question's timeout uses, narrowed for
// this package's fake: scheduling the timeout item and moving it.
type Work interface {
	EnqueueTx(ctx context.Context, tx store.Tx, req workapp.EnqueueReq) (workdomain.ItemID, bool, error)
	RescheduleTx(ctx context.Context, tx store.Tx, ref workapp.ItemRef, at time.Time) error
}

// Process is the part of store.Process the away clocks' restart asks:
// whether this process started with no live peer.
type Process interface {
	StartedAlone() bool
}

var _ Process = store.Process(nil)

// OnQuestionOpened is the "question opened" registration point. A context above
// inbox implements it and host registers it; AskIn calls each hook in
// registration order inside the ask Tx whenever a new non-sharing question or
// mount approval is inserted. Hooks write only their own tables or enqueue work
// through tx, open no Tx, and do no I/O; an error rolls the ask back.
type OnQuestionOpened func(ctx context.Context, tx store.Tx, q domain.Question) error

// QuestionDeps are what the question use cases open their Tx with and
// write through: a question row is inbox's, its conclusion its question
// execution's result slot, so each Tx reads and writes both.
type QuestionDeps struct {
	Tx       store.Transactor
	Process  Process
	Clock    Clock
	Bind     Binder
	ReadBind func(store.Snapshot) Repos
	Activity actapp.Binder
	Exec     *execapp.Service
	Work     Work
	OnOpened []OnQuestionOpened
}

// Questions are the question use cases: the answer, presence, the timeout
// and the away clock's restart, the queries that join a question row with
// its result slot, and the in-Tx conclusions a new message makes.
type Questions struct{ d QuestionDeps }

func NewQuestions(d QuestionDeps) *Questions { return &Questions{d: d} }

// inTx runs fn in one Tx with the Tx's Listing, its list changes folded
// last.
func (q *Questions) inTx(ctx context.Context, fn func(ctx context.Context, tx store.Tx, l *actapp.Listing) error) error {
	return q.d.Tx.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		l := q.d.Activity.Begin(tx)
		if err := fn(ctx, tx, l); err != nil {
			return err
		}
		return l.Flush(ctx)
	})
}

// read runs fn on a read-only DB.Read snapshot when Tx, ReadBind, and Exec
// support snapshot reads, avoiding SQLite's single-writer lock. Otherwise it
// falls back to inTx (for test doubles that only implement InTx).
func (q *Questions) read(ctx context.Context, fn func(ctx context.Context, repos Repos, byIDs execByIDs) error) error {
	if rdb, ok := q.d.Tx.(store.SnapshotReader); ok && q.d.ReadBind != nil && q.d.Exec.CanReadSnapshot() {
		return rdb.Read(ctx, func(ctx context.Context, sn store.Snapshot) error {
			return fn(ctx, q.d.ReadBind(sn), func(ctx context.Context, ids []kernel.ExecID) ([]*execdomain.Execution, error) {
				return q.d.Exec.ByIDsAt(ctx, sn, ids)
			})
		})
	}
	return q.inTx(ctx, func(ctx context.Context, tx store.Tx, l *actapp.Listing) error {
		return fn(ctx, q.repos(l), func(ctx context.Context, ids []kernel.ExecID) ([]*execdomain.Execution, error) {
			return q.d.Exec.ByIDsIn(ctx, q.d.Exec.Unit(tx), ids)
		})
	})
}

// cmd is inTx where a lost version CAS runs once more.
func (q *Questions) cmd(ctx context.Context, fn func(ctx context.Context, tx store.Tx, l *actapp.Listing) error) error {
	err := q.inTx(ctx, fn)
	if errors.Is(err, store.ErrVersionConflict) {
		err = q.inTx(ctx, fn)
	}
	return err
}

// repos are inbox's Repos of l's Tx, its facts going to l.
func (q *Questions) repos(l *actapp.Listing) Repos { return q.d.Bind(l.Tx(), Listed{List: l}) }

// conclude ends a pending question with o in l's Tx and wakes the run
// that asked it; a question that concluded first is left as it is. It
// reports whether this Tx concluded it; a sharing question concludes the
// one it shares.
func (q *Questions) conclude(ctx context.Context, l *actapp.Listing, a Asked, o domain.Outcome) (bool, error) {
	qq := a.Question
	done, err := ConcludeIn(ctx, q.d.Exec, l, qq.Concluder(), qq.RootBranch(), o)
	if err != nil || !done {
		return done, err
	}
	parent, ok, err := questionParent(ctx, q.d.Exec, l.Tx(), qq.Concluder())
	if err != nil || !ok {
		return done, err
	}
	return true, q.d.Exec.WakeIn(ctx, q.d.Exec.Unit(l.Tx()), parent)
}

// concludeFirst is conclude for the user's answer and the timeout: another
// conclusion that committed first is ErrAlreadySettled. An approval only
// ends its question: the resumed call applies an approved mount, as the
// old system mounted inside that call.
func (q *Questions) concludeFirst(ctx context.Context, l *actapp.Listing, a Asked, o domain.Outcome) error {
	done, err := q.conclude(ctx, l, a, o)
	if err == nil && !done {
		err = fmt.Errorf("%w: %s", ErrAlreadySettled, a.Question.ID())
	}
	return err
}

// reschedule moves the KindQuestionTimeout item of a pending question to
// at; an item that already ended has nothing to move.
func (q *Questions) reschedule(ctx context.Context, tx store.Tx, id domain.QuestionID, at time.Time) error {
	err := q.d.Work.RescheduleTx(ctx, tx, workapp.RefKey(KindQuestionTimeout, workdomain.DedupeKey(id)), at)
	if errors.Is(err, workdomain.ErrTerminal) {
		return nil
	}
	return err
}

// rescheduleRoot moves the timeout of every pending question under pres's
// root run to its deadline under pres.
func (q *Questions) rescheduleRoot(ctx context.Context, l *actapp.Listing, pres domain.Presence) error {
	k := pres.Key()
	asked, err := q.repos(l).Questions.ByRootRun(ctx, k.Owner, k.RootRun)
	if err != nil {
		return err
	}
	pending, err := pendingIn(ctx, q.d.Exec, l.Tx(), asked)
	if err != nil {
		return err
	}
	for _, a := range pending {
		if err := q.reschedule(ctx, l.Tx(), a.Question.ID(), a.Question.Deadline(pres)); err != nil {
			return err
		}
	}
	return nil
}

// liveQuestion is the caller's question id with how it stands in l's Tx:
// ErrAlreadySettled once it concluded. It takes no lock: a conclusion
// decides again under the root's lock (ConcludeIn).
func (q *Questions) liveQuestion(ctx context.Context, l *actapp.Listing, p kernel.Principal, id domain.QuestionID) (Asked, error) {
	v, err := QuestionOf(ctx, q.repos(l), p, id)
	if err != nil {
		return Asked{}, err
	}
	return standing(ctx, q.d.Exec, l.Tx(), v)
}

// PendingOfRun reads, in l's Tx, the pending questions run asked.
func (q *Questions) PendingOfRun(ctx context.Context, l *actapp.Listing, run kernel.RunID) ([]Asked, error) {
	asked, err := q.repos(l).Questions.ByRun(ctx, run)
	if err != nil {
		return nil, err
	}
	return pendingIn(ctx, q.d.Exec, l.Tx(), asked)
}

// LockBranchPendingIn reads, in l's Tx, the pending questions asked on
// branch b or under root branch b and locks their roots, before a new
// SendNow Turn on b is written.
func (q *Questions) LockBranchPendingIn(ctx context.Context, l *actapp.Listing, b kernel.BranchID) ([]Asked, error) {
	asked, err := q.repos(l).Questions.ByBranch(ctx, b)
	if err != nil {
		return nil, err
	}
	pending, err := pendingIn(ctx, q.d.Exec, l.Tx(), asked)
	if err != nil || len(pending) == 0 {
		return nil, err
	}
	ids := make([]kernel.ExecID, len(pending))
	for i, a := range pending {
		ids[i] = QuestionExec(a.Question.ID())
	}
	return pending, q.d.Exec.LockRoots(ctx, q.d.Exec.Unit(l.Tx()), ids...)
}

// SupersededByIn concludes those of pending that item it, a new SendNow
// Turn, replaces as superseded by it, and wakes the runs that asked them,
// in l's Tx.
func (q *Questions) SupersededByIn(ctx context.Context, l *actapp.Listing, it domain.Item, pending []Asked) error {
	qs := make([]domain.Question, len(pending))
	for i, w := range pending {
		qs[i] = w.Question
	}
	for _, i := range domain.SupersededBy(it, qs) {
		if _, err := q.conclude(ctx, l, pending[i], domain.Superseded(it.ID())); err != nil {
			return err
		}
	}
	return nil
}
