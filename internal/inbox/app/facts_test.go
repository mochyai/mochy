package app

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

func TestDecodeFactRoundTrip(t *testing.T) {
	t.Parallel()
	facts := []Fact{
		ItemQueuedV1{Item: "it1", Owner: "o", Branch: "b", Kind: domain.Turn, Mode: domain.SendNow, Seq: 3},
		ItemWithdrawnV1{Item: "it1", Owner: "o", Branch: "b"},
		ItemsClaimedV1{Branch: "b", Run: "r", Items: []domain.ItemID{"it1", "it2"}},
		QuestionAskedV1{Question: "q", Owner: "o", Branch: "b", RootBranch: "b", Run: "r", RootRun: "r",
			Kind: domain.KindApproval, Subject: "m1", Deadline: t0},
	}
	for _, f := range facts {
		data, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		got, err := DecodeFact(f.FactType(), f.FactVersion(), data)
		if err != nil || !reflect.DeepEqual(got, f) {
			t.Errorf("%s: got %+v, %v", f.FactType(), got, err)
		}
	}
}

func TestDecodeFactUpcastsMissingKind(t *testing.T) {
	t.Parallel()
	asked, err := DecodeFact(TypeQuestionAsked, 1, []byte(`{"question":"q","deadline":"2026-10-30T12:00:00Z"}`))
	if a, ok := asked.(QuestionAskedV1); err != nil || !ok || a.Kind != domain.KindQuestion {
		t.Fatalf("asked %+v, %v", asked, err)
	}
	tests := []struct {
		typ string
		ver int
	}{{"inbox.other", 1}, {"inbox.question_settled", 1}, {TypeItemQueued, 2}}
	for _, tt := range tests {
		if _, err := DecodeFact(tt.typ, tt.ver, []byte(`{}`)); !errors.Is(err, ErrUnknownFact) {
			t.Errorf("%s v%d: %v", tt.typ, tt.ver, err)
		}
	}
	if _, err := DecodeFact(TypeItemQueued, 1, []byte(`{`)); err == nil {
		t.Error("bad json decoded")
	}
}

func TestPurgeAndForget(t *testing.T) {
	t.Parallel()
	db := newFakeDB()
	claimed, _ := enqueue(t, db, "b1", domain.Turn, domain.Queued, "k1")
	db.Do(ctx, func(r Repos) error { _, err := ClaimIn(ctx, r, "b1", "r1", domain.Admission); return err })
	pending, _ := enqueue(t, db, "b1", domain.Turn, domain.Queued, "k2")
	asked := ask(t, db, spec("r1", "c1"))
	db.presence[asked.PresenceKey()] = map[string]domain.Lease{"tab": {Client: "tab", Until: t0}}

	clock := &fakeClock{now: t0.Add(DefaultRetention + time.Hour)}
	if err := NewPurge(db.deps(), clock).Do(ctx, DefaultRetention); err != nil {
		t.Fatal(err)
	}
	_, claimedLeft := db.items[claimed.ID()]
	_, pendingLeft := db.items[pending.ID()]
	_, askedLeft := db.qs[asked.ID()]
	if claimedLeft || !pendingLeft || !askedLeft || len(db.presence) != 0 {
		t.Errorf("after purge: claimed %v pending %v asked %v presence %d",
			claimedLeft, pendingLeft, askedLeft, len(db.presence))
	}
	if err := db.Do(ctx, func(r Repos) error { return ForgetBranches(ctx, r, []kernel.BranchID{"b1"}) }); err != nil {
		t.Fatal(err)
	}
	if len(db.items) != 0 || len(db.qs) != 0 {
		t.Errorf("after forget: %d items %d questions", len(db.items), len(db.qs))
	}
}
