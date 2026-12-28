package app_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// TestNamespaceGateMoveSessionDriftAndCommitRetry verifies §4.2 item 2:
//   - Moving a bound Uploads/<session> directory into a gated prefix is rejected.
//   - A historical SessionFolder pointing inside a gated prefix falls back to
//     a safe Uploads/<uuid> directory in BindConversationUploadsInTx.
//   - force == true DeleteConflictError{Drifted: true} returns an epoch-prefixed
//     ImpactToken that fails closed across an epoch bump and succeeds otherwise.
//   - CommitEntryUploads targeting a path inside the gated prefix enforces the
//     bound epoch fence in forward lock order.
func TestNamespaceGateMoveSessionDriftAndCommitRetry(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		ctx := f.ctx
		owner := user.Owner
		gate := newFakeGate(".agents/memories")
		cfg := f.cfg.WithNamespaceGates(gate)
		secret := []byte("test-secret-key-0123456789abcdef")
		dbBlobs := &directTestBlobs{testBlobs: f.blobs}
		space := app.NewSpace(f.db, f.bind, dbBlobs, f.clock, cfg, secret, time.Minute)
		refs := app.NewRefService(f.db, f.bind, f.clock, cfg)

		// 1. Seed a committed attachment object and bind it to a conversation session folder.
		attBody := []byte("hello-att")
		keys := app.NewKeys(f.db, f.bind, f.blobs, false, f.clock, cfg)
		attKey, err := keys.Put(ctx, owner, "idem-gate-1", "text/plain", bytes.NewReader(attBody))
		if err != nil {
			t.Fatalf("keys.Put: %v", err)
		}
		bindReq := app.BindUploadsRequest{
			Owner:    owner,
			TreeID:   kernel.TreeID("tree-gate-1"),
			BranchID: kernel.BranchID("br-gate-1"),
			Items: []app.UploadBindItem{{
				Key:       attKey,
				Name:      "hello.txt",
				MediaType: "text/plain",
				Size:      int64(len(attBody)),
				NodeID:    kernel.NodeID("n1"),
				PartIndex: 0,
			}},
		}
		if err := f.db.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
			_, berr := refs.BindConversationUploadsInTx(txCtx, tx, bindReq)
			return berr
		}); err != nil {
			t.Fatalf("bind uploads: %v", err)
		}

		// Moving the bound session folder into .agents/memories must fail.
		var sf domain.SessionFolder
		var hasSF bool
		if err := f.db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			var rerr error
			sf, hasSF, rerr = f.bind.Rows(sn).SessionFolder(owner, bindReq.TreeID)
			return rerr
		}); err != nil {
			t.Fatalf("read SessionFolder: %v", err)
		}
		if !hasSF {
			t.Fatal("expected session folder after bind")
		}
		dst := path(t, ".agents/memories/hijacked")
		if _, merr := space.MoveTree(ctx, owner, sf.FolderPath, dst, nil); !errors.Is(merr, domain.ErrInvalidPath) {
			t.Fatalf("MoveTree bound session folder into gated prefix err = %v, want ErrInvalidPath", merr)
		}

		// 2. Historical SessionFolder inside gated prefix falls back to Uploads/<uuid>.
		gatedTree := kernel.TreeID("tree-gated-hist")
		gatedDir := path(t, ".agents/memories/legacy-uploads")
		if err := f.db.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
			return f.bind.Bind(txCtx, tx).UpsertSessionFolder(domain.SessionFolder{
				Owner: owner, TreeID: gatedTree, FolderPath: gatedDir, CreatedAt: f.clock.Now(),
			})
		}); err != nil {
			t.Fatalf("set historical session folder: %v", err)
		}
		var bound []app.BoundUpload
		if err := f.db.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
			var berr error
			bound, berr = refs.BindConversationUploadsInTx(txCtx, tx, app.BindUploadsRequest{
				Owner:    owner,
				TreeID:   gatedTree,
				BranchID: kernel.BranchID("br-gated-hist"),
				Items: []app.UploadBindItem{{
					Key:       attKey,
					Name:      "hist.txt",
					MediaType: "text/plain",
					Size:      int64(len(attBody)),
					NodeID:    kernel.NodeID("n2"),
					PartIndex: 0,
				}},
			})
			return berr
		}); err != nil {
			t.Fatalf("BindConversationUploadsInTx fallback: %v", err)
		}
		if len(bound) != 1 || strings.HasPrefix(bound[0].Path.String(), ".agents/memories") {
			t.Fatalf("fallback bound path = %+v, want safe Uploads/ prefix outside .agents/memories", bound)
		}

		// 3. Drifted force delete returns epoch-wrapped ImpactToken.
		gatedPath := path(t, ".agents/memories/global/cards/drift.md")
		ev, err := space.Put(ctx, owner, gatedPath, []byte("drift"), "text/markdown", nil)
		if err != nil {
			t.Fatalf("put drift card: %v", err)
		}
		imp, err := space.DeleteImpact(ctx, owner, gatedPath, false)
		if err != nil {
			t.Fatalf("DeleteImpact: %v", err)
		}
		// Add a conversation reference after DeleteImpact so force delete drifts.
		if err := f.db.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
			return f.bind.Bind(txCtx, tx).InsertReferences([]domain.FileReference{{
				RefID: "ref-drift-1", Owner: owner, FileID: ev.FileID, ObjectID: ev.ObjectID,
				BranchID: kernel.BranchID("br-drift"), NodeID: kernel.NodeID("n-drift"),
				CreatedAt: f.clock.Now(),
			}})
		}); err != nil {
			t.Fatalf("add node ref: %v", err)
		}
		err = space.DeleteEntryWithImpact(ctx, owner, gatedPath, ev.Token, true, imp.ImpactToken, nil)
		var dce *domain.DeleteConflictError
		if !errors.As(err, &dce) || !dce.Drifted {
			t.Fatalf("drifted force delete err = %v, want *DeleteConflictError{Drifted:true}", err)
		}
		if !strings.HasPrefix(dce.Impact.ImpactToken, "0:") {
			t.Fatalf("drifted ImpactToken = %q, want epoch prefix 0:", dce.Impact.ImpactToken)
		}
		// Bumping epoch invalidates the drifted token.
		gate.mu.Lock()
		gate.epoch = 1
		gate.mu.Unlock()
		if err := space.DeleteEntryWithImpact(ctx, owner, gatedPath, ev.Token, true, dce.Impact.ImpactToken, nil); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("stale drifted token err = %v, want ErrVersionConflict", err)
		}

		// 4. PlanServerUpload + CommitEntryUploads enforces bound epoch fence.
		stagedBody := []byte("data")
		plans, err := space.PlanServerUpload(ctx, owner, []domain.ManifestItem{{
			Path:      ".agents/memories/global/cards/staged.md",
			Size:      int64(len(stagedBody)),
			Hash:      domain.HashOf(stagedBody),
			MediaType: "text/markdown",
		}})
		if err != nil || len(plans) != 1 || plans[0].Upload == nil {
			t.Fatalf("PlanServerUpload: plans=%+v err=%v", plans, err)
		}
		blobKey := strings.TrimPrefix(plans[0].Upload.Signed.URL, "https://storage.example.test/")
		if _, err := f.blobs.Put(ctx, blobKey, bytes.NewReader(stagedBody), blob.PutOpts{
			Size: int64(len(stagedBody)), SHA256: sha256.Sum256(stagedBody), ContentType: "text/markdown",
		}); err != nil {
			t.Fatalf("staged blob put: %v", err)
		}
		gate.mu.Lock()
		gate.epoch = 2
		gate.mu.Unlock()
		if _, err := space.CommitEntryUploads(ctx, owner, []domain.ObjectID{plans[0].Upload.ID}); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("CommitEntryUploads across epoch bump err = %v, want ErrVersionConflict", err)
		}

		// 5. MoveEntryWithOptions(Overwrite:true) wraps epoch prefix in DeleteConflictError.
		srcPath, err := domain.ParsePath("notes/move_src.md")
		if err != nil {
			t.Fatal(err)
		}
		gate.mu.Lock()
		gate.busy = false
		gate.epoch = 3
		gate.mu.Unlock()
		if _, err := space.Put(ctx, owner, srcPath, []byte("src"), "text/markdown", nil); err != nil {
			t.Fatalf("put move src: %v", err)
		}
		if _, err := space.MoveEntryWithOptions(ctx, owner, srcPath, gatedPath, app.MoveOptions{Overwrite: true}, nil); !errors.As(err, &dce) {
			t.Fatalf("MoveEntryWithOptions overwrite conflict err = %v, want *DeleteConflictError", err)
		} else if !strings.HasPrefix(dce.Impact.ImpactToken, "3:") {
			t.Fatalf("MoveEntryWithOptions ImpactToken = %q, want epoch prefix 3:", dce.Impact.ImpactToken)
		}
	})
}
