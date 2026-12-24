package app

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

func enqueue(t *testing.T, db *fakeDB, b kernel.BranchID, k domain.ItemKind, m domain.Mode, key domain.IdempotencyKey) (domain.Item, bool) {
	t.Helper()
	c := domain.Content{Text: "hi"}
	if k == domain.TaskNotice {
		c.Notice = domain.Notice{Source: "background_task:" + string(key), Status: "completed"}
	}
	var it domain.Item
	var inserted bool
	err := db.Do(ctx, func(r Repos) (err error) {
		it, inserted, err = EnqueueIn(ctx, r, t0, NewItem{Owner: "alice", Branch: b, Kind: k,
			Content: c, Mode: m, Key: key})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return it, inserted
}

// EnqueueIn keeps a Turn's mode and numbers it; ending the questions a
// SendNow Turn supersedes is run's. A retry of the key is not a
// new turn.
func TestEnqueueInTurn(t *testing.T) {
	t.Parallel()
	db := newFakeDB()
	notice, _ := enqueue(t, db, "b1", domain.TaskNotice, domain.Queued, "e1")
	plain, _ := enqueue(t, db, "b1", domain.Turn, domain.NextCall, "k0")
	if notice.Mode() != domain.Queued || plain.Mode() != domain.NextCall {
		t.Fatal("modes changed")
	}
	turn, inserted := enqueue(t, db, "b1", domain.Turn, domain.SendNow, "k1")
	if !inserted || turn.Mode() != domain.SendNow || turn.Seq() != 3 {
		t.Fatalf("turn = %+v inserted %v", turn.Snapshot(), inserted)
	}
	queued, ok := db.facts[len(db.facts)-1].(ItemQueuedV1)
	if !ok || queued.Mode != domain.SendNow || queued.Seq != 3 {
		t.Errorf("queued fact = %+v", db.facts[len(db.facts)-1])
	}
	facts := len(db.facts)
	again, inserted := enqueue(t, db, "b1", domain.Turn, domain.SendNow, "k1")
	if inserted || again.ID() != turn.ID() || len(db.facts) != facts {
		t.Errorf("retry: inserted %v, facts +%d", inserted, len(db.facts)-facts)
	}
	// The old system queued a turn without text or files too.
	err := db.Do(ctx, func(r Repos) error {
		_, _, err := EnqueueIn(ctx, r, t0, NewItem{Owner: "alice", Branch: "b1", Kind: domain.Turn, Mode: domain.Queued, Key: "k9"})
		return err
	})
	if err != nil {
		t.Errorf("empty turn: %v", err)
	}
}

// EnqueueIn stores a TaskNotice's Notice and refuses one without it.
func TestEnqueueInTaskNotice(t *testing.T) {
	t.Parallel()
	db := newFakeDB()
	notice, _ := enqueue(t, db, "b1", domain.TaskNotice, domain.Queued, "e1")
	want := domain.Notice{Source: "background_task:e1", Status: "completed"}
	if got := notice.Content().Notice; got != want {
		t.Fatalf("stored notice %+v, want %+v", got, want)
	}
	if !strings.Contains(notice.ModelText(), `source="background_task:e1" status="completed"`) {
		t.Errorf("model text %q", notice.ModelText())
	}
	err := db.Do(ctx, func(r Repos) error {
		_, _, err := EnqueueIn(ctx, r, t0, NewItem{Owner: "alice", Branch: "b1", Kind: domain.TaskNotice,
			Mode: domain.Queued, Key: "e2", Content: domain.Content{Text: "done"}})
		return err
	})
	if !errors.Is(err, domain.ErrInvalidItem) {
		t.Errorf("notice without source and status: %v", err)
	}
}

func TestClaimIn(t *testing.T) {
	t.Parallel()
	db := newFakeDB()
	queued, _ := enqueue(t, db, "b1", domain.Turn, domain.Queued, "k1")
	now, _ := enqueue(t, db, "b1", domain.Turn, domain.Queued, "k2")
	notice, _ := enqueue(t, db, "b1", domain.TaskNotice, domain.Queued, "e1")
	if err := db.Do(ctx, func(r Repos) error { return PromoteIn(ctx, r, now.ID()) }); err != nil {
		t.Fatal(err)
	}
	claim := func(run kernel.RunID, at domain.Boundary) []domain.ItemID {
		var got []domain.Item
		if err := db.Do(ctx, func(r Repos) (err error) { got, err = ClaimIn(ctx, r, "b1", run, at); return err }); err != nil {
			t.Fatal(err)
		}
		var ids []domain.ItemID
		for _, it := range got {
			ids = append(ids, it.ID())
		}
		return ids
	}
	if got := claim("r1", domain.RoundBoundary); !slices.Equal(got, []domain.ItemID{now.ID(), notice.ID()}) {
		t.Fatalf("round boundary claimed %v", got)
	}
	f, ok := db.facts[len(db.facts)-1].(ItemsClaimedV1)
	if !ok || f.Run != "r1" || len(f.Items) != 2 {
		t.Errorf("claimed fact = %+v", db.facts[len(db.facts)-1])
	}
	if left, _ := db.repos().Items.Pending(ctx, "b1"); len(left) == 0 {
		t.Error("queued turn left is not pending")
	}
	facts := len(db.facts)
	if got := claim("r1", domain.RoundBoundary); got != nil || len(db.facts) != facts {
		t.Errorf("empty batch claimed %v, facts +%d", got, len(db.facts)-facts)
	}
	if got := claim("r2", domain.Admission); !slices.Equal(got, []domain.ItemID{queued.ID()}) {
		t.Errorf("run start claimed %v", got)
	}
	if left, _ := db.repos().Items.Pending(ctx, "b1"); len(left) != 0 {
		t.Errorf("empty queue has %d pending", len(left))
	}
	if err := db.Do(ctx, func(r Repos) error { return PromoteIn(ctx, r, queued.ID()) }); !errors.Is(err, domain.ErrItemClaimed) {
		t.Errorf("promote claimed: %v", err)
	}
}

func TestWithdrawItem(t *testing.T) {
	t.Parallel()
	db := newFakeDB()
	it, _ := enqueue(t, db, "b1", domain.Turn, domain.Queued, "k1")
	cmd := NewWithdrawItem(db.deps())
	if err := cmd.Do(ctx, bob, it.ID()); !errors.Is(err, ErrNotFound) {
		t.Errorf("bob withdraws: %v", err)
	}
	if err := cmd.Do(ctx, alice, it.ID()); err != nil {
		t.Fatal(err)
	}
	if _, ok := db.facts[len(db.facts)-1].(ItemWithdrawnV1); !ok {
		t.Errorf("fact = %T", db.facts[len(db.facts)-1])
	}
	facts := len(db.facts)
	if err := cmd.Do(ctx, alice, it.ID()); err != nil || len(db.facts) != facts {
		t.Errorf("withdraw twice: %v facts +%d", err, len(db.facts)-facts)
	}
	claimed, _ := enqueue(t, db, "b1", domain.Turn, domain.Queued, "k2")
	db.Do(ctx, func(r Repos) error { _, err := ClaimIn(ctx, r, "b1", "r1", domain.Admission); return err })
	if err := cmd.Do(ctx, alice, claimed.ID()); !errors.Is(err, domain.ErrItemClaimed) {
		t.Errorf("withdraw claimed: %v", err)
	}
}
