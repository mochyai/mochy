package data_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob/localfs"
	convdata "github.com/mochyai/mochy/internal/conversation/data"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	filesworker "github.com/mochyai/mochy/internal/files/worker"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// Single-line >24,000 B UTF-8/CJK manual edits truncate cleanly on a UTF-8
// boundary with a one-line Read hint, fail cleanly without advancing baseline
// on run failure, and adopt in a single succeeded pass.
func TestManualEditOver24KBTruncatesWithReadHintAndRetry(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f, _ := fenceConvFx(t, db)
		editPutCards(f, domain.GlobalCardsPrefix, "alpha")
		editRefresh(f, domain.GlobalSectionID)
		baseTok := f.state().LastTokens[domain.GlobalSummaryRelPath]

		bigLine := strings.Repeat("重要偏好🚀alpha-", 1800) // ~34KB on one single line
		if len(bigLine) <= domain.MaxManualDiffPageBytes {
			t.Fatalf("fixture too small: %d", len(bigLine))
		}
		f.putFile(domain.GlobalSummaryRelPath, []byte(bigLine))
		_, bigTok, err := f.clouds.Read(f.ctx(), f.owner, domain.GlobalSummaryRelPath)
		must(t, "read bigLine", err)

		diffs, handed := editAbsorbWithHanded(f)
		if len(diffs) != 1 || !strings.Contains(diffs[0], "use Read on "+domain.GlobalSummaryRelPath) {
			t.Fatalf("expected single truncated diff with Read hint, got %d diffs", len(diffs))
		}
		if strings.ToValidUTF8(diffs[0], "") != diffs[0] {
			t.Fatal("truncated diff split mid-rune")
		}

		// Failed run must NOT adopt; Refresh preserves the file intact.
		rFail := fenceRun("over24k-fail")
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			_, err := r.V2.TryAcquireActiveRun(f.owner, domain.DefaultScopeID, rFail, domain.ActiveTarget{}, handed, 0)
			return err
		})
		must(t, "failed run end", fenceEnd(f, fenceLibrarian(f, rFail, false)))
		if st := f.state(); st.LastTokens[domain.GlobalSummaryRelPath] != baseTok {
			t.Fatalf("failed run moved baseline: %+v", st)
		}
		editRefresh(f, domain.GlobalSectionID)
		if got := editSummary(f, domain.GlobalSummaryRelPath); got != bigLine {
			t.Fatalf("Refresh overwrote unabsorbed >24KB edit")
		}

		// Succeeded run adopts in one pass; Refresh then replaces with card-only render.
		_, handed2 := editAbsorbWithHanded(f)
		rOK := fenceRun("over24k-ok")
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			_, err := r.V2.TryAcquireActiveRun(f.owner, domain.DefaultScopeID, rOK, domain.ActiveTarget{}, handed2, 0)
			return err
		})
		eOK := fenceLibrarian(f, rOK, true)
		f.seedHiddenBranch(eOK.Branch, readFileLedgerNodes(f.clouds.Root(), domain.GlobalSummaryRelPath))
		must(t, "ok run end", fenceEnd(f, eOK))
		if st := f.state(); st.LastTokens[domain.GlobalSummaryRelPath] != bigTok || !st.HandedEdits[domain.GlobalSummaryRelPath].IsAdopted(bigTok) {
			t.Fatalf("succeeded run did not adopt >24KB edit: %+v", st)
		}
		editRefresh(f, domain.GlobalSectionID)
		if got := editSummary(f, domain.GlobalSummaryRelPath); !strings.Contains(got, "c-alpha") || strings.Contains(got, "重要偏好") {
			t.Fatalf("post-Refresh summary unexpected:\n%s", got)
		}
	})
}

// Pure-pull planning caps a single maintenance pass at domain.MaxMaintainSeqSpan
// (200 entries), commits cursor=201 with immediate due_at on completion, and
// dispatches the remaining [202..head] range in the next pass.
func TestPullRangeCapsAtMaxMaintainSeqSpanAndReschedules(t *testing.T) {
	t.Parallel()
	matrix.Run(t, libAllMigs, func(t *testing.T, db store.DB) {
		l := newLibFx(t, db)
		entries := make([]wire.Entry, 0, 210)
		for range 105 {
			entries = append(entries, uNode("user turn"), aNode("assistant turn"))
		}
		br, head := l.seedBranch("span-cap", entries)
		if head != 211 {
			t.Fatalf("head = %d, want 211", head)
		}

		req1, ok := l.scheduleAndMaintain(br)
		if !ok {
			t.Fatal("pass 1 did not dispatch")
		}
		wantEnd1 := kernel.Seq(2 + domain.MaxMaintainSeqSpan - 1) // 201
		if st := l.state(); st.Active.ToSeq != wantEnd1 {
			t.Fatalf("pass 1 Active.ToSeq = %d, want %d", st.Active.ToSeq, wantEnd1)
		}
		if !strings.Contains(req1.prompt, "from_seq: 2, to_seq: 201") {
			t.Fatalf("pass 1 prompt missing capped range [2..201]:\n%s", req1.prompt)
		}

		// Finish pass 1 -> cursor moves to 201 and DueAt is set immediately for [202..211].
		l.appendToBranch(req1.run.Branch, 2, append(readSessionLedgerNodes(br, 2, wantEnd1), aNode("Covered turns 2..201.")))
		must(t, "pass 1 end", fenceEnd(l.fx, maintEnded(l.owner, req1.run.Branch, req1.run.ID, "test-model", true)))
		cur1, found := fenceCursor(l.fx, br)
		if !found || cur1.BranchUpToSeq != wantEnd1 || cur1.DueAt == nil {
			t.Fatalf("cursor after pass 1 = (%+v, found=%v), want UpTo=%d DueAt!=nil", cur1, found, wantEnd1)
		}

		// Pass 2 dispatches [202..211] without retired prior episode summary.
		l.advance(time.Second)
		req2, ok := l.scheduleAndMaintain(br)
		if !ok {
			t.Fatal("pass 2 did not dispatch")
		}
		if st := l.state(); st.Active.ToSeq != head {
			t.Fatalf("pass 2 Active.ToSeq = %d, want %d", st.Active.ToSeq, head)
		}
		if !strings.Contains(req2.prompt, "from_seq: 202, to_seq: 211") || strings.Contains(req2.prompt, "Prior Branch Episode Summary") {
			t.Fatalf("pass 2 prompt unexpected:\n%s", req2.prompt)
		}
		l.releaseSlot(req2.run.ID)
	})
}

// TestManualEditOver256KiBCapsInlineWithZeroExternalSnapshots verifies on BOTH
// real Desktop Local (os.Root) and real Cloud (files.Space + localfs) backends
// that >256 KiB manual edits:
//   - Never write any hidden snapshot files (zero orphan leak on repeated
//     no-model Maintain retries);
//   - Cap inline ObservedText safely at MaxInlineObservedSummaryBytes while
//     preserving the full ObservedToken;
//   - Adopt cleanly on run success and are replaced by Refresh.
func TestManualEditOver256KiBCapsInlineWithZeroExternalSnapshots(t *testing.T) {
	t.Parallel()
	migs := []store.Migrations{convdata.Migrations(), memorydata.Migrations(), workdata.Migrations(), filesdata.Migrations()}
	for _, backend := range []string{"local", "cloud"} {
		t.Run(backend, func(t *testing.T) {
			t.Parallel()
			matrix.Run(t, migs, func(t *testing.T, db store.DB) {
				var realCloud app.FileTree
				var f *fx
				if backend == "local" {
					local := newTestLocalTree(t, db, filepath.Join(t.TempDir(), "memories"))
					var err error
					_ = err
					must(t, "NewLocal", err)
					realCloud = local
					f = newFxWithConv(t, db, func(d app.Deps) app.Deps {
						d.Tree = realCloud
						return d
					})
				} else {
					blobs, err := localfs.New(localfs.Config{Root: t.TempDir()})
					must(t, "localfs.New", err)
					t.Cleanup(func() { _ = blobs.Close() })
					cfg, err := filesapp.DeploymentConfig(2<<20, time.Minute)
					must(t, "filesapp.DeploymentConfig", err)
					f = newFx(t, db)
					for _, k := range filesworker.Kinds(nil) {
						must(t, "register files kind", f.reg.Register(k))
					}
					bind := filesapp.Binder{Rows: filesdata.Bind, Work: f.queue}
					realCloud = &memorydata.SpaceTree{
						DB:      db,
						Bind:    memorydata.Binder(db),
						ReadB:   memorydata.ReadBinder(db),
						Space:   filesapp.NewSpace(db, bind, blobs, f.clock, cfg, nil, time.Minute),
						Lister:  filesapp.NewListSpace(db, bind, cfg),
						Reader:  filesapp.NewReadEntry(db, bind, blobs, cfg),
						Writer:  filesapp.NewWriteEntry(db, bind, blobs, f.clock, cfg),
						Deleter: filesapp.NewDeleteEntry(db, bind, f.clock, cfg),
					}
					f = newFxWithConv(t, db, func(d app.Deps) app.Deps {
						d.Tree = realCloud
						return d
					})
				}
				f.enable(true)
				ctx := f.ctx()

				writeRaw := func(rel string, data []byte) {
					_, tok, rerr := realCloud.Read(ctx, f.owner, rel)
					if rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
						t.Fatalf("read %s: %v", rel, rerr)
					}
					if errors.Is(rerr, fs.ErrNotExist) {
						tok = ""
					}
					must(t, "write "+rel, treeWrite(ctx, realCloud, f.owner, rel, data, tok))
				}

				cardRaw, err := domain.FormatCard(editCard("c-alpha"))
				must(t, "format card", err)
				writeRaw(domain.GlobalCardsPrefix+"alpha.md", cardRaw)
				must(t, "initial refresh", f.svc.RefreshSummary(ctx, f.owner, domain.DefaultScopeID, domain.GlobalSectionID, 0))

				huge := strings.Repeat("user manual note line exceeding inline storage cap.\n", 6000) // ~312 KiB
				if len(huge) <= domain.MaxInlineObservedSummaryBytes {
					t.Fatalf("fixture not > 256 KiB: %d", len(huge))
				}
				writeRaw(domain.GlobalSummaryRelPath, []byte(huge))
				_, hugeTok, err := realCloud.Read(ctx, f.owner, domain.GlobalSummaryRelPath)
				must(t, "read huge", err)

				// Repeated Maintain calls with no available model must leave ZERO extra files.
				payload, err := json.Marshal(app.Task{Owner: f.owner, ScopeID: domain.DefaultScopeID, Epoch: 0})
				must(t, "marshal task", err)
				for range 3 {
					if out := f.svc.Maintain(ctx, workapp.AttemptInput{Payload: payload}); out.Kind != workdomain.OutcomeSucceeded {
						t.Fatalf("no-model Maintain = %+v", out)
					}
				}
				listed, err := realCloud.List(ctx, f.owner)
				must(t, "list after retries", err)
				for p := range listed {
					if strings.HasPrefix(p, "_internal/") {
						t.Fatalf("unexpected external snapshot file created: %q", p)
					}
				}

				diffs, handed, err := f.svc.AbsorbManualEdits(ctx, f.owner, domain.DefaultScopeID, 0)
				must(t, "absorb huge", err)
				if len(diffs) != 1 || !strings.Contains(diffs[0], "use Read on "+domain.GlobalSummaryRelPath) {
					t.Fatalf("huge diff missing Read hint: %d diffs", len(diffs))
				}
				h := handed[domain.GlobalSummaryRelPath]
				if h.ObservedToken != hugeTok || len(h.ObservedText) > domain.MaxInlineObservedSummaryBytes {
					t.Fatalf("huge handed = (tok=%q len=%d), want tok=%q len<=%d", h.ObservedToken, len(h.ObservedText), hugeTok, domain.MaxInlineObservedSummaryBytes)
				}

				rID := fenceRun("huge-ok-" + backend)
				f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
					_, err := r.V2.TryAcquireActiveRun(f.owner, domain.DefaultScopeID, rID, domain.ActiveTarget{}, handed, 0)
					return err
				})
				eHuge := fenceLibrarian(f, rID, true)
				f.seedHiddenBranch(eHuge.Branch, readFileLedgerNodes(realCloud.Root(), domain.GlobalSummaryRelPath))
				must(t, "end huge run", fenceEnd(f, eHuge))
				st := f.state()
				if st.LastTokens[domain.GlobalSummaryRelPath] != hugeTok || !st.HandedEdits[domain.GlobalSummaryRelPath].IsAdopted(hugeTok) {
					t.Fatalf("huge edit did not adopt: %+v", st)
				}

				// Refresh sees curTok == lastTok (adopted) -> publishes card-only summary.
				must(t, "refresh after huge adopt", f.svc.RefreshSummary(ctx, f.owner, domain.DefaultScopeID, domain.GlobalSectionID, 0))
				gotBytes, _, err := realCloud.Read(ctx, f.owner, domain.GlobalSummaryRelPath)
				must(t, "read refreshed", err)
				if !strings.Contains(string(gotBytes), "c-alpha") || strings.Contains(string(gotBytes), "inline storage cap") {
					t.Fatalf("post-Refresh summary unexpected:\n%s", string(gotBytes))
				}
			})
		})
	}
}
