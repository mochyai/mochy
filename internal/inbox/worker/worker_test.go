package worker_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/inbox/worker"
	"github.com/mochyai/mochy/internal/kernel"
	mstore "github.com/mochyai/mochy/internal/store"
)

var t0 = time.Date(2026, 10, 30, 9, 0, 0, 0, time.UTC)

type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

// store is one in-memory inbox; each fake repo implements only the methods
// the handlers reach, and the embedded nil interface panics on the rest.
type store struct {
	log []string
	err error
}

// tx is the store.Tx InTx hands out.
type tx struct{ mstore.TxSeal }

func (tx) OnCommit(func())       {}
func (tx) Done() <-chan struct{} { return nil }

func (s *store) InTx(ctx context.Context, fn func(context.Context, mstore.Tx) error, _ ...mstore.TxOption) error {
	return fn(ctx, tx{})
}

// deps binds every Tx to s; its facts go to s, not to the list.
func (s *store) deps() app.Deps {
	return app.Deps{Tx: s, Bind: func(mstore.Tx, app.FactSink) app.Repos {
		return app.Repos{Items: items{s: s}, Questions: questions{s: s}, Presence: presence{s: s}}
	}}
}

type questions struct {
	app.QuestionRepo
	s *store
}

func (r questions) ForgetBranches(_ context.Context, bs []kernel.BranchID) error {
	r.s.log = append(r.s.log, "questions.forget "+string(bs[0]))
	return nil
}

type items struct {
	app.ItemRepo
	s *store
}

func (r items) ForgetBranches(_ context.Context, bs []kernel.BranchID) error {
	r.s.log = append(r.s.log, "items.forget "+string(bs[0]))
	return nil
}

func (r items) PurgeTerminal(_ context.Context, before time.Time) (int, error) {
	r.s.log = append(r.s.log, "items.purge "+before.Format(time.RFC3339))
	return 0, r.s.err
}

type presence struct {
	app.PresenceRepo
	s *store
}

func (r presence) PurgeExpired(_ context.Context, before time.Time) (int, error) {
	r.s.log = append(r.s.log, "presence.purge "+before.Format(time.RFC3339))
	return 0, nil
}

func TestPurge(t *testing.T) {
	s := &store{}
	if err := worker.NewJobs(s.deps(), &clock{now: t0}).Purge(context.Background()); err != nil {
		t.Fatal(err)
	}
	cut := t0.Add(-app.DefaultRetention).Format(time.RFC3339)
	want := []string{"items.purge " + cut,
		"presence.purge " + t0.Add(-app.PresenceRetention).Format(time.RFC3339)}
	if !slices.Equal(s.log, want) {
		t.Fatalf("purge calls %v, want %v", s.log, want)
	}
}

func TestOnBranchesDeleted(t *testing.T) {
	s := &store{}
	d := s.deps()
	err := worker.OnBranchesDeleted(context.Background(), d.Bind(tx{}, nil), []kernel.BranchID{"b1"})
	if err != nil || !slices.Equal(s.log, []string{"items.forget b1", "questions.forget b1"}) {
		t.Fatalf("OnBranchesDeleted: %v, calls %v", err, s.log)
	}
}
