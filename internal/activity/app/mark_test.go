package app

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

var alice = kernel.Principal{Owner: "o"}

// endedBranch is branch b of owner o after its first run ended (its
// LastEndedSeq is 1); its tree at version 1.
func endedBranch(t *testing.T) *fakeStore {
	t.Helper()
	s := newFakeStore()
	mustProject(t, s, fork("o", "t", "b", domain.OriginUser), domain.RunStarted{Branch: "b", Run: "r1"},
		domain.RunEnded{Branch: "b", Run: "r1"})
	s.hints = nil
	return s
}

func TestMarkReadIdempotent(t *testing.T) {
	t.Parallel()
	s := endedBranch(t)
	ctx := context.Background()
	mr := NewMarkRead(s, s.Bind)
	if err := mr.Do(ctx, alice, "b", 1); err != nil {
		t.Fatal(err)
	}
	if got := s.receipt("o", "b"); got.ReadSeq != 1 || got.ManualUnread {
		t.Fatalf("receipt = %+v", got)
	}
	if s.version("o", "t") != 2 || len(s.hints) != 1 {
		t.Fatalf("version %d hints %v; want 2, one hint", s.version("o", "t"), s.hints)
	}
	for _, upTo := range []kernel.Seq{1, 0} {
		if err := mr.Do(ctx, alice, "b", upTo); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.receipt("o", "b"); got.ReadSeq != 1 || s.version("o", "t") != 2 || len(s.hints) != 1 {
		t.Fatalf("repeat MarkRead changed state: receipt %+v version %d hints %v", got, s.version("o", "t"), s.hints)
	}
}

func TestMarkNotFound(t *testing.T) {
	t.Parallel()
	s := endedBranch(t)
	mustProject(t, s, fork("o", "t", "gone", domain.OriginUser), domain.BranchDeleted{Branch: "gone"})
	before := s.version("o", "t")
	tests := []struct {
		name string
		p    kernel.Principal
		b    kernel.BranchID
	}{
		{"missing", alice, "nope"},
		{"deleted", alice, "gone"},
		{"other owner", kernel.Principal{Owner: "mallory"}, "b"},
	}
	for _, tt := range tests {
		for name, err := range map[string]error{
			"read":   NewMarkRead(s, s.Bind).Do(context.Background(), tt.p, tt.b, 9),
			"unread": NewMarkUnread(s, s.Bind).Do(context.Background(), tt.p, tt.b),
		} {
			if !errors.Is(err, domain.ErrEntryNotFound) {
				t.Errorf("%s %s: err = %v; want ErrEntryNotFound", tt.name, name, err)
			}
		}
	}
	if s.version("o", "t") != before || len(s.receipts) != 0 {
		t.Fatalf("not-found marks wrote: version %d receipts %v", s.version("o", "t"), s.receipts)
	}
}

func TestMarkRetriesConflict(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		conflicts int
		wantErr   error
		readSeq   kernel.Seq
	}{
		{"succeeds on third attempt", markAttempts - 1, nil, 1},
		{"gives up after attempts", markAttempts, domain.ErrVersionConflict, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := endedBranch(t)
			s.conflicts = tt.conflicts
			err := NewMarkRead(s, s.Bind).Do(context.Background(), alice, "b", 1)
			if !errors.Is(err, tt.wantErr) || s.receipt("o", "b").ReadSeq != tt.readSeq {
				t.Fatalf("err %v readSeq %d; want %v %d", err, s.receipt("o", "b").ReadSeq, tt.wantErr, tt.readSeq)
			}
			if tt.wantErr != nil && len(s.hints) != 0 {
				t.Fatalf("failed mark published %v", s.hints)
			}
		})
	}
}

type hookEntries struct {
	EntryRepo
	afterFirstGet func()
	seen          bool
}

func (h *hookEntries) Get(ctx context.Context, b kernel.BranchID) (domain.Entry, bool, error) {
	e, ok, err := h.EntryRepo.Get(ctx, b)
	if !h.seen && h.afterFirstGet != nil {
		h.seen = true
		h.afterFirstGet()
	}
	return e, ok, err
}

// A deletion committing between the initial entry lookup and the tree lock
// aborts with ErrEntryNotFound before touching receipts or bumping the tree.
func TestMarkAbortsWhenDeletedBeforeTreeLock(t *testing.T) {
	t.Parallel()
	t.Run("tree deleted during mark", func(t *testing.T) {
		s := endedBranch(t)
		s.failBump = errors.New("unexpected bump")
		var saved bool
		bind := func(tx store.Tx) Repos {
			r := s.Bind(tx)
			r.Entries = &hookEntries{EntryRepo: r.Entries, afterFirstGet: func() {
				delete(s.entries, "b")
				delete(s.trees, treeKey{"o", "t"})
			}}
			r.Receipts = spySaveReceipts{ReceiptRepo: r.Receipts, saved: &saved}
			return r
		}
		err := NewMarkUnread(s, bind).Do(context.Background(), alice, "b")
		if !errors.Is(err, domain.ErrEntryNotFound) {
			t.Fatalf("err = %v; want ErrEntryNotFound", err)
		}
		if saved || len(s.hints) != 0 {
			t.Fatalf("deleted tree mark wrote: saved=%v hints=%v", saved, s.hints)
		}
	})

	t.Run("branch deleted from multi-branch tree during mark", func(t *testing.T) {
		s := endedBranch(t)
		mustProject(t, s, forkAt("o", "t", "keep", "b", 0), say("keep", 1, "user", "keep", t0))
		s.hints = nil
		s.failBump = errors.New("unexpected bump")
		var saved bool
		bind := func(tx store.Tx) Repos {
			r := s.Bind(tx)
			r.Entries = &hookEntries{EntryRepo: r.Entries, afterFirstGet: func() {
				delete(s.entries, "b")
			}}
			r.Receipts = spySaveReceipts{ReceiptRepo: r.Receipts, saved: &saved}
			return r
		}
		err := NewMarkRead(s, bind).Ended(context.Background(), alice, "b")
		if !errors.Is(err, domain.ErrEntryNotFound) {
			t.Fatalf("err = %v; want ErrEntryNotFound", err)
		}
		if saved || len(s.hints) != 0 {
			t.Fatalf("deleted branch mark wrote: saved=%v hints=%v", saved, s.hints)
		}
	})
}

type spySaveReceipts struct {
	ReceiptRepo
	saved *bool
}

func (s spySaveReceipts) Save(ctx context.Context, r domain.ReadReceipt, expected Rev) error {
	*s.saved = true
	return s.ReceiptRepo.Save(ctx, r, expected)
}
