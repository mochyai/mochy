package data_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/inbox/app"
	inboxdata "github.com/mochyai/mochy/internal/inbox/data"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestMigrationParity(t *testing.T) {
	t.Parallel()
	storetest.CheckMigrationParity(t, []store.Migrations{inboxdata.Migrations()})
}

// TestRepository runs each case on fresh instances of both engines, since
// the cases reuse IDs.
func TestRepository(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		fn   func(*testing.T, *harness)
	}{
		{"EnqueueDedupe", testEnqueueDedupe},
		{"EnqueueKeepsFirstRequest", testEnqueueKeepsFirstRequest},
		{"ClaimAndWithdraw", testClaimAndWithdraw},
		{"WithdrawPendingTurns", testWithdrawPendingTurns},
		{"ItemVersionConflict", testItemVersionConflict},
		{"AskIsIdempotent", testAskIsIdempotent},
		{"ForeignOwner", testForeignOwner},
		{"QuestionListings", testQuestionListings},
		{"PresenceSeqGuard", testPresenceSeqGuard},
		{"QuestionByWireCall", testQuestionByWireCall},
		{"ForgetBranches", testForgetBranches},
		{"Purge", testPurge},
		{"ClaimableSnapshot", testClaimableSnapshot},
		{"UnclaimedByKey", testUnclaimedByKey},
		{"ClaimableAtSharedSnapshot", testClaimableAtSharedSnapshot},
		{"WakeableSnapshot", testWakeableSnapshot},
		{"QuestionSnapshot", testQuestionSnapshot},
		{"CallQuestionsSnapshot", testCallQuestionsSnapshot},
		{"CapacityAndBoundedClaim", testCapacityAndBoundedClaim},
		{"ListTurns", testListTurns},
		{"SetDelivery", testSetDelivery},
		{"NoticeStatesHandlesEmptyRunsOrBranches", testNoticeStatesHandlesEmptyRunsOrBranches},
	} {
		t.Run(c.name, func(t *testing.T) {
			matrix.Run(t, []store.Migrations{inboxdata.Migrations()}, func(t *testing.T, db store.DB) {
				c.fn(t, newHarness(t, db))
			})
		})
	}
}

// clock is a settable app.Clock.
type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

type harness struct {
	t     *testing.T
	db    store.DB
	st    *inboxdata.Store
	svc   *app.Service // inbox's Service on st, which holds the claim reads
	clock *clock
	rec   *recorder
}

var t0 = time.Date(2026, 10, 30, 9, 0, 0, 0, time.UTC)

func newHarness(t *testing.T, db store.DB) *harness {
	st := inboxdata.New(db)
	return &harness{t: t, db: db, st: st, svc: app.NewService(st.Bind, st), clock: &clock{now: t0}, rec: &recorder{}}
}

// tx runs fn on Repos bound to one outer Tx, as host's compositions do.
func (h *harness) tx(fn func(r app.Repos) error) error {
	sink := &txFacts{}
	err := h.db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error { return fn(h.st.Bind(tx, sink)) })
	if err == nil {
		h.rec.add(sink.fs...)
	}
	return err
}

func must(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: err = %v, want %v", what, err, want)
	}
}
