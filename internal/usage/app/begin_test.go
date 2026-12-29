package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/usage/domain"
)

var (
	t0    = time.Date(2026, 10, 30, 12, 34, 0, 0, time.UTC)
	lease = kernel.LeaseRef{Key: "exec:e1", Gen: 3}
)

type env struct {
	db     *fakeDB
	fence  map[string]int64 // the fake store's current Gen per lease key
	clock  *fakeClock
	begin  *Begin
	finish *Finish
}

func newEnv() *env {
	db, c := newFakeDB(), &fakeClock{now: t0}
	db.gens[lease.Key] = lease.Gen
	return &env{db: db, fence: db.gens, clock: c, begin: NewBegin(db, db.bind, c), finish: NewFinish(db, db.bind, c)}
}

func attr(run, root, parent kernel.RunID) domain.Attribution {
	return domain.Attribution{
		Owner: "o1", TreeID: "t1", BranchID: "b1",
		Lineage: domain.Lineage{RunID: run, RootRunID: root, ParentRunID: parent},
		Purpose: "run", CatalogModelID: "m1", ChannelID: "c1", UpstreamModel: "up-1",
	}
}

func beginIn(id domain.RequestID) BeginInput {
	return BeginInput{RequestID: id, Lease: lease, Attribution: attr("r1", "r1", "")}
}

func (e *env) mustBegin(t *testing.T, in BeginInput) {
	t.Helper()
	if err := e.begin.Do(context.Background(), in); err != nil {
		t.Fatalf("Begin(%s) = %v", in.RequestID, err)
	}
}

func (e *env) snap(t *testing.T, id domain.RequestID) domain.Snapshot {
	t.Helper()
	s, ok := e.db.recs[id]
	if !ok {
		t.Fatalf("no record %s", id)
	}
	return s.snap
}

func TestBeginCommitsOpenRecord(t *testing.T) {
	e := newEnv()
	in := beginIn("q1")
	in.Attribution.AttemptID = "forged#9"
	e.mustBegin(t, in)
	s := e.snap(t, "q1")
	if s.Status != domain.StatusOpen || s.Attribution.AttemptID != domain.AttemptIDOf(lease) || !s.StartedAt.Equal(t0) {
		t.Errorf("record = %+v", s)
	}
	self, _ := e.db.Run(context.Background(), "o1", "r1", domain.ScopeSelf)
	if self.Counts != (domain.Counts{Open: 1}) {
		t.Errorf("self counts = %+v", self.Counts)
	}
}

func TestBeginRepeat(t *testing.T) {
	ctx := context.Background()
	other := beginIn("q1")
	other.Attribution.ChannelID = "c2"
	stale := beginIn("q2")
	stale.Lease.Gen = 2
	invalid := beginIn("q3")
	invalid.Attribution.Purpose = ""
	tests := []struct {
		name string
		in   BeginInput
		err  error
	}{
		{"same attribution is a no-op", beginIn("q1"), nil},
		{"other attribution conflicts", other, domain.ErrBeginConflict},
		{"stale lease is rejected", stale, store.ErrLeaseLost},
		{"invalid attribution", invalid, domain.ErrInvalidAttribution},
	}
	for _, tt := range tests {
		e := newEnv()
		e.mustBegin(t, beginIn("q1"))
		applies := e.db.applies
		if err := e.begin.Do(ctx, tt.in); !errors.Is(err, tt.err) {
			t.Errorf("%s: Begin = %v, want %v", tt.name, err, tt.err)
		}
		if len(e.db.recs) != 1 || e.db.applies != applies {
			t.Errorf("%s: %d records, %d applies; want 1, %d", tt.name, len(e.db.recs), e.db.applies, applies)
		}
	}
}

// A Begin whose COMMIT landed but whose acknowledgement was lost is redone
// under its declared fence; the redo finds its own record and returns nil,
// so the request may be sent.
func TestBeginLostAckRedone(t *testing.T) {
	e := newEnv()
	e.db.lostAck = true
	e.mustBegin(t, beginIn("q1"))
	if e.db.runs != 2 || len(e.db.recs) != 1 || e.db.applies != 1 {
		t.Errorf("runs %d, records %d, applies %d; want 2, 1, 1", e.db.runs, len(e.db.recs), e.db.applies)
	}
}

func TestBeginInsertRace(t *testing.T) {
	for _, tt := range []struct {
		name    string
		channel string
		err     error
	}{{"same", "c1", nil}, {"different", "c9", domain.ErrBeginConflict}} {
		e := newEnv()
		e.db.beforeInsert = func(db *fakeDB) {
			in := beginIn("q1")
			in.Attribution.ChannelID = tt.channel
			in.Attribution.AttemptID = domain.AttemptIDOf(lease)
			r, _, _ := domain.Begin(in.RequestID, in.Attribution, t0)
			db.recs["q1"] = stored{r.Snapshot(), 1}
		}
		if err := e.begin.Do(context.Background(), beginIn("q1")); !errors.Is(err, tt.err) {
			t.Errorf("%s: Begin = %v, want %v", tt.name, err, tt.err)
		}
		if e.db.applies != 0 {
			t.Errorf("%s: loser applied rollups", tt.name)
		}
	}
}

// TestBeginInsertErrExistsUnmatchedReturnsError verifies that if Insert
// reports ErrExists and matchExisting finds no matching row (for example a
// concurrent delete/purge race), Begin.Do returns ErrExists instead of nil.
func TestBeginInsertErrExistsUnmatchedReturnsError(t *testing.T) {
	e := newEnv()
	e.db.insertErr = ErrExists
	if err := e.begin.Do(context.Background(), beginIn("q-race")); !errors.Is(err, ErrExists) {
		t.Fatalf("Begin = %v, want ErrExists", err)
	}
	if e.db.applies != 0 {
		t.Fatalf("applies = %d, want 0", e.db.applies)
	}
}

// hook runs MarkInterrupted in its own Tx, as usage/worker does.
func (e *env) hook(ctx context.Context, l kernel.LeaseRef) error {
	return inTx(ctx, e.db, e.db.bind, func(ctx context.Context, r Repos) error {
		return NewMarkInterrupted().Do(ctx, r, l, t0)
	})
}

func TestBeginSharedBalanceIDAndMatchBegin(t *testing.T) {
	ctx := context.Background()
	e := newEnv()

	// Pooled channel stores BalanceID on Attribution and admits against BalanceID.
	in1 := beginIn("q-pool-1")
	in1.Attribution.ChannelID = "managed:ch-a"
	in1.Metered = &Metered{Grant: 500, BalanceID: "managed:shared"}
	e.mustBegin(t, in1)
	if s := e.snap(t, "q-pool-1"); s.Attribution.ChannelID != "managed:ch-a" || s.Attribution.BalanceID != "managed:shared" {
		t.Fatalf("pooled record attribution = %+v", s.Attribution)
	}
	if got := e.db.balances["o1/managed:shared"]; got != 500 {
		t.Fatalf("shared balance = %d, want 500", got)
	}
	if _, ok := e.db.balances["o1/managed:ch-a"]; ok {
		t.Fatalf("channel-specific balance must not be created for pooled request")
	}

	// Repeating the same pooled Begin is idempotent; changing BalanceID conflicts.
	if err := e.begin.Do(ctx, in1); err != nil {
		t.Fatalf("idempotent repeat = %v, want nil", err)
	}
	mismatch := in1
	mismatch.Metered = &Metered{Grant: 500, BalanceID: "managed:other-pool"}
	if err := e.begin.Do(ctx, mismatch); !errors.Is(err, domain.ErrBeginConflict) {
		t.Fatalf("BalanceID mismatch = %v, want ErrBeginConflict", err)
	}
	unpooledMismatch := in1
	unpooledMismatch.Metered = &Metered{Grant: 500}
	if err := e.begin.Do(ctx, unpooledMismatch); !errors.Is(err, domain.ErrBeginConflict) {
		t.Fatalf("unpooled mismatch = %v, want ErrBeginConflict", err)
	}

	// Non-pooled (BalanceID == ChannelID) keeps Attribution.BalanceID empty.
	inEq := beginIn("q-eq")
	inEq.Attribution.ChannelID = "managed:solo"
	inEq.Metered = &Metered{Grant: 300, BalanceID: "managed:solo"}
	e.mustBegin(t, inEq)
	if s := e.snap(t, "q-eq"); s.Attribution.BalanceID != "" || s.Attribution.ChargeChannel() != "managed:solo" {
		t.Fatalf("equal BalanceID record = %+v", s.Attribution)
	}
	if got := e.db.balances["o1/managed:solo"]; got != 300 {
		t.Fatalf("solo balance = %d, want 300", got)
	}

	// Invalid BalanceID is rejected before writing.
	bad := beginIn("q-bad")
	bad.Attribution.ChannelID = "managed:ch-a"
	bad.Metered = &Metered{Grant: 500, BalanceID: "bad\x00pool"}
	if err := e.begin.Do(ctx, bad); !errors.Is(err, domain.ErrInvalidAttribution) {
		t.Fatalf("invalid BalanceID = %v, want ErrInvalidAttribution", err)
	}
}
