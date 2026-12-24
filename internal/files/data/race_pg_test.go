package data_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

func newTestSpace(f *fx) *app.Space {
	return app.NewSpace(f.db, f.bind, f.blobs, f.clock, f.cfg, []byte("test-space-signing-key-32-bytes!"), 10*time.Minute)
}

func putSpaceEntry(t *testing.T, sp *app.Space, owner kernel.OwnerID, rawPath string, body []byte) domain.EntryView {
	t.Helper()
	v, err := sp.Put(t.Context(), owner, mustPath(t, rawPath), body, "text/plain", nil)
	must(t, "put "+rawPath, err)
	return v
}

// TestAddRefsVsForceDeleteRacePG races concurrent reference creation against
// force-delete on the same file. Serialization under LockOwnerNamespace guarantees
// no active reference is left pointing to a released/missing object.
func TestAddRefsVsForceDeleteRacePG(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		ctx := t.Context()
		sp := newTestSpace(f)
		refs := sp.Refs()

		for round := range 5 {
			p := mustPath(t, fmt.Sprintf("race/refdel-%d.txt", round))
			v := putSpaceEntry(t, sp, "o1", p.String(), []byte("hello"))
			impact, err := sp.DeleteImpact(ctx, "o1", p, false)
			must(t, "impact", err)

			refID := fmt.Sprintf("b%d:n%d:0", round, round)
			var wg sync.WaitGroup
			var refErr, delErr error
			wg.Add(2)
			go func() {
				defer wg.Done()
				refErr = db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
					s := f.bind.Bind(ctx, tx)
					if err := s.LockOwnerNamespace(db.Engine(), "o1"); err != nil {
						return err
					}
					return s.InsertReferences([]domain.FileReference{{
						Owner:     "o1",
						RefKind:   domain.RefKindConvNode,
						RefID:     refID,
						ObjectID:  v.ObjectID,
						FileID:    v.FileID,
						BranchID:  kernel.BranchID(fmt.Sprintf("b%d", round)),
						NodeID:    kernel.NodeID(fmt.Sprintf("n%d", round)),
						CreatedAt: f.clock.Now(),
					}})
				})
			}()
			go func() {
				defer wg.Done()
				delErr = sp.DeleteEntryWithImpact(ctx, "o1", p, "", true, impact.ImpactToken, nil)
			}()
			wg.Wait()

			if refErr != nil {
				t.Fatalf("round %d insert ref err: %v", round, refErr)
			}
			// Either delete succeeded (before ref landed) or returned DeleteConflictError
			// (because ref landed first and drifted ImpactToken!).
			var conflict *domain.DeleteConflictError
			if delErr != nil && !errors.As(delErr, &conflict) {
				t.Fatalf("round %d unexpected delete err: %v", round, delErr)
			}
			// If delete failed with conflict, the entry and ref must both stay live.
			if delErr != nil {
				if err := refs.CheckRefLive(ctx, "o1", refID, v.FileID, ""); err != nil {
					t.Fatalf("round %d delete rejected with conflict but ref not live: %v", round, err)
				}
			}
		}
	})
}

// TestMoveTreeVsChildPutRacePG races MoveTree(/dir -> /dir2) against Put(/dir/new.txt)
// to verify LockOwnerNamespace prevents split-brain partial moves.
func TestMoveTreeVsChildPutRacePG(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		ctx := t.Context()
		sp := newTestSpace(f)

		for round := range 5 {
			src := mustPath(t, fmt.Sprintf("mt%d/src", round))
			dst := mustPath(t, fmt.Sprintf("mt%d/dst", round))
			v1 := putSpaceEntry(t, sp, "o1", src.String()+"/a.txt", []byte("a"))
			v2 := putSpaceEntry(t, sp, "o1", src.String()+"/sub/b.txt", []byte("b"))

			var wg sync.WaitGroup
			var moveErr, putErr error
			wg.Add(2)
			go func() {
				defer wg.Done()
				_, moveErr = sp.MoveTree(ctx, "o1", src, dst, nil)
			}()
			go func() {
				defer wg.Done()
				_, putErr = sp.Put(ctx, "o1", mustPath(t, src.String()+"/new.txt"), []byte("new"), "text/plain", nil)
			}()
			wg.Wait()

			must(t, "moveTree", moveErr)
			must(t, "put child", putErr)

			// Original a.txt and sub/b.txt must both be under dst with unchanged file_ids.
			gotA, err := sp.Stat(ctx, "o1", mustPath(t, dst.String()+"/a.txt"))
			must(t, "stat dst/a.txt", err)
			gotB, err := sp.Stat(ctx, "o1", mustPath(t, dst.String()+"/sub/b.txt"))
			must(t, "stat dst/sub/b.txt", err)
			if gotA.FileID != v1.FileID || gotB.FileID != v2.FileID {
				t.Fatalf("file_ids changed across MoveTree: a=%s/%s b=%s/%s", gotA.FileID, v1.FileID, gotB.FileID, v2.FileID)
			}
			// new.txt must exist in exactly one place (either moved into dst or created after move in src).
			_, errDst := sp.Stat(ctx, "o1", mustPath(t, dst.String()+"/new.txt"))
			_, errSrc := sp.Stat(ctx, "o1", mustPath(t, src.String()+"/new.txt"))
			if (errDst == nil) == (errSrc == nil) {
				t.Fatalf("round %d split-brain for new.txt: dstErr=%v srcErr=%v", round, errDst, errSrc)
			}
		}
	})
}

// TestDeleteTreeVsChildInsertRacePG races DeleteTree(/dir) against Put(/dir/new.txt)
// to verify serialized execution with zero partial deletion.
func TestDeleteTreeVsChildInsertRacePG(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		ctx := t.Context()
		sp := newTestSpace(f)

		for round := range 5 {
			dir := mustPath(t, fmt.Sprintf("dt%d", round))
			putSpaceEntry(t, sp, "o1", dir.String()+"/a.txt", []byte("a"))
			putSpaceEntry(t, sp, "o1", dir.String()+"/b.txt", []byte("b"))

			var wg sync.WaitGroup
			var delErr, putErr error
			wg.Add(2)
			go func() {
				defer wg.Done()
				delErr = sp.DeleteTree(ctx, "o1", dir)
			}()
			go func() {
				defer wg.Done()
				_, putErr = sp.Put(ctx, "o1", mustPath(t, dir.String()+"/c.txt"), []byte("c"), "text/plain", nil)
			}()
			wg.Wait()

			must(t, "deleteTree", delErr)
			must(t, "put c.txt", putErr)

			// a.txt and b.txt must always be gone.
			if _, err := sp.Stat(ctx, "o1", mustPath(t, dir.String()+"/a.txt")); !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("round %d a.txt survived deleteTree: %v", round, err)
			}
			if _, err := sp.Stat(ctx, "o1", mustPath(t, dir.String()+"/b.txt")); !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("round %d b.txt survived deleteTree: %v", round, err)
			}
		}
	})
}

// TestModelReadURLVsForceDeleteRacePG races stateless ModelReadURL signing
// against force-deleting the file. After delete commits, any minted token must
// fail OpenModelAttachment with ErrObjectDeleted or ErrNotFound.
func TestModelReadURLVsForceDeleteRacePG(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		ctx := t.Context()
		modelCfg, err := f.cfg.WithModelURLs("https://app.example.com", kernel.NewSecret("0123456789abcdef0123456789abcdef"))
		must(t, "model urls", err)
		sp := app.NewSpace(db, f.bind, f.blobs, f.clock, modelCfg, []byte("test-secret-0123456789abcdef"), 10*time.Minute)
		keys := app.NewKeys(db, f.bind, f.blobs, false, f.clock, modelCfg)

		for round := range 5 {
			meta, err := keys.UploadDraft(ctx, app.UploadRequest{
				Actor: domain.Actor{Owner: "o1"}, Filename: fmt.Sprintf("g-%d.txt", round), MediaType: "text/plain", Data: []byte("secret-bytes"),
			}, fmt.Sprintf("race-grant-%d", round))
			must(t, "upload draft", err)
			p := mustPath(t, fmt.Sprintf("grant/g-%d.txt", round))
			v, err := sp.CopyAttachment(ctx, "o1", meta.Key, p, nil)
			must(t, "copy attachment", err)
			impact, err := sp.DeleteImpact(ctx, "o1", p, false)
			must(t, "impact", err)

			var wg sync.WaitGroup
			var link string
			var linkErr, delErr error
			wg.Add(2)
			go func() {
				defer wg.Done()
				link, linkErr = keys.ModelReadURL(ctx, "o1", meta.Key, v.FileID, false)
			}()
			go func() {
				defer wg.Done()
				delErr = sp.DeleteEntryWithImpact(ctx, "o1", p, "", true, impact.ImpactToken, nil)
			}()
			wg.Wait()

			must(t, "force delete", delErr)
			if linkErr == nil {
				u, perr := url.Parse(link)
				must(t, "parse model url", perr)
				_, _, body, openErr := keys.OpenModelAttachment(ctx, u.Query().Get("token"), "", false)
				if body != nil {
					_ = body.Close() // cleanup if unexpectedly opened
				}
				if !errors.Is(openErr, domain.ErrObjectDeleted) && !errors.Is(openErr, domain.ErrNotFound) {
					t.Fatalf("round %d token remained readable after force delete: err=%v", round, openErr)
				}
			}
		}
	})
}

// TestDeleteImpactDrift409PG verifies that adding a new reference between
// DeleteImpact computation and forced deletion rejects with DeleteConflictError
// carrying a fresh impact snapshot.
func TestDeleteImpactDrift409PG(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		ctx := t.Context()
		sp := newTestSpace(f)

		p := mustPath(t, "drift/doc.txt")
		v := putSpaceEntry(t, sp, "o1", p.String(), []byte("important"))
		impact1, err := sp.DeleteImpact(ctx, "o1", p, false)
		must(t, "impact1", err)
		if impact1.TotalRefs != 0 {
			t.Fatalf("initial ref count = %d, want 0", impact1.TotalRefs)
		}

		// A new reference lands after impact1 was computed.
		must(t, "add ref", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			s := f.bind.Bind(ctx, tx)
			return s.InsertReferences([]domain.FileReference{{
				Owner:     "o1",
				RefKind:   domain.RefKindConvNode,
				RefID:     "b1:n1:0",
				ObjectID:  v.ObjectID,
				FileID:    v.FileID,
				BranchID:  "b1",
				NodeID:    "n1",
				CreatedAt: f.clock.Now(),
			}})
		}))

		// Force delete with stale impact1.ImpactToken must fail with DeleteConflictError!
		err = sp.DeleteEntryWithImpact(ctx, "o1", p, "", true, impact1.ImpactToken, nil)
		var conflict *domain.DeleteConflictError
		if !errors.As(err, &conflict) {
			t.Fatalf("stale impact token err = %v, want *domain.DeleteConflictError", err)
		}
		if conflict.Impact.TotalRefs != 1 || conflict.Impact.ImpactToken == impact1.ImpactToken {
			t.Fatalf("fresh conflict impact = %+v, want TotalRefs=1 and new token", conflict.Impact)
		}

		// Retrying with the fresh token succeeds.
		err = sp.DeleteEntryWithImpact(ctx, "o1", p, "", true, conflict.Impact.ImpactToken, nil)
		must(t, "delete with fresh impact token", err)
	})
}

// TestSharedObjectReRefAfterDeleteRacePG verifies that force-deleting file A
// while concurrently referencing sibling file B (sharing the same object_id)
// revokes A's refs/grants while keeping B and the backing object live.
func TestSharedObjectReRefAfterDeleteRacePG(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		ctx := t.Context()
		modelCfg, err := f.cfg.WithModelURLs("https://app.example.com", kernel.NewSecret("0123456789abcdef0123456789abcdef"))
		must(t, "model urls", err)
		sp := app.NewSpace(db, f.bind, f.blobs, f.clock, modelCfg, []byte("test-secret-0123456789abcdef"), 10*time.Minute)
		keys := app.NewKeys(db, f.bind, f.blobs, false, f.clock, modelCfg)
		refs := keys.Refs()

		meta, err := keys.UploadDraft(ctx, app.UploadRequest{
			Actor: domain.Actor{Owner: "o1"}, Filename: "a.txt", MediaType: "text/plain", Data: []byte("shared-content"),
		}, "shared-race-1")
		must(t, "upload draft", err)
		pA := mustPath(t, "shared/a.txt")
		pB := mustPath(t, "shared/b.txt")
		vA, err := sp.CopyAttachment(ctx, "o1", meta.Key, pA, nil)
		must(t, "copy attachment -> A", err)
		vB, err := sp.CopyEntry(ctx, "o1", pA, pB, nil)
		must(t, "copy A -> B", err)
		if vB.ObjectID != vA.ObjectID || vB.FileID == vA.FileID {
			t.Fatalf("copy did not share object_id with distinct file_id: A=(%s,%s) B=(%s,%s)",
				vA.ObjectID, vA.FileID, vB.ObjectID, vB.FileID)
		}

		must(t, "seed ref on A", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return f.bind.Bind(ctx, tx).InsertReferences([]domain.FileReference{{
				Owner:     "o1",
				RefKind:   domain.RefKindConvNode,
				RefID:     "bA:nA:0",
				ObjectID:  vA.ObjectID,
				FileID:    vA.FileID,
				BranchID:  "bA",
				NodeID:    "nA",
				CreatedAt: f.clock.Now(),
			}})
		}))
		urlA, err := keys.ModelReadURL(ctx, "o1", meta.Key, vA.FileID, false)
		must(t, "url A", err)
		urlB, err := keys.ModelReadURL(ctx, "o1", meta.Key, vB.FileID, false)
		must(t, "url B", err)
		parsedA, err := url.Parse(urlA)
		must(t, "parse url A", err)
		parsedB, err := url.Parse(urlB)
		must(t, "parse url B", err)

		impactA, err := sp.DeleteImpact(ctx, "o1", pA, false)
		must(t, "impact A", err)

		var wg sync.WaitGroup
		var delErr, addBErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			delErr = sp.DeleteEntryWithImpact(ctx, "o1", pA, "", true, impactA.ImpactToken, nil)
		}()
		go func() {
			defer wg.Done()
			addBErr = db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
				s := f.bind.Bind(ctx, tx)
				if err := s.LockOwnerNamespace(db.Engine(), "o1"); err != nil {
					return err
				}
				return s.InsertReferences([]domain.FileReference{{
					Owner:     "o1",
					RefKind:   domain.RefKindConvNode,
					RefID:     "bB:nB:0",
					ObjectID:  vB.ObjectID,
					FileID:    vB.FileID,
					BranchID:  "bB",
					NodeID:    "nB",
					CreatedAt: f.clock.Now(),
				}})
			})
		}()
		wg.Wait()

		must(t, "force delete A", delErr)
		must(t, "add ref B", addBErr)

		// A is revoked across ref check and scoped model token.
		if err := refs.CheckRefLive(ctx, "o1", "bA:nA:0", vA.FileID, ""); !errors.Is(err, domain.ErrObjectDeleted) {
			t.Fatalf("ref A after delete = %v, want ErrObjectDeleted", err)
		}
		if _, _, body, err := keys.OpenModelAttachment(ctx, parsedA.Query().Get("token"), "", false); !errors.Is(err, domain.ErrObjectDeleted) {
			if body != nil {
				_ = body.Close() // cleanup
			}
			t.Fatalf("token A after delete = %v, want ErrObjectDeleted", err)
		}

		// B and backing object remain live!
		if err := refs.CheckRefLive(ctx, "o1", "bB:nB:0", vB.FileID, ""); err != nil {
			t.Fatalf("ref B after A deleted = %v, want nil", err)
		}
		_, _, bodyB, err := keys.OpenModelAttachment(ctx, parsedB.Query().Get("token"), "", false)
		must(t, "token B still live", err)
		_ = bodyB.Close() // cleanup
	})
}
