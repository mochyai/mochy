package data_test

import (
	"context"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

func TestGardenStateRoundTripAndReset(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		o := newOwner()
		scope := domain.DefaultScopeID
		otherOwner := newOwner()
		const prefix = "sys:garden:"

		countGardenRows := func(owner string, sc string) int {
			t.Helper()
			var n, legacy int
			err := db.Read(t.Context(), func(_ context.Context, h store.Snapshot) error {
				if err := query.Of(h).QueryRow(
					`SELECT COUNT(*) FROM memory_garden_state WHERE owner = ? AND scope_id = ?`,
					owner, sc,
				).Scan(&n); err != nil {
					return err
				}
				return query.Of(h).QueryRow(
					`SELECT COUNT(*) FROM memory_migrated WHERE owner = ? AND scope_id = ? AND substr(source_key, 1, ?) = ?`,
					owner, sc, len(prefix), prefix,
				).Scan(&legacy)
			})
			must(t, "count garden rows", err)
			if legacy != n {
				t.Fatalf("legacy sys:garden:* mirror rows = %d, want %d (matching memory_garden_state)", legacy, n)
			}
			return n
		}

		// Empty scope returns zero GardenState.
		var got domain.GardenState
		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			var err error
			got, err = v2.GetGardenState(o, "", 0)
			return err
		})
		if got != (domain.GardenState{}) {
			t.Fatalf("empty scope garden state = %+v, want zero", got)
		}

		// Seed unrelated memory_migrated keys (including an uppercase lookalike
		// that SQLite's case-insensitive LIKE would match) and another owner's
		// garden state to ensure GetGardenState/SaveGardenState stay strictly
		// scoped and case-sensitive.
		seedAt := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
		otherRun := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			for _, key := range []string{"card-1", "sys:backfill_pending", "SYS:GARDEN:other"} {
				if _, err := v2.MarkMigrated(o, scope, key, seedAt); err != nil {
					return err
				}
			}
			if err := v2.LockScope(otherOwner, scope); err != nil {
				return err
			}
			return v2.SaveGardenState(otherOwner, scope, 0, domain.GardenState{
				LastRunAt:  &otherRun,
				LastDigest: "other-digest",
			}, otherRun)
		})

		// Uppercase lookalike key must not be read by GetGardenState.
		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			var err error
			got, err = v2.GetGardenState(o, scope, 0)
			return err
		})
		if got != (domain.GardenState{}) {
			t.Fatalf("garden state matched uppercase lookalike key: %+v", got)
		}

		// Save populated GardenState (all fields including ActiveRunID,
		// BaselineRunID, Failed) with non-UTC timestamps; read back and verify
		// UTC normalization and exact field equality.
		plus8 := time.FixedZone("UTC+8", 8*3600)
		lastRun := time.Date(2026, 11, 5, 18, 30, 15, 0, plus8)
		nextDue := time.Date(2026, 11, 6, 18, 30, 15, 0, plus8)
		want := domain.GardenState{
			LastRunAt:     &lastRun,
			LastDigest:    "abc123digest",
			NextDueAt:     &nextDue,
			ActiveRunID:   kernel.RunID("run-active-1"),
			BaselineRunID: kernel.RunID("run-base-1"),
			Failed:        true,
		}
		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			if err := v2.LockScope(o, scope); err != nil {
				return err
			}
			return v2.SaveGardenState(o, "", 0, want, lastRun)
		})
		// memory_garden_state mirrors a single sys:garden:* row into
		// memory_migrated for two-step retirement rollback compatibility.
		if n := countGardenRows(string(o), scope); n != 1 {
			t.Fatalf("garden mirror row count after initial save = %d, want 1", n)
		}

		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			var err error
			got, err = v2.GetGardenState(o, scope, 0)
			return err
		})
		assertGardenStateEqual(t, got, domain.GardenState{
			LastRunAt:     ptrTime(lastRun.UTC()),
			LastDigest:    "abc123digest",
			NextDueAt:     ptrTime(nextDue.UTC()),
			ActiveRunID:   kernel.RunID("run-active-1"),
			BaselineRunID: kernel.RunID("run-base-1"),
			Failed:        true,
		})

		// Update GardenState: overwrites cleanly without leaving duplicate rows.
		nextDue2 := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
		updated := domain.GardenState{
			LastDigest:    "def456digest",
			NextDueAt:     &nextDue2,
			BaselineRunID: kernel.RunID("run-base-2"),
		}
		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			if err := v2.LockScope(o, scope); err != nil {
				return err
			}
			return v2.SaveGardenState(o, scope, 0, updated, nextDue2)
		})
		if n := countGardenRows(string(o), scope); n != 1 {
			t.Fatalf("garden mirror row count after update = %d, want 1", n)
		}
		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			var err error
			got, err = v2.GetGardenState(o, scope, 0)
			return err
		})
		assertGardenStateEqual(t, got, updated)

		// Unrelated memory_migrated keys (including uppercase lookalike) and
		// other owner's state must remain intact.
		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			for _, key := range []string{"card-1", "sys:backfill_pending", "SYS:GARDEN:other"} {
				ok, err := v2.Migrated(o, scope, key)
				if err != nil {
					return err
				}
				if !ok {
					t.Fatalf("unrelated key %q disappeared after SaveGardenState", key)
				}
			}
			otherGot, err := v2.GetGardenState(otherOwner, scope, 0)
			if err != nil {
				return err
			}
			assertGardenStateEqual(t, otherGot, domain.GardenState{
				LastRunAt:  &otherRun,
				LastDigest: "other-digest",
			})
			return nil
		})

		// Save zero GardenState clears the row without touching unrelated keys.
		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			if err := v2.LockScope(o, scope); err != nil {
				return err
			}
			return v2.SaveGardenState(o, scope, 0, domain.GardenState{}, nextDue2)
		})
		if n := countGardenRows(string(o), scope); n != 0 {
			t.Fatalf("garden row count after zero save = %d, want 0", n)
		}
		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			var err error
			got, err = v2.GetGardenState(o, scope, 0)
			if err != nil {
				return err
			}
			if got != (domain.GardenState{}) {
				t.Fatalf("garden state after zero save = %+v, want zero", got)
			}
			for _, key := range []string{"card-1", "SYS:GARDEN:other"} {
				ok, err := v2.Migrated(o, scope, key)
				if err != nil {
					return err
				}
				if !ok {
					t.Fatalf("unrelated key %q disappeared after zero SaveGardenState", key)
				}
			}
			return nil
		})

		// Save again with only Failed/ActiveRunID/BaselineRunID variants (tests
		// epoch fallback for migrated_at when both timestamps are nil), then
		// verify ResetScope wipes GardenState cleanly.
		for _, nonZero := range []domain.GardenState{
			{ActiveRunID: kernel.RunID("run-only-active")},
			{BaselineRunID: kernel.RunID("run-only-base")},
			{Failed: true},
		} {
			v2Tx(t, db, func(v2 *memorydata.V2Store) error {
				if err := v2.LockScope(o, scope); err != nil {
					return err
				}
				return v2.SaveGardenState(o, scope, 0, nonZero, nextDue2)
			})
			v2Tx(t, db, func(v2 *memorydata.V2Store) error {
				var err error
				got, err = v2.GetGardenState(o, scope, 0)
				return err
			})
			assertGardenStateEqual(t, got, nonZero)
		}

		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			_, err := v2.ResetScope(o, scope)
			return err
		})
		if n := countGardenRows(string(o), scope); n != 0 {
			t.Fatalf("garden row count after ResetScope = %d, want 0", n)
		}
		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			var err error
			got, err = v2.GetGardenState(o, scope, 0)
			return err
		})
		if got != (domain.GardenState{}) {
			t.Fatalf("garden state after ResetScope = %+v, want zero", got)
		}
	})
}

func ptrTime(t time.Time) *time.Time { return &t }

func assertGardenStateEqual(t *testing.T, got, want domain.GardenState) {
	t.Helper()
	if got.LastDigest != want.LastDigest ||
		got.ActiveRunID != want.ActiveRunID ||
		got.BaselineRunID != want.BaselineRunID ||
		got.Failed != want.Failed {
		t.Fatalf("garden state mismatch:\n got: %+v\nwant: %+v", got, want)
	}
	assertTimePtrEqual(t, "LastRunAt", got.LastRunAt, want.LastRunAt)
	assertTimePtrEqual(t, "NextDueAt", got.NextDueAt, want.NextDueAt)
}

func assertTimePtrEqual(t *testing.T, field string, got, want *time.Time) {
	t.Helper()
	if (got == nil) != (want == nil) {
		t.Fatalf("%s mismatch: got %v, want %v", field, got, want)
	}
	if got == nil {
		return
	}
	if !got.Equal(*want) || got.Location() != time.UTC {
		t.Fatalf("%s = %v (%v), want %v (UTC)", field, *got, got.Location(), *want)
	}
}
