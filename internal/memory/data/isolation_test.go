package data_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/memory/domain"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
)

// isoOwner is what one owner of TestMemoryIsolatedPerOwner holds.
type isoOwner struct {
	f       *fx
	summary string
	cards   int
	due     time.Time // the shared branch's cursor
	used    time.Time // the shared card's last_used_at
	run     kernel.RunID
	docID   int64
	hash    string
}

// Memory is the owner's own. Two owners share one store, work queue and
// service, the scope, a branch id, a card path and a migration mark; each
// reads only its own state, settings, cursors, cards, marks, readiness and
// summary, schedules its own maintenance, holds its own librarian slot, and
// what one closes, turns off or resets touches nothing of the other's.
func TestMemoryIsolatedPerOwner(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		const scope = domain.DefaultScopeID
		shared := kernel.BranchID("b-shared-" + uniq())
		card := domain.GlobalCardsPrefix + "shared.md"
		alpha := &isoOwner{f: newFx(t, db), summary: "alpha-summary", cards: 2, run: "run-alpha-" + kernel.RunID(uniq())}
		beta := &isoOwner{f: alpha.f.peer(), summary: "beta-summary", cards: 1, run: "run-beta-" + kernel.RunID(uniq())}
		for i, o := range []*isoOwner{alpha, beta} {
			f := o.f
			f.enable(true)
			for n := range o.cards {
				rel := card
				if n > 0 {
					rel = domain.GlobalCardsPrefix + "own.md"
				}
				rec := f.putCard(rel, domain.Card{ID: "c-" + uniq(), Title: o.summary, Summary: o.summary, Origin: domain.OriginBackground, UpdatedAt: start, Body: o.summary})
				if n == 0 {
					o.docID = rec.DocID
					o.hash = rec.ContentHash
				}
			}
			f.advance(time.Duration(i) * time.Minute)
			o.due = f.clock.Now().Add(domain.IdleDelay)
			must(t, "run ended", db.InTx(f.ctx(), func(ctx context.Context, tx store.Tx) error {
				return f.svc.OnRunEnded(ctx, tx, rundomain.RunEnded{Run: kernel.RunID("r-" + uniq()), Owner: f.owner, Branch: shared,
					Kind: rundomain.KindUser, Succeeded: true})
			}))
			o.used = f.clock.Now().UTC()
			f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
				if err := r.V2.TouchCardUsed(f.owner, scope, o.docID, o.hash, o.used); err != nil {
					return err
				}
				if _, err := r.V2.MarkMigrated(f.owner, scope, isoMark, o.used); err != nil {
					return err
				}
				ok, err := r.V2.TryAcquireActiveRun(f.owner, scope, o.run, domain.ActiveTarget{Branch: shared, ToSeq: 1}, 0)
				if err == nil && !ok {
					err = errors.New("the slot is taken by the other owner")
				}
				return err
			})
		}
		isoCheckHolds(t, alpha, beta, shared, card)
		isoCheckHolds(t, beta, alpha, shared, card)

		// Alpha closes its cursor on the branch and turns memory off; beta keeps both.
		a := alpha.f
		a.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			_, err := r.V2.MarkCursorClosed(a.owner, scope, shared)
			return err
		})
		a.enable(false)
		a.inTx(func(ctx context.Context, _ store.Tx, r app.Repos) error {
			if on, err := r.V2.SettingsEnabled(ctx, a.owner); err != nil || on {
				t.Fatalf("alpha's memory after disabling = %v, %v", on, err)
			}
			if c, found, err := r.V2.GetCursor(a.owner, scope, shared); err != nil || !found || !c.Closed || c.DueAt != nil {
				t.Fatalf("alpha's closed cursor = %+v, found %v, %v", c, found, err)
			}
			return nil
		})
		isoCheckHolds(t, beta, alpha, shared, card)
		a.enable(true)

		must(t, "reset alpha", alpha.f.svc.Reset(alpha.f.ctx(), alpha.f.owner))
		if st := a.state(); st.ResetEpoch != 1 || st.ActiveRunID != "" || !st.Seeded {
			t.Fatalf("alpha's state after its reset = %+v, want epoch 1, seeded=true, no active run", st)
		}
		a.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			if n, err := r.V2.CountCards(a.owner, scope); err != nil || n != 0 {
				t.Fatalf("alpha's cards after reset = %d, %v; want 0", n, err)
			}
			// Closed cursor is preserved across Reset (closed=true).
			if c, found, err := r.V2.GetCursor(a.owner, scope, shared); err != nil || !found || !c.Closed {
				t.Fatalf("alpha's closed cursor after reset = %+v, found=%v, %v", c, found, err)
			}
			if marked, err := r.V2.Migrated(a.owner, scope, isoMark); err != nil || marked {
				t.Fatalf("alpha's mark after its reset = %v, %v", marked, err)
			}
			return nil
		})
		if r, err := a.svc.Readiness(a.ctx(), a.owner, 1); err != nil || r.MaxThreadCount != 0 || r.ValidSummary {
			t.Fatalf("alpha's readiness after its reset = %+v, %v", r, err)
		}
		if got := isoEpochText(t, a); strings.Contains(got, alpha.summary) || strings.Contains(got, beta.summary) {
			t.Fatalf("alpha's epoch after its reset shows %q", got)
		}
		isoCheckHolds(t, beta, alpha, shared, card)
	})
}

const isoMark = "iso-mark"

func isoCheckHolds(t *testing.T, o, other *isoOwner, shared kernel.BranchID, card string) {
	t.Helper()
	const scope = domain.DefaultScopeID
	f := o.f
	if st := f.state(); st.ActiveRunID != o.run || st.ResetEpoch != 0 {
		t.Fatalf("%s's state = %+v, want its run %s at epoch 0", o.summary, st, o.run)
	}
	far := f.clock.Now().Add(24 * time.Hour)
	f.inTx(func(ctx context.Context, _ store.Tx, r app.Repos) error {
		if on, err := r.V2.SettingsEnabled(ctx, f.owner); err != nil || !on {
			t.Fatalf("%s's memory on = %v, %v", o.summary, on, err)
		}
		if open, err := r.V2.ListOpenCursors(f.owner, scope); err != nil || len(open) != 1 || open[0] != shared {
			t.Fatalf("%s's open cursors = %v, %v; want %s", o.summary, open, err, shared)
		}
		if marked, err := r.V2.Migrated(f.owner, scope, isoMark); err != nil || !marked {
			t.Fatalf("%s's mark = %v, %v", o.summary, marked, err)
		}
		cur, found, err := r.V2.GetCursor(f.owner, scope, shared)
		if err != nil || !found || cur.Owner != f.owner || cur.DueAt == nil || !cur.DueAt.Equal(o.due) {
			t.Fatalf("%s's cursor = %+v, found %v, %v; want due at %v", o.summary, cur, found, err, o.due)
		}
		if batch, err := r.V2.GetCursors(f.owner, scope, []kernel.BranchID{shared}); err != nil || len(batch) != 1 || batch[shared].Owner != f.owner {
			t.Fatalf("%s's batch lookup = %+v, %v", o.summary, batch, err)
		}
		if minDue, err := r.V2.MinDueAt(f.owner, scope); err != nil || minDue == nil || !minDue.Equal(o.due) {
			t.Fatalf("%s's earliest due = %v, %v; want %v", o.summary, minDue, err, o.due)
		}
		due, err := r.V2.ListDueCursors(f.owner, scope, far, true, 10)
		if err != nil || len(due) != 1 || due[0].Owner != f.owner || due[0].DueAt == nil || !due[0].DueAt.Equal(o.due) {
			t.Fatalf("%s's due cursors = %+v, %v; want its one", o.summary, due, err)
		}
		rec, found, err := r.V2.GetCard(f.owner, scope, card)
		if err != nil || !found || rec.Owner != f.owner || rec.LastUsedAt == nil || !rec.LastUsedAt.Equal(o.used) {
			t.Fatalf("%s's card = %+v, found=%v, %v; want used at %v", o.summary, rec, found, err, o.used)
		}
		return nil
	})
	if r, err := f.svc.Readiness(f.ctx(), f.owner, 1); err != nil || r.MaxThreadCount != o.cards || !r.ValidSummary {
		t.Fatalf("%s's readiness = %+v, %v; want %d cards", o.summary, r, err, o.cards)
	}
	if got := isoEpochText(t, f); !strings.Contains(got, o.summary) || strings.Contains(got, other.summary) {
		t.Fatalf("%s's run is shown %q", o.summary, got)
	}
	live := f.live(app.KindMaintain)
	if len(live) != 1 {
		t.Fatalf("%s's maintain items = %+v, want its one", o.summary, live)
	}
	if task, err := app.ParseTask(live[0].Payload); err != nil || task.Owner != f.owner {
		t.Fatalf("%s's maintain item is for %q, %v", o.summary, task.Owner, err)
	}
}

func isoEpochText(t *testing.T, f *fx) string {
	t.Helper()
	frags, err := f.svc.ContributeEpoch(f.ctx(), loopapp.EpochReq{
		Owner: f.owner,
		Tools: []string{app.ToolMemoryWrite},
	})
	must(t, "contribute epoch", err)
	return strings.Join(frags, "\n")
}
