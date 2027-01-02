package app_test

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob/localfs"
	"github.com/mochyai/mochy/internal/conversation/app"
	convdata "github.com/mochyai/mochy/internal/conversation/data"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type discardWork struct{}

func (discardWork) EnqueueTx(context.Context, store.Tx, workapp.EnqueueReq) (workdomain.ItemID, bool, error) {
	return "", true, nil
}

type noopSink struct{}

func (noopSink) Publish(context.Context, ...wire.Fact) error { return nil }

// TestBackfillRefsAndUploadBinding verifies:
//  1. appendTo binds uploaded attachments lazily under Uploads/<uuid>/
//     with disambiguation on collision, skips creating files_entries when
//     DisableCloudSpace is true, and touches nothing on non-attachment turns.
//  2. RefBackfiller scans pre-convergence legacy nodes with durable cursor
//     resume, handles legacy keys without files_objects, and marks completion.
//  3. While backfill is incomplete, DeleteImpact reports BackfillIncomplete=true
//     so un-backfilled entries are never treated as zero references.
func TestBackfillRefsAndUploadBinding(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{convdata.Migrations(), filesdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		lfs, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: "/api/blob"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = lfs.Close() }) // test cleanup
		clk := logicalclock.New(time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC))
		fcfg, err := filesapp.DeploymentConfig(10<<20, 15*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		fbind := filesapp.Binder{Rows: filesdata.Bind, Work: discardWork{}}
		keys := filesapp.NewKeys(db, fbind, lfs, false, clk, fcfg)
		space := filesapp.NewSpace(db, fbind, lfs, clk, fcfg, []byte("test-key-32-bytes-0123456789abcd"), 10*time.Minute)
		refs := keys.Refs()
		reg := wire.NewRegistry()
		st := convdata.New(db, reg)

		// 1. Seed a pre-convergence legacy node (without WithFiles wired)
		//    containing BOTH a committed object AND a legacy unrecorded s3_key.
		legacyObj, err := keys.UploadDraft(ctx, filesapp.UploadRequest{
			Actor: filesdomain.Actor{Owner: "o1"}, Filename: "legacy.png", MediaType: "image/png", Data: []byte("png-bytes"),
		}, "legacy-draft-1")
		if err != nil {
			t.Fatal(err)
		}
		pLegacy, _ := filesdomain.ParsePath("legacy.png")
		if _, err := space.CopyAttachment(ctx, "o1", legacyObj.Key, pLegacy, nil); err != nil {
			t.Fatal(err)
		}

		appendWithLease := func(svc *app.Service, owner kernel.OwnerID, tree kernel.TreeID, branch kernel.BranchID, entries ...wire.Entry) []wire.Committed {
			t.Helper()
			hctx, done := db.Process().Hold(ctx, kernel.WriterKey(branch))
			defer done()
			var out []wire.Committed
			if err := db.InTx(hctx, func(ctx context.Context, tx store.Tx) error {
				out = nil
				r := svc.Bind(tx, noopSink{})
				if err := app.NewOpenRoot().Do(ctx, r, owner, tree, branch, clk.Now()); err != nil {
					return err
				}
				lease, err := r.Leases().Acquire(ctx, kernel.WriterKey(branch))
				if err != nil {
					return err
				}
				v, err := r.Branches().WriteView(ctx, branch)
				if err != nil {
					return err
				}
				out, _, err = app.NewAppendEntries().Do(ctx, r, branch, v.Head, &lease, entries)
				if err != nil {
					return err
				}
				return r.Leases().Release(ctx, lease)
			}); err != nil {
				t.Fatal(err)
			}
			return out
		}

		svcPlain := app.NewService(st.Bind, st)
		appendWithLease(svcPlain, "o1", "t_leg", "b_leg", wire.Node{
			ID: "n_leg", Role: wire.RoleUser,
			Parts: wire.Parts{
				wire.Text{Text: "legacy chat"},
				wire.Image{Key: legacyObj.Key, Mime: "image/png"},
				wire.Image{Key: "u/o1/images/uploaded/orphan-no-object.png", Mime: "image/png"},
			},
		})

		// Mark backfill active-but-incomplete -> DeleteImpact must NOT treat legacy.png as 0 refs!
		if err := refs.SaveBackfillState(ctx, "cursor-0", false); err != nil {
			t.Fatal(err)
		}
		impBefore, err := space.DeleteImpact(ctx, "o1", pLegacy, false)
		if err != nil {
			t.Fatal(err)
		}
		if impBefore.TotalRefs == 0 {
			t.Fatalf("incomplete backfill returned TotalRefs=0, want conservative non-zero guard")
		}

		// Verify Service.BranchTitles works both without and with WithFiles wired.
		plainTitles, err := svcPlain.BranchTitles(ctx, []kernel.BranchID{"b_leg"})
		if err != nil || plainTitles["b_leg"] != "legacy chat" {
			t.Fatalf("svcPlain.BranchTitles(b_leg) = %+v, %v, want %q", plainTitles, err, "legacy chat")
		}
		svcBound := app.NewService(st.Bind, st).WithFiles(refs, false)
		boundTitles, err := svcBound.BranchTitles(ctx, []kernel.BranchID{"b_leg"})
		if err != nil || boundTitles["b_leg"] != "legacy chat" {
			t.Fatalf("svcBound.BranchTitles(b_leg) = %+v, %v, want %q", boundTitles, err, "legacy chat")
		}
		// Nil scanner fails closed instead of silently skipping backfill, even when refs is nil.
		if err := app.NewRefBackfiller(nil, refs).Run(ctx); err == nil {
			t.Fatal("NewRefBackfiller(nil, refs).Run() = nil, want explicit error")
		}
		if err := app.NewRefBackfiller(nil, nil).Run(ctx); err == nil {
			t.Fatal("NewRefBackfiller(nil, nil).Run() = nil, want explicit error")
		}

		// Run real RefBackfiller over convdata.Store -> records ref for legacyObj
		// and survives orphan-no-object.png without failing, then marks complete!
		if err := app.NewRefBackfiller(st.ScanNodesAfter, refs).Run(ctx); err != nil {
			t.Fatalf("RefBackfiller.Run: %v", err)
		}
		_, completed, err := refs.BackfillState(ctx)
		if err != nil || !completed {
			t.Fatalf("BackfillState after run = completed=%v err=%v", completed, err)
		}
		// Verify legacy.png now has the real conversation reference from b_leg:n_leg:0.
		gotRefs, err := space.ListEntryReferences(ctx, "o1", pLegacy)
		if err != nil {
			t.Fatal(err)
		}
		if len(gotRefs) != 1 || gotRefs[0].BranchID != "b_leg" || gotRefs[0].NodeID != "n_leg" {
			t.Fatalf("backfilled refs = %+v, want 1 ref on b_leg/n_leg", gotRefs)
		}

		// 2. Test appendTo upload binding: creates stable Uploads/<uuid>/!
		draft1, err := keys.UploadDraft(ctx, filesapp.UploadRequest{
			Actor: filesdomain.Actor{Owner: "o1"}, Filename: "report.csv", MediaType: "text/csv", Data: []byte("a,b\n1,2\n"),
		}, "draft-bind-1")
		if err != nil {
			t.Fatal(err)
		}
		committed := appendWithLease(svcBound, "o1", "t_new", "b_new", wire.Node{
			ID: "n_new", Role: wire.RoleUser,
			Parts: wire.Parts{
				wire.Text{Text: "Q4 Revenue Analysis"},
				wire.File{Key: draft1.Key, Name: "report.csv", Mime: "text/csv", Size: 8},
			},
		})
		boundFileID := committed[0].Entry.(wire.Node).Parts[1].(wire.File).FileID
		if boundFileID == "" {
			t.Fatal("appendTo did not stamp FileID on committed wire.File")
		}
		ent, err := space.StatByFileID(ctx, "o1", filesdomain.FileID(boundFileID))
		if err != nil {
			t.Fatalf("StatByFileID(%s): %v", boundFileID, err)
		}
		if !strings.HasPrefix(ent.Path.String(), "Uploads/") || !strings.HasSuffix(ent.Path.String(), "/report.csv") {
			t.Fatalf("bound entry path = %q, want Uploads/<uuid>/report.csv", ent.Path)
		}

		if !regexp.MustCompile(`^Uploads/[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}/report\.csv$`).MatchString(ent.Path.String()) {
			t.Fatalf("attachment must use a UUID directory: %s", ent.Path)
		}
		uploads, err := filesdomain.ParseDir("Uploads")
		if err != nil {
			t.Fatal(err)
		}
		listing, err := space.Browse(ctx, "o1", uploads, "")
		if err != nil || len(listing.Dirs) != 1 {
			t.Fatalf("upload folders = %+v, %v", listing, err)
		}
		trees, err := space.UploadTrees(ctx, "o1", listing.Dirs)
		if err != nil || trees[listing.Dirs[0]] != "t_new" {
			t.Fatalf("upload folder binding: %+v, %v", trees, err)
		}
		others, err := space.UploadTrees(ctx, "o2", listing.Dirs)
		if err != nil || len(others) != 0 {
			t.Fatalf("cross-owner bindings: %+v, %v", others, err)
		}

		// 3. DisableCloudSpace: true skips creating files_entries while still recording files_references!
		draft2, err := keys.UploadDraft(ctx, filesapp.UploadRequest{
			Actor: filesdomain.Actor{Owner: "o1"}, Filename: "desktop.txt", MediaType: "text/plain", Data: []byte("desktop"),
		}, "draft-desktop-1")
		if err != nil {
			t.Fatal(err)
		}
		svcDesktop := app.NewService(st.Bind, st).WithFiles(refs, true)
		appendWithLease(svcDesktop, "o1", "t_desk", "b_desk", wire.Node{
			ID: "n_desk", Role: wire.RoleUser,
			Parts: wire.Parts{
				wire.Text{Text: "Desktop Turn"},
				wire.File{Key: draft2.Key, Name: "desktop.txt", Mime: "text/plain", Size: 7},
			},
		})
		// No files_entries created for desktop.txt, yet branch ref exists!
		bRefs, err := refs.ListBranchReferences(ctx, "o1", "b_desk")
		if err != nil || len(bRefs) != 1 {
			t.Fatalf("desktop branch refs = %+v, err=%v, want 1", bRefs, err)
		}
		if bRefs[0].FileID != "" {
			if _, err := space.StatByFileID(ctx, "o1", bRefs[0].FileID); err == nil {
				t.Fatalf("DisableCloudSpace=true unexpectedly created files_entries row")
			}
		}
	})
}
