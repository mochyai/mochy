package data_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

func TestCleanupDoesNotRepeatCommittedRefresh(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f, _ := fenceFx(t, db)
		run := fenceRun("lib")
		if !fenceAcquire(f, run, domain.ActiveTarget{}, 0) {
			t.Fatal("slot not acquired")
		}
		e := fenceLibrarian(f, run, true)
		rollback := errors.New("roll back end")
		err := db.InTx(f.ctx(), func(ctx context.Context, tx store.Tx) error {
			if err := f.svc.OnRunEnded(ctx, tx, e); err != nil {
				return err
			}
			return rollback
		})
		if !errors.Is(err, rollback) || f.state().ActiveRunID != run || len(f.live(app.KindRefresh)) != 0 {
			t.Fatalf("end escaped rollback: %v", err)
		}
		must(t, "commit maintenance", fenceEnd(f, e))
		if out, ran := f.run(app.KindRefresh); !ran || out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("first refresh = %+v, ran %v", out, ran)
		}
		item, _, err := f.work.Get(f.ctx(), workapp.RefKey(app.KindCleanup, workdomain.DedupeKey(run)))
		must(t, "cleanup item", err)
		// A worker rolled back to the old task shape can still read the handoff.
		var legacy struct {
			Succeeded bool   `json:"succeeded"`
			Branch    string `json:"branch"`
		}
		must(t, "legacy payload", json.Unmarshal(item.Payload(), &legacy))
		if !legacy.Succeeded || legacy.Branch != string(e.Branch) {
			t.Fatalf("legacy task = %+v", legacy)
		}
		if out, ran := f.run(app.KindCleanup); !ran || out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("cleanup = %+v, ran %v", out, ran)
		}
		// The same payload can be retried by an instance with no local state.
		other := app.New(f.cfg, f.deps())
		if out := other.Cleanup(f.ctx(), workapp.AttemptInput{Payload: item.Payload()}); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("cleanup retry = %+v", out)
		}
		if got := f.live(app.KindRefresh); len(got) != 0 {
			t.Fatalf("cleanup scheduled a second refresh: %+v", got)
		}
	})
}

func TestRefreshReusesOnlyUnchangedCardsDuringEditCheck(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f, cloud := fenceFx(t, db)
		paths := editPutCards(f, domain.GlobalCardsPrefix, "alpha", "beta")
		// The owner's edit matches what the first scan would have rendered.
		// A later change to beta must invalidate that comparison.
		manual := domain.RenderSummary([]domain.CardEntry{
			{RelPath: paths[0], Card: editCard("c-alpha")},
			{RelPath: paths[1], Card: editCard("c-beta")},
		}, domain.SummaryMaxTokens, domain.SummaryMaxLines)
		f.putFile(domain.GlobalSummaryRelPath, []byte(manual))
		reads := map[string]int{}
		cloud.afterRead = func(p string) {
			reads[p]++
			if p == domain.GlobalSummaryRelPath && reads[p] == 1 {
				f.putCard(paths[1], editCard("c-replacement"))
			}
		}
		editRefresh(f, domain.GlobalSectionID)
		if reads[paths[0]] != 1 || reads[paths[1]] != 2 {
			t.Fatalf("card reads = %v, want alpha once, beta twice", reads)
		}
		if got := editSummary(f, domain.GlobalSummaryRelPath); got != manual || f.state().LastTokens[domain.GlobalSummaryRelPath] != "" {
			t.Fatalf("owner edit adopted or overwritten: %q", got)
		}
	})
}
