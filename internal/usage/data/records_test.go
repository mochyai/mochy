package data_test

import (
	"context"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/usage/app"
	"github.com/mochyai/mochy/internal/usage/domain"
)

// Subtests share one instance, so each uses its own owner and ids.

func testRecordRoundTrip(t *testing.T, db store.DB) {
	ref := kernel.LeaseRef{Key: "rt/lease", Gen: 3}
	for _, tc := range []struct {
		name string
		a    domain.Attribution
	}{
		{"full", attr("o-rt", ref)},
		{"no tree, run or thinking", func() domain.Attribution {
			a := attr("o-rt", ref)
			a.TreeID, a.BranchID, a.Lineage, a.ThinkingLevel = "", "", domain.Lineage{}, ""
			return a
		}()},
		{"tiered and search price", func() domain.Attribution {
			a := attr("o-rt", ref)
			a.Price = domain.Price{
				Input:      domain.ToMicro(1),
				Cached:     domain.ToMicro(0.1),
				CacheWrite: domain.ToMicro(1.25),
				Output:     domain.ToMicro(5),
				Search:     domain.ToMicro(0.01),
				Tiers: []domain.PriceTier{
					{AboveTokens: 100_000, Input: domain.ToMicro(2), Cached: domain.ToMicro(0.2), CacheWrite: domain.ToMicro(2.5), Output: domain.ToMicro(10)},
					{AboveTokens: 272_000, Input: domain.ToMicro(4), Cached: domain.ToMicro(0.4), CacheWrite: domain.ToMicro(5), Output: domain.ToMicro(15)},
				},
			}
			return a
		}()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := "rt-" + tc.name
			rec := begun(t, id, tc.a, t0)
			must(t, "insert", inTx(t, db, func(ctx context.Context, r app.Repos) error { return r.Records().Insert(ctx, rec) }))
			got, ver := get(t, db, id)
			if got == nil || ver != 1 {
				t.Fatalf("get = %v v%d, want record v1", got, ver)
			}
			sameSnap(t, "open", got.Snapshot(), rec.Snapshot())
			if _, _, err := rec.Finish(domain.Finish{Outcome: domain.OutcomeCompleted,
				Usage: domain.TokenUsage{Known: true, Input: 10, CachedInput: 4, CacheWrite: 2, Output: 7, Reasoning: 3, Searches: 2}},
				t0.Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			must(t, "save", inTx(t, db, func(ctx context.Context, r app.Repos) error { return r.Records().Save(ctx, rec, 1) }))
			got, ver = get(t, db, id)
			if ver != 2 {
				t.Fatalf("version after save = %d, want 2", ver)
			}
			sameSnap(t, "finished", got.Snapshot(), rec.Snapshot())
		})
	}
	if rec, ver := get(t, db, "rt-absent"); rec != nil || ver != 0 {
		t.Fatalf("missing record = %v v%d, want nil v0", rec, ver)
	}
}

func testInsertDuplicate(t *testing.T, db store.DB) {
	rec := begun(t, "dup-1", attr("o-dup", kernel.LeaseRef{Key: "dup", Gen: 1}), t0)
	must(t, "insert", inTx(t, db, func(ctx context.Context, r app.Repos) error { return r.Records().Insert(ctx, rec) }))
	// The duplicate is soft: the same Tx goes on and commits.
	must(t, "tx after duplicate", inTx(t, db, func(ctx context.Context, r app.Repos) error {
		wantErr(t, "insert again", r.Records().Insert(ctx, rec), app.ErrExists)
		got, _, err := r.Records().Get(ctx, rec.ID())
		if err == nil && got == nil {
			t.Error("record missing after duplicate insert")
		}
		return err
	}))
}

func testSaveCAS(t *testing.T, db store.DB) {
	rec := begun(t, "cas-1", attr("o-cas", kernel.LeaseRef{Key: "cas", Gen: 1}), t0)
	must(t, "insert", inTx(t, db, func(ctx context.Context, r app.Repos) error { return r.Records().Insert(ctx, rec) }))
	must(t, "tx after conflict", inTx(t, db, func(ctx context.Context, r app.Repos) error {
		wantErr(t, "stale save", r.Records().Save(ctx, rec, 7), store.ErrVersionConflict)
		return r.Records().Save(ctx, rec, 1)
	}))
	missing := begun(t, "cas-absent", attr("o-cas", kernel.LeaseRef{Key: "cas", Gen: 1}), t0)
	wantErr(t, "save missing", inTx(t, db, func(ctx context.Context, r app.Repos) error {
		return r.Records().Save(ctx, missing, 1)
	}), store.ErrVersionConflict)
}

func testOpenByAttempt(t *testing.T, db store.DB) {
	cur, other := kernel.LeaseRef{Key: "oba", Gen: 2}, kernel.LeaseRef{Key: "oba", Gen: 1}
	recs := []*domain.UsageRecord{
		begun(t, "oba-c", attr("o-oba", cur), t0),
		begun(t, "oba-a", attr("o-oba", cur), t0),
		begun(t, "oba-b", attr("o-oba", cur), t0), // finished below, so not open
		begun(t, "oba-x", attr("o-oba", other), t0),
	}
	must(t, "insert", inTx(t, db, func(ctx context.Context, r app.Repos) error {
		for _, rec := range recs {
			if err := r.Records().Insert(ctx, rec); err != nil {
				return err
			}
		}
		if _, _, err := recs[2].Finish(domain.Finish{Outcome: domain.OutcomeFailed}, t0); err != nil {
			return err
		}
		return r.Records().Save(ctx, recs[2], 1)
	}))
	var got []app.Versioned
	must(t, "open by attempt", inTx(t, db, func(ctx context.Context, r app.Repos) error {
		var err error
		got, err = r.Records().OpenByAttempt(ctx, domain.AttemptIDOf(cur))
		return err
	}))
	if len(got) != 2 || got[0].Record.ID() != "oba-a" || got[1].Record.ID() != "oba-c" || got[0].Version != 1 {
		t.Fatalf("open by attempt = %+v, want oba-a, oba-c at v1", got)
	}
}
