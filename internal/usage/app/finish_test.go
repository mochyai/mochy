package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/usage/domain"
)

var reported = domain.TokenUsage{Known: true, Input: 100, CachedInput: 40, Output: 20, Reasoning: 5}

func finishIn(id domain.RequestID, u domain.TokenUsage, f *Failure) FinishInput {
	return FinishInput{RequestID: id, Usage: u, Failure: f}
}

func TestFinishOutcome(t *testing.T) {
	tests := []struct {
		name string
		f    *Failure
		want domain.Status
	}{
		{"nil failure completes", nil, domain.StatusCompleted},
		{"cancelled", &Failure{Cancelled: true}, domain.StatusCancelled},
		{"other failure fails", &Failure{}, domain.StatusFailed},
	}
	for _, tt := range tests {
		e := newEnv()
		e.mustBegin(t, beginIn("q1"))
		e.clock.now = t0.Add(time.Second)
		if err := e.finish.Do(context.Background(), finishIn("q1", reported, tt.f)); err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		s := e.snap(t, "q1")
		if s.Status != tt.want || s.Usage != domain.TokenUsage(reported) || s.Late || !s.EndedAt.Equal(t0.Add(time.Second)) {
			t.Errorf("%s: record = %+v", tt.name, s)
		}
	}
}

func TestFinishErrors(t *testing.T) {
	ctx := context.Background()
	e := newEnv()
	if err := e.finish.Do(ctx, finishIn("nope", reported, nil)); !errors.Is(err, domain.ErrNotBegun) {
		t.Errorf("not begun: %v", err)
	}
	e.mustBegin(t, beginIn("q1"))
	if err := e.finish.Do(ctx, finishIn("q1", domain.TokenUsage{Output: 1}, nil)); !errors.Is(err, domain.ErrInvalidUsage) {
		t.Errorf("counts on unknown usage: %v", err)
	}
	if s := e.snap(t, "q1"); s.Status != domain.StatusOpen {
		t.Errorf("invalid Finish changed record: %+v", s)
	}
}

func TestFinishReplayIsIdempotent(t *testing.T) {
	ctx := context.Background()
	e := newEnv()
	e.mustBegin(t, beginIn("q1"))
	if err := e.finish.Do(ctx, finishIn("q1", reported, nil)); err != nil {
		t.Fatal(err)
	}
	rows, ver, applies := len(e.db.rows), e.db.recs["q1"].ver, e.db.applies
	before := e.db.rows
	if err := e.finish.Do(ctx, finishIn("q1", reported, nil)); err != nil {
		t.Errorf("replay: %v", err)
	}
	if e.db.recs["q1"].ver != ver || e.db.applies != applies || len(e.db.rows) != rows {
		t.Errorf("replay wrote: ver %d->%d, applies %d->%d", ver, e.db.recs["q1"].ver, applies, e.db.applies)
	}
	for k, r := range before {
		if e.db.rows[k] != r {
			t.Errorf("replay changed row %v", k)
		}
	}
	if err := e.finish.Do(ctx, finishIn("q1", domain.TokenUsage{}, &Failure{})); !errors.Is(err, domain.ErrFinishConflict) {
		t.Errorf("different Finish: %v", err)
	}
}

func TestLateFinishOverridesInterrupted(t *testing.T) {
	ctx := context.Background()
	e := newEnv()
	e.mustBegin(t, beginIn("q1"))
	if err := e.hook(ctx, lease); err != nil {
		t.Fatal(err)
	}
	if s := e.snap(t, "q1"); s.Status != domain.StatusInterrupted {
		t.Fatalf("after hook: %+v", s)
	}
	e.fence[lease.Key] = lease.Gen + 1 // taken over: Finish must not need the fence
	if err := e.finish.Do(ctx, finishIn("q1", reported, nil)); err != nil {
		t.Fatal(err)
	}
	s := e.snap(t, "q1")
	if s.Status != domain.StatusCompleted || !s.Late || s.Usage != domain.TokenUsage(reported) {
		t.Errorf("record = %+v", s)
	}
	lin, _ := e.db.Run(ctx, "o1", "r1", domain.ScopeLineage)
	want := RunTotals{domain.Counts{Completed: 1}, domain.TokenUsage(reported).Counted()}
	if lin != want {
		t.Errorf("lineage = %+v, want %+v", lin, want)
	}
}

// A hook commits Interrupt between Finish's read and its Save: the retry
// rereads and upgrades instead of failing.
func TestFinishRacesInterrupt(t *testing.T) {
	e := newEnv()
	e.mustBegin(t, beginIn("q1"))
	e.db.beforeSave = func(db *fakeDB) { db.interruptStored("q1") }
	if err := e.finish.Do(context.Background(), finishIn("q1", reported, nil)); err != nil {
		t.Fatal(err)
	}
	if s := e.snap(t, "q1"); s.Status != domain.StatusCompleted || !s.Late {
		t.Errorf("record = %+v", s)
	}
	self, _ := e.db.Run(context.Background(), "o1", "r1", domain.ScopeSelf)
	if self.Counts != (domain.Counts{Completed: 1}) {
		t.Errorf("self counts = %+v", self.Counts)
	}
}

func TestFinishRetriesTransientConflicts(t *testing.T) {
	t.Run("retries transient ErrRetryable and succeeds", func(t *testing.T) {
		e := newEnv()
		e.mustBegin(t, beginIn("q1"))
		e.db.runs = 0
		e.db.txErrs = []error{store.ErrRetryable, store.ErrVersionConflict}
		if err := e.finish.Do(context.Background(), finishIn("q1", reported, nil)); err != nil {
			t.Fatalf("Finish.Do = %v, want success after retries", err)
		}
		if e.db.runs != 3 {
			t.Fatalf("runs = %d, want 3", e.db.runs)
		}
		if s := e.snap(t, "q1"); s.Status != domain.StatusCompleted {
			t.Fatalf("record status = %s, want completed", s.Status)
		}
	})

	t.Run("stops after retry budget exhausted", func(t *testing.T) {
		e := newEnv()
		e.mustBegin(t, beginIn("q1"))
		e.db.runs = 0
		e.db.txErrs = []error{store.ErrRetryable, store.ErrRetryable, store.ErrRetryable}
		err := e.finish.Do(context.Background(), finishIn("q1", reported, nil))
		if !errors.Is(err, store.ErrRetryable) {
			t.Fatalf("Finish.Do = %v, want ErrRetryable", err)
		}
		if e.db.runs != finishRetries {
			t.Fatalf("runs = %d, want %d", e.db.runs, finishRetries)
		}
	})
}

func TestFinishChargesSharedPoolAndLegacyEmptyBalanceID(t *testing.T) {
	ctx := context.Background()
	e := newEnv()
	price := domain.Price{Input: 10 * domain.MicroCredits}

	// Two distinct channels share one pool balance.
	for _, tc := range []struct {
		id  domain.RequestID
		ch  string
		tok int64
	}{
		{"p1", "managed:ch-a", 10},
		{"p2", "managed:ch-b", 15},
	} {
		in := beginIn(tc.id)
		in.Attribution.ChannelID = tc.ch
		in.Attribution.Price = price
		in.Metered = &Metered{Grant: 500, BalanceID: "managed:pool"}
		e.mustBegin(t, in)
		if err := e.finish.Do(ctx, finishIn(tc.id, domain.TokenUsage{Known: true, Input: tc.tok}, nil)); err != nil {
			t.Fatalf("finish %s: %v", tc.id, err)
		}
	}
	if got := e.db.balances["o1/managed:pool"]; got != 500-250 {
		t.Fatalf("shared pool balance = %d, want 250", got)
	}

	// Legacy/non-pooled row with BalanceID == "" charges ChannelID.
	leg := beginIn("legacy-1")
	leg.Attribution.ChannelID = "managed:legacy"
	leg.Attribution.Price = price
	leg.Metered = &Metered{Grant: 400}
	e.mustBegin(t, leg)
	if s := e.snap(t, "legacy-1"); s.Attribution.BalanceID != "" {
		t.Fatalf("legacy BalanceID = %q, want empty", s.Attribution.BalanceID)
	}
	if err := e.finish.Do(ctx, finishIn("legacy-1", domain.TokenUsage{Known: true, Input: 5}, nil)); err != nil {
		t.Fatalf("finish legacy: %v", err)
	}
	if got := e.db.balances["o1/managed:legacy"]; got != 350 {
		t.Fatalf("legacy balance = %d, want 350", got)
	}
}
