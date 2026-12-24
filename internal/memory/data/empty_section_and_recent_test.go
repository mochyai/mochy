package data_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/inject"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestEmptySectionSummaryReclaimedOnRefresh(t *testing.T) {
	t.Parallel()
	matrix.Run(t, libAllMigs, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)

		cardPath := "sections/qqbot/cards/rule.md"
		sumPath := "sections/qqbot/summary.md"
		rawCard, err := domain.FormatCard(domain.Card{
			ID:        "c-qq1",
			Title:     "QQ Rule",
			Summary:   "Use bare dot when silent.",
			Origin:    domain.OriginBackground,
			UpdatedAt: f.clock.Now(),
			Body:      "Keep replies short.",
		})
		must(t, "format card", err)
		must(t, "write card", f.clouds.Write(f.ctx(), f.owner, cardPath, rawCard, ""))
		must(t, "refresh with card", f.svc.RefreshSummary(f.ctx(), f.owner, domain.DefaultScopeID, "qqbot", 0))

		if _, _, err := f.clouds.Read(f.ctx(), f.owner, sumPath); err != nil {
			t.Fatalf("expected section summary to exist: %v", err)
		}

		// Delete the last card in the non-global section and refresh.
		_, tok, err := f.clouds.Read(f.ctx(), f.owner, cardPath)
		must(t, "read card tok", err)
		must(t, "delete card", f.clouds.Delete(f.ctx(), f.owner, cardPath, tok))
		must(t, "refresh after delete", f.svc.RefreshSummary(f.ctx(), f.owner, domain.DefaultScopeID, "qqbot", 0))

		if _, _, err := f.clouds.Read(f.ctx(), f.owner, sumPath); err == nil {
			t.Fatal("empty non-global section summary should have been deleted")
		}
		secs, err := f.svc.Sections(f.ctx(), f.owner)
		must(t, "list sections", err)
		if len(secs) != 0 {
			t.Fatalf("expected no ghost sections, got %+v", secs)
		}
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			st, _, err := r.V2.GetState(f.owner, domain.DefaultScopeID)
			must(t, "get state", err)
			if _, ok := st.LastTokens[sumPath]; ok {
				t.Fatalf("stale LastTokens entry remained for %s", sumPath)
			}
			if _, ok := st.LastGeneratedSummaries[sumPath]; ok {
				t.Fatalf("stale LastGeneratedSummaries entry remained for %s", sumPath)
			}
			return nil
		})
	})
}

func TestContributeEpochAppendsRecentUncoveredSessions(t *testing.T) {
	t.Parallel()
	matrix.Run(t, libAllMigs, func(t *testing.T, db store.DB) {
		lf := newLibFx(t, db)
		lf.enable(true)

		curBr, _ := lf.seedBranch("Current Chat", []wire.Entry{uNode("hello current")})
		lf.advance(time.Minute)
		newBr, newHead := lf.seedBranch("New Unprocessed Chat", []wire.Entry{uNode("important new note")})
		lf.advance(time.Minute)
		updBr, updHead := lf.seedBranch("Updated Chat", []wire.Entry{uNode("first message"), aNode("first reply"), uNode("second message")})
		lf.advance(time.Minute)
		doneBr, doneHead := lf.seedBranch("Fully Processed Chat", []wire.Entry{uNode("already extracted")})
		lf.advance(time.Minute)
		closedBr, _ := lf.seedBranch("Closed Chat", []wire.Entry{uNode("opt out")})

		lf.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			// updBr processed up to seq 2, with newer messages up to updHead.
			_, err := r.V2.InitForkCursor(lf.owner, domain.DefaultScopeID, updBr, "", 0)
			must(t, "init upd cursor", err)
			_, err = r.V2.AdvanceCursor(lf.owner, domain.DefaultScopeID, updBr, 2, nil, 0)
			must(t, "advance upd cursor", err)

			// doneBr fully processed.
			_, err = r.V2.InitForkCursor(lf.owner, domain.DefaultScopeID, doneBr, "", 0)
			must(t, "init done cursor", err)
			_, err = r.V2.AdvanceCursor(lf.owner, domain.DefaultScopeID, doneBr, doneHead, nil, 0)
			must(t, "advance done cursor", err)

			// closedBr explicitly closed.
			_, err = r.V2.InitForkCursor(lf.owner, domain.DefaultScopeID, closedBr, "", 0)
			must(t, "init closed cursor", err)
			_, err = r.V2.MarkCursorClosed(lf.owner, domain.DefaultScopeID, closedBr)
			must(t, "close cursor", err)
			return nil
		})

		// Without ReadSession tool, recent sessions block is omitted.
		fragsNoTool, err := lf.svc.ContributeEpoch(lf.ctx(), inject.EpochReq{
			Owner:         lf.owner,
			Branch:        curBr,
			HasCloudSpace: true,
			Tools:         []string{"Read", "Write"},
		})
		must(t, "ContributeEpoch without ReadSession", err)
		if len(fragsNoTool) != 1 || strings.Contains(fragsNoTool[0], domain.RecentSessionsHeading) {
			t.Fatalf("unexpected recent sessions without ReadSession: %v", fragsNoTool)
		}

		// With ReadSession tool, newBr and updBr appear; curBr, doneBr, closedBr do not.
		frags, err := lf.svc.ContributeEpoch(lf.ctx(), inject.EpochReq{
			Owner:         lf.owner,
			Branch:        curBr,
			HasCloudSpace: true,
			Tools:         []string{"Read", "ReadSession"},
		})
		must(t, "ContributeEpoch with ReadSession", err)
		if len(frags) != 1 {
			t.Fatalf("expected 1 epoch fragment, got %d", len(frags))
		}
		got := frags[0]
		if !strings.Contains(got, domain.RecentSessionsHeading) {
			t.Fatalf("missing recent sessions heading:\n%s", got)
		}
		if !strings.Contains(got, string(newBr)) || !strings.Contains(got, "· new") {
			t.Fatalf("expected unprocessed session %s (head=%d):\n%s", newBr, newHead, got)
		}
		if !strings.Contains(got, string(updBr)) || !strings.Contains(got, "· updated") || !strings.Contains(got, "from_seq: 3") {
			t.Fatalf("expected updated session %s (head=%d, from_seq=3):\n%s", updBr, updHead, got)
		}
		for _, excluded := range []kernel.BranchID{curBr, doneBr, closedBr} {
			if strings.Contains(got, string(excluded)) {
				t.Fatalf("branch %s must not appear in recent uncovered sessions:\n%s", excluded, got)
			}
		}

		// After Reset, cursorless pre-reset sessions must not reappear.
		lf.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			_, err := r.V2.ResetScope(lf.owner, domain.DefaultScopeID)
			must(t, "reset scope", err)
			return nil
		})
		fragsAfterReset, err := lf.svc.ContributeEpoch(lf.ctx(), inject.EpochReq{
			Owner:         lf.owner,
			Branch:        curBr,
			HasCloudSpace: true,
			Tools:         []string{"Read", "ReadSession"},
		})
		must(t, "ContributeEpoch after reset", err)
		if len(fragsAfterReset) == 1 && strings.Contains(fragsAfterReset[0], domain.RecentSessionsHeading) {
			t.Fatalf("pre-reset cursorless sessions reappeared after Reset:\n%s", fragsAfterReset[0])
		}
	})
}
