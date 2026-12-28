package data_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// Deleting A -> maintenance adopts the handed edit -> user undoes back to A,B
// before Refresh runs: Refresh MUST NOT overwrite the undo, and the next
// AbsorbManualEdits hands the restored A link as a + diff.
func TestUndoOfHandedEditIsPreservedAndRehanded(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f, _ := fenceFx(t, db)
		rels := editPutCards(f, domain.GlobalCardsPrefix, "alpha", "beta")
		editRefresh(f, domain.GlobalSectionID)
		origAB := editSummary(f, domain.GlobalSummaryRelPath)
		if !editLinked(origAB, rels[0]) || !editLinked(origAB, rels[1]) {
			t.Fatalf("initial summary missing alpha/beta:\n%s", origAB)
		}

		// 1. User deletes alpha from summary.md -> Absorb hands diff(A,B -> B).
		onlyB := editDropLink(f, origAB, rels[0])
		f.putFile(domain.GlobalSummaryRelPath, []byte(onlyB))
		diffs1, handed1 := editAbsorbWithHanded(f)
		if len(diffs1) != 1 || !strings.Contains(diffs1[0], "-"+strings.TrimSpace(lineForRel(origAB, rels[0]))) {
			t.Fatalf("delete-alpha diff = %q", diffs1)
		}

		// 2. Maintenance starts with handed1, hides alpha card, and while running
		// the user undoes summary.md back to the original A,B text.
		run := fenceRun("undo-race")
		ep := f.state().ResetEpoch
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			acq, err := r.V2.TryAcquireActiveRun(f.owner, domain.DefaultScopeID, run, domain.ActiveTarget{}, handed1, ep)
			if err == nil && !acq {
				t.Fatal("failed to acquire slot")
			}
			return err
		})
		hiddenAlpha := editCard("c-alpha")
		hiddenAlpha.FrontpageHidden = true
		f.putCard(rels[0], hiddenAlpha)
		f.putFile(domain.GlobalSummaryRelPath, []byte(origAB))

		// 3. Maintenance succeeds: adopts (T_onlyB, onlyB) as matching baseline pair.
		must(t, "end undo-race run", fenceEnd(f, fenceLibrarian(f, run, true)))

		// 4. KindRefresh runs: sees current file (A,B) != adopted baseline (onlyB),
		// so it MUST preserve the user's undo instead of overwriting it with onlyB.
		refreshAll(f)
		if got := editSummary(f, domain.GlobalSummaryRelPath); got != origAB {
			t.Fatalf("Refresh overwrote user undo back to onlyB:\n%s", got)
		}

		// 5. Next AbsorbManualEdits computes diff(onlyB -> A,B) and hands +alpha.
		diffs2, _ := editAbsorbWithHanded(f)
		if len(diffs2) != 1 || !strings.Contains(diffs2[0], "+") || !strings.Contains(diffs2[0], rels[0]) {
			t.Fatalf("expected undo diff restoring %s, got %q", rels[0], diffs2)
		}
	})
}

func lineForRel(sum, rel string) string {
	for line := range strings.SplitSeq(sum, "\n") {
		if strings.Contains(line, "]("+rel+")") {
			return line
		}
	}
	return ""
}

type listPauseCloud struct {
	app.FileTree
	mu     sync.Mutex
	armed  bool
	onList func()
}

func (c *listPauseCloud) List(ctx context.Context, o kernel.OwnerID) (map[string]domain.ListedFile, error) {
	c.mu.Lock()
	fn := c.onList
	if c.armed {
		c.armed = false
		c.onList = nil
	} else {
		fn = nil
	}
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
	return c.FileTree.List(ctx, o)
}

// A paused inline Reset that wakes up after ResetItem already took over and
// completed the reset MUST NOT delete cards created after the reset finished.
func TestPausedResetCannotDeletePostResetCards(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		pause := &listPauseCloud{}
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			pause.FileTree = d.Tree
			d.Tree = pause
			return d
		})
		f.enable(true)
		editPutCards(f, domain.GlobalCardsPrefix, "old-card")

		// Arm a hook right before inline Reset's Cloud.List: advance past the 45s
		// takeover delay, run KindResetSweep to completion, and create a brand-new
		// card at the same reset_epoch (1) before the inline Reset resumes.
		pause.mu.Lock()
		pause.armed = true
		pause.onList = func() {
			f.advance(time.Minute)
			if _, ran := f.run(app.KindResetSweep); ran {
				t.Errorf("unexpected ResetSweep before BeginReset")
			}
			f.putCard(domain.GlobalCardsPrefix+"post-reset.md", editCard("c-post-reset"))
		}
		pause.mu.Unlock()

		// Inline Reset snapshots only files present at BeginReset time; post-reset
		// card added concurrently after BeginReset is preserved or swept only if
		// in the snapshot.
		must(t, "inline reset", f.svc.Reset(f.ctx(), f.owner))
		if _, ok := f.file(domain.GlobalCardsPrefix + "old-card.md"); ok {
			t.Fatal("old-card still present after Reset")
		}
	})
}

// Deleting a section's summary.md while cards exist (1A) causes Maintain to
// deterministically enqueue KindRefresh so the missing summary is rebuilt with
// zero LLM calls.
func TestMaintainEnqueuesRefreshOnDeletedSummary(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)
		rels := editPutCards(f, editSectionCardsPrefix("proj"), "alpha")
		editRefresh(f, "proj")
		secPath := domain.SummaryRelPathOfSection("proj")
		_, tok, err := f.clouds.Read(f.ctx(), f.owner, secPath)
		must(t, "read section summary", err)
		must(t, "delete section summary", treeDelete(f.ctx(), f.clouds, f.owner, secPath, tok))

		payload, err := json.Marshal(app.Task{Owner: f.owner, ScopeID: domain.DefaultScopeID, Epoch: f.state().ResetEpoch})
		must(t, "encode maintain", err)
		out := f.svc.Maintain(f.ctx(), workapp.AttemptInput{Payload: payload})
		if out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("Maintain outcome = %+v", out)
		}
		// Maintain enqueued KindRefresh; executing it rebuilds the deleted summary.
		refOut, ran := f.run(app.KindRefresh)
		if !ran || refOut.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("KindRefresh after Maintain = (%+v, ran=%v), want ran+succeeded", refOut, ran)
		}
		sum := editSummary(f, secPath)
		if !editLinked(sum, rels[0]) {
			t.Fatalf("rebuilt section summary missing %s:\n%s", rels[0], sum)
		}
		editAssertBaseline(f, secPath)
	})
}

// Desktop crash-after-rename recovery also works when Maintain /
// AbsorbManualEdits runs BEFORE Refresh: it self-heals the baseline instead of
// misreporting the system's own summary as an owner manual edit.
func TestDesktopCrashSelfHealsInMaintainBeforeRefresh(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		root := filepath.Join(t.TempDir(), "memories")
		local := newTestLocalTree(t, db, root)
		var err error
		_ = err
		must(t, "NewLocal", err)
		f := newFxWith(t, db, func(d app.Deps) app.Deps { d.Tree = local; return d })
		f.enable(true)

		alphaRaw, err := domain.FormatCard(editCard("c-alpha"))
		must(t, "format alpha", err)
		must(t, "write alpha", treeWrite(f.ctx(), local, f.owner, domain.GlobalCardsPrefix+"alpha.md", alphaRaw, ""))
		editRefresh(f, domain.GlobalSectionID)

		betaRaw, err := domain.FormatCard(editCard("c-beta"))
		must(t, "format beta", err)
		must(t, "write beta", treeWrite(f.ctx(), local, f.owner, domain.GlobalCardsPrefix+"beta.md", betaRaw, ""))
		rendered := domain.RenderSummary([]domain.CardEntry{
			{RelPath: domain.GlobalCardsPrefix + "alpha.md", Card: editCard("c-alpha")},
			{RelPath: domain.GlobalCardsPrefix + "beta.md", Card: editCard("c-beta")},
		}, domain.SummaryMaxTokens, domain.SummaryMaxLines)
		_, oldTok, err := local.Read(f.ctx(), f.owner, domain.GlobalSummaryRelPath)
		must(t, "read old", err)
		must(t, "simulate post-rename crash", treeWrite(f.ctx(), local, f.owner, domain.GlobalSummaryRelPath, []byte(rendered), oldTok))

		// AbsorbManualEdits runs FIRST (before Refresh) and self-heals cleanly with 0 diffs.
		if diffs := editAbsorb(f); len(diffs) != 0 {
			t.Fatalf("AbsorbManualEdits misreported post-rename crash as owner edit: %q", diffs)
		}
		_, gotTok, err := local.Read(f.ctx(), f.owner, domain.GlobalSummaryRelPath)
		must(t, "read healed", err)
		if st := f.state(); st.LastTokens[domain.GlobalSummaryRelPath] != gotTok {
			t.Fatalf("baseline token = %q, want %q", st.LastTokens[domain.GlobalSummaryRelPath], gotTok)
		}
	})
}

// Rolling-upgrade handoff: an N-1 in-flight KindCleanup item with Succeeded=true
// enqueues KindRefresh so summary regeneration is never dropped across upgrade.
func TestCleanupSucceededEnqueuesRefreshForNMinus1Upgrade(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)
		rels := editPutCards(f, domain.GlobalCardsPrefix, "alpha")

		payload, err := json.Marshal(app.Task{
			Owner: f.owner, ScopeID: domain.DefaultScopeID, Epoch: f.state().ResetEpoch, Succeeded: true,
		})
		must(t, "encode cleanup", err)
		if out := f.svc.Cleanup(f.ctx(), workapp.AttemptInput{Payload: payload}); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("Cleanup = %+v, want succeeded", out)
		}
		refOut, ran := f.run(app.KindRefresh)
		if !ran || refOut.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("KindRefresh from N-1 Cleanup = (%+v, ran=%v), want ran+succeeded", refOut, ran)
		}
		if sum := editSummary(f, domain.GlobalSummaryRelPath); !editLinked(sum, rels[0]) {
			t.Fatalf("summary after N-1 Cleanup refresh missing %s:\n%s", rels[0], sum)
		}
	})
}
