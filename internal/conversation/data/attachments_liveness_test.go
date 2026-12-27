package data_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob/blobtest"
	"github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/conversation/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type noopReclaimWork struct{}

func (noopReclaimWork) EnqueueTx(context.Context, store.Tx, workapp.EnqueueReq) (workdomain.ItemID, bool, error) {
	return "", true, nil
}

// TestResolveQuotesAndListBranchFilesPhysicalOwner verifies that:
//  1. ResolveQuotes checks object/reference liveness inside the read snapshot
//     and rejects revoked/deleted quoted images with filesdomain.ErrObjectDeleted.
//  2. ListBranchFiles uses the node's physical owning branch (row.Ref.Branch),
//     not the display branch (row.Branch), so revoking an attachment on a
//     deleted parent branch is still detected from a live forked child branch.
func TestResolveQuotesAndListBranchFilesPhysicalOwner(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{data.Migrations(), filesdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		clk := logicalclock.New(t0)
		blobs := blobtest.NewMem(t)
		fcfg, err := filesapp.DeploymentConfig(10<<20, 15*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		fbind := filesapp.Binder{Rows: filesdata.Bind, Work: noopReclaimWork{}}
		keys := filesapp.NewKeys(db, fbind, blobs, false, clk, fcfg)
		space := filesapp.NewSpace(db, fbind, blobs, clk, fcfg, []byte("secret-key-32-bytes-0123456789ab"), 10*time.Minute)
		refs := keys.Refs()

		cst := data.New(db, wire.NewRegistry())
		svc := app.NewService(cst.Bind, cst).WithFiles(refs, false)

		owner := kernel.OwnerID("o1")
		meta, err := keys.UploadDraft(ctx, filesapp.UploadRequest{
			Actor:     filesdomain.Actor{Owner: owner},
			Kind:      filesapp.UploadImage,
			Filename:  "shot.png",
			MediaType: "image/png",
			Data:      []byte("\x89PNG\r\n\x1a\n1234"),
		}, "quote-live-1")
		if err != nil {
			t.Fatal(err)
		}

		tree := kernel.TreeID("t-att")
		bParent := kernel.BranchID("b-parent")
		bChild := kernel.BranchID("b-child")
		n1 := kernel.NodeID("n1")
		n2 := kernel.NodeID("n2")
		n3 := kernel.NodeID("n3")

		_, holdParent := db.Process().Hold(ctx, kernel.WriterKey(bParent))
		defer holdParent()
		_, holdChild := db.Process().Hold(ctx, kernel.WriterKey(bChild))
		defer holdChild()

		// Open parent, append node n1 with the uploaded image (which binds a
		// Cloud Space entry + files_references row under physical branch bParent),
		// append n2, fork bChild at n1, then delete bParent so bChild displays n1.
		if err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			r := svc.Bind(tx, &txFacts{})
			if err := app.NewOpenRoot().Do(ctx, r, owner, tree, bParent, t0); err != nil {
				return err
			}
			l, err := r.Leases().Acquire(ctx, kernel.WriterKey(bParent))
			if err != nil {
				return err
			}
			_, _, err = app.NewAppendEntries().Do(ctx, r, bParent, 1, &l, []wire.Entry{
				wire.Node{ID: n1, Role: wire.RoleUser, Parts: wire.Parts{wire.Image{Key: meta.Key, Mime: "image/png"}}},
				wire.Node{ID: n2, Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "ok"}}},
			})
			if err != nil {
				return err
			}
			if err := r.Leases().Release(ctx, l); err != nil {
				return err
			}
			if _, _, err := app.NewForkBranch().Do(ctx, r, app.ForkInput{
				Owner: owner, Parent: bParent, At: n1, Kind: wire.BranchUser, Child: bChild, Time: t0.Add(time.Second),
			}); err != nil {
				return err
			}
			lc, err := r.Leases().Acquire(ctx, kernel.WriterKey(bChild))
			if err != nil {
				return err
			}
			if _, _, err := app.NewAppendEntries().Do(ctx, r, bChild, 1, &lc, []wire.Entry{
				wire.Node{ID: n3, Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "child reply"}}},
			}); err != nil {
				return err
			}
			if err := r.Leases().Release(ctx, lc); err != nil {
				return err
			}
			site, err := app.LockDeleteIn(ctx, r, owner, bParent)
			if err != nil {
				return err
			}
			_, err = app.DeleteBranchIn(ctx, r, site, nil, t0.Add(2*time.Second))
			return err
		}); err != nil {
			t.Fatal(err)
		}

		// Live attachment resolves via both ListBranchFiles and ResolveQuotes.
		filesBefore, err := svc.ListBranchFiles(ctx, owner, bChild, refs, true)
		if err != nil || len(filesBefore) != 1 || filesBefore[0].Deleted || filesBefore[0].FileID == "" {
			t.Fatalf("ListBranchFiles(live) = %+v, %v", filesBefore, err)
		}
		if err := svc.View(ctx, func(ctx context.Context, r app.Reads) error {
			qs, err := app.ResolveQuotes(ctx, r, owner, bChild, "", []resourceuri.AttachmentRef{{Node: n1, Index: 0}})
			if err != nil || len(qs) != 1 {
				t.Fatalf("ResolveQuotes(live) = %+v, %v", qs, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		// Force-delete the Cloud Space file, revoking its files_references row on bParent.
		fid := filesdomain.FileID(filesBefore[0].FileID)
		imp, err := space.DeleteImpactByFileID(ctx, owner, fid)
		if err != nil {
			t.Fatal(err)
		}
		if err := space.DeleteEntryByFileIDWithImpact(ctx, owner, fid, "", true, imp.ImpactToken, nil); err != nil {
			t.Fatal(err)
		}

		// ListBranchFiles on bChild must see Deleted=true using physical branch bParent.
		filesAfter, err := svc.ListBranchFiles(ctx, owner, bChild, refs, true)
		if err != nil || len(filesAfter) != 1 || !filesAfter[0].Deleted {
			t.Fatalf("ListBranchFiles(revoked on deleted parent) = %+v, %v; want Deleted=true", filesAfter, err)
		}

		// ResolveQuotes on bChild must reject the revoked image with ErrObjectDeleted.
		err = svc.View(ctx, func(ctx context.Context, r app.Reads) error {
			_, err := app.ResolveQuotes(ctx, r, owner, bChild, "", []resourceuri.AttachmentRef{{Node: n1, Index: 0}})
			return err
		})
		if !errors.Is(err, filesdomain.ErrObjectDeleted) {
			t.Fatalf("ResolveQuotes(revoked) = %v, want ErrObjectDeleted", err)
		}
	})
}

// TestDeletePurgeConcurrentPG verifies that DeleteBranchIn and PurgeDeletedIn
// serialize on the tree row lock without deadlocking or corrupting tree state.
func TestDeletePurgeConcurrent(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{data.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		st := data.New(db, wire.NewRegistry())
		owner := kernel.OwnerID("o-dp")
		const rounds = 8
		for i := range rounds {
			tree := kernel.TreeID("t-dp-" + string(rune('a'+i)))
			root := kernel.BranchID("b-root-" + string(rune('a'+i)))
			b1 := kernel.BranchID("b-1-" + string(rune('a'+i)))
			b2 := kernel.BranchID("b-2-" + string(rune('a'+i)))
			_, holdRoot := db.Process().Hold(ctx, kernel.WriterKey(root))
			if err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
				r := st.Bind(tx, &txFacts{})
				if err := app.NewOpenRoot().Do(ctx, r, owner, tree, root, t0); err != nil {
					return err
				}
				l, err := r.Leases().Acquire(ctx, kernel.WriterKey(root))
				if err != nil {
					return err
				}
				if _, _, err := app.NewAppendEntries().Do(ctx, r, root, 1, &l, []wire.Entry{
					wire.Node{ID: kernel.NodeID("n-" + string(rune('a'+i))), Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "hi"}}},
				}); err != nil {
					return err
				}
				if err := r.Leases().Release(ctx, l); err != nil {
					return err
				}
				for idx, child := range []kernel.BranchID{b1, b2} {
					if _, _, err := app.NewForkBranch().Do(ctx, r, app.ForkInput{
						Owner: owner, Parent: root, At: kernel.NodeID("n-" + string(rune('a'+i))), Kind: wire.BranchUser, Child: child, Time: t0,
					}); err != nil {
						return err
					}
					_, holdChild := db.Process().Hold(ctx, kernel.WriterKey(child))
					defer holdChild()
					lc, err := r.Leases().Acquire(ctx, kernel.WriterKey(child))
					if err != nil {
						return err
					}
					if _, _, err := app.NewAppendEntries().Do(ctx, r, child, 1, &lc, []wire.Entry{
						wire.Node{ID: kernel.NodeID("nc-" + string(rune('a'+i)) + "-" + string(rune('1'+idx))), Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "branch msg"}}},
					}); err != nil {
						return err
					}
					if err := r.Leases().Release(ctx, lc); err != nil {
						return err
					}
				}
				// Soft-delete b1 so it is due for purge.
				site, err := app.LockDeleteIn(ctx, r, owner, b1)
				if err != nil {
					return err
				}
				_, err = app.DeleteBranchIn(ctx, r, site, nil, t0)
				return err
			}); err != nil {
				holdRoot()
				t.Fatal(err)
			}
			holdRoot()

			// Race DeleteBranchIn(b2) against PurgeDeletedIn(due) on the same tree.
			start := make(chan struct{})
			var wg sync.WaitGroup
			var delErr, purgeErr error
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				delErr = db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
					r := st.Bind(tx, &txFacts{})
					site, err := app.LockDeleteIn(ctx, r, owner, b2)
					if err != nil {
						return err
					}
					_, err = app.DeleteBranchIn(ctx, r, site, nil, domain.PurgeDue(t0))
					return err
				})
			}()
			go func() {
				defer wg.Done()
				<-start
				purgeErr = db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
					r := st.Bind(tx, &txFacts{})
					_, err := app.PurgeDeletedIn(ctx, r, domain.PurgeDue(t0).Add(time.Second))
					return err
				})
			}()
			close(start)
			wg.Wait()
			if delErr != nil {
				t.Fatalf("round %d DeleteBranchIn: %v", i, delErr)
			}
			if purgeErr != nil {
				t.Fatalf("round %d PurgeDeletedIn: %v", i, purgeErr)
			}
		}
	})
}
