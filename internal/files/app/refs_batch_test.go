package app_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// TestCheckRefsDeletedParityAndBatchBoundaries proves dual-engine (SQLite + PG)
// exact parity between batched CheckRefsDeleted and single-item CheckRefLive:
//   - active ref, revoked ref, duplicate ref_id with one revoked row (revoked wins),
//   - unbound FileID live vs revoked,
//   - Key lookup + ID fallback with matching Key vs mismatching Key (must NOT mark deleted),
//   - unscoped (RefID == "" && FileID == "") revoked object,
//   - 200 and 201 item chunk boundaries plus cross-chunk duplicate IDs in Objects & ReferencesByRefIDs.
func TestCheckRefsDeletedParityAndBatchBoundaries(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		refs := app.NewRefService(f.db, f.bind, f.clock, f.cfg)

		// Create 4 real committed objects:
		//  objLive: active reference
		//  objRevRef: revoked specific ref_id
		//  objRevFile: revoked by file_id
		//  objUnscoped: revoked object queried only by key
		//  objNonLive: pending (non-live) object
		objLive, err := f.attach(user, "b-live", "live-bytes")
		if err != nil {
			t.Fatal(err)
		}
		objRevRef, err := f.attach(user, "b-revref", "revref-bytes")
		if err != nil {
			t.Fatal(err)
		}
		objRevFile, err := f.attach(user, "b-revfile", "revfile-bytes")
		if err != nil {
			t.Fatal(err)
		}
		objUnscoped, err := f.attach(user, "b-unscoped", "unscoped-bytes")
		if err != nil {
			t.Fatal(err)
		}
		pendingDecl, err := f.begin(user, domain.UseAttachment, declOf("pending-bytes"), "")
		if err != nil {
			t.Fatal(err)
		}

		// Record references directly in one tx, including a duplicate ref_id
		// with one active and one revoked row (via different object_ids).
		now := f.clock.Now()
		revAt := now
		const (
			refLive    = "conv:b1:n1:0"
			refRevoked = "conv:b1:n2:0"
			refDupMix  = "conv:b1:n3:0"
			refTail201 = "conv:b1:tail-201:0"
			fileLive   = domain.FileID("f-live")
			fileRev    = domain.FileID("f-rev")
		)
		if err := f.db.InTx(f.ctx, func(_ context.Context, tx store.Tx) error {
			st := f.bind.Rows(tx)
			return st.InsertReferences([]domain.FileReference{
				{Owner: user.Owner, ObjectID: objLive, FileID: fileLive, RefKind: domain.RefKindConvNode, RefScope: "conv", BranchID: "b1", NodeID: "n1", RefID: refLive, CreatedAt: now},
				{Owner: user.Owner, ObjectID: objRevRef, FileID: "f-r1", RefKind: domain.RefKindConvNode, RefScope: "conv", BranchID: "b1", NodeID: "n2", RefID: refRevoked, CreatedAt: now, RevokedAt: &revAt},
				{Owner: user.Owner, ObjectID: objRevRef, FileID: "f-r201", RefKind: domain.RefKindConvNode, RefScope: "conv", BranchID: "b1", NodeID: "tail-201", RefID: refTail201, CreatedAt: now, RevokedAt: &revAt},
				{Owner: user.Owner, ObjectID: objRevFile, FileID: fileRev, RefKind: domain.RefKindConvNode, RefScope: "conv", BranchID: "b1", NodeID: "n4", RefID: "conv:b1:n4:0", CreatedAt: now, RevokedAt: &revAt},
				{Owner: user.Owner, ObjectID: objUnscoped, FileID: "f-u1", RefKind: domain.RefKindConvNode, RefScope: "conv", BranchID: "b1", NodeID: "n5", RefID: "conv:b1:n5:0", CreatedAt: now, RevokedAt: &revAt},
				// Two rows with the same ref_id (refDupMix): one active, one revoked -> revoked MUST win deterministically.
				{Owner: user.Owner, ObjectID: objLive, FileID: "f-d1", RefKind: domain.RefKindConvNode, RefScope: "conv", BranchID: "b1", NodeID: "n3", RefID: refDupMix, CreatedAt: now},
				{Owner: user.Owner, ObjectID: objRevRef, FileID: "f-d2", RefKind: domain.RefKindConvNode, RefScope: "conv", BranchID: "b1", NodeID: "n3", RefID: refDupMix, CreatedAt: now, RevokedAt: &revAt},
			})
		}); err != nil {
			t.Fatal(err)
		}

		// Synthesize a mismatching key whose parsed ObjectID points to pendingDecl.ID
		// (non-live!) under an attachment key format while the object's stored Key
		// is different (or empty). ID fallback MUST verify cand.Key() == it.Key!
		mismatchKey := domain.ObjectKey(user.Owner, pendingDecl.ID)

		items := []app.RefCheckItem{
			{RefID: refLive, FileID: fileLive, Key: f.key(user.Owner, objLive)},
			{RefID: refRevoked, FileID: "f-r1", Key: f.key(user.Owner, objRevRef)},
			// Duplicate ref_id with mixed active+revoked rows: BOTH CheckRefsDeleted
			// and single-row CheckRefLive MUST deterministically return deleted=true!
			{RefID: refDupMix, Key: f.key(user.Owner, objLive)},
			{RefID: "", FileID: fileRev, Key: f.key(user.Owner, objRevFile)},
			{RefID: "", FileID: fileLive, Key: f.key(user.Owner, objLive)},
			{RefID: "", FileID: "", Key: f.key(user.Owner, objUnscoped)},
			{RefID: "", FileID: "", Key: f.key(user.Owner, objLive)},
			{RefID: "", FileID: "", Key: f.key(user.Owner, pendingDecl.ID)},
			// Mismatched key for pendingDecl.ID: stored blob_key is attachment key, not object key!
			{RefID: "", FileID: "", Key: mismatchKey},
			// Missing key
			{RefID: "", FileID: "", Key: "u/u1/does-not-exist"},
		}
		got, err := refs.CheckRefsDeleted(f.ctx, user.Owner, items)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(items) {
			t.Fatalf("len(got) = %d, want %d", len(got), len(items))
		}
		for i, it := range items {
			cerr := refs.CheckRefLive(f.ctx, user.Owner, it.RefID, it.FileID, it.Key)
			want := errors.Is(cerr, domain.ErrObjectDeleted)
			if cerr != nil && !want {
				t.Fatalf("item %d CheckRefLive unexpected err: %v", i, cerr)
			}
			if got[i] != want {
				t.Errorf("item %d (%+v): CheckRefsDeleted=%v, CheckRefLive deleted=%v", i, it, got[i], want)
			}
		}
		if !got[2] {
			t.Fatalf("refDupMix must be marked deleted=true by both CheckRefsDeleted and CheckRefLive")
		}

		// 200 and 201 distinct RefID chunk boundaries with a real revoked row at the
		// final index (index 199 for 200, index 200 in the second SQL chunk for 201!).
		for _, n := range []int{200, 201} {
			batch := make([]app.RefCheckItem, n)
			for i := range batch {
				batch[i] = app.RefCheckItem{
					RefID: fmt.Sprintf("conv:b1:distinct-%d-%03d:0", n, i),
					Key:   f.key(user.Owner, objLive),
				}
			}
			batch[n-1] = app.RefCheckItem{RefID: refTail201, Key: f.key(user.Owner, objRevRef)}
			res, err := refs.CheckRefsDeleted(f.ctx, user.Owner, batch)
			if err != nil || len(res) != n {
				t.Fatalf("chunk size %d: len=%d err=%v", n, len(res), err)
			}
			for i := range batch {
				want := i == n-1
				if res[i] != want {
					t.Fatalf("chunk size %d idx %d: got %v, want %v", n, i, res[i], want)
				}
			}
		}

		// Deduplication across chunk boundary (>200) in Objects and ReferencesByRefIDs.
		if err := f.db.Read(f.ctx, func(_ context.Context, sn store.Snapshot) error {
			st := f.bind.Rows(sn)
			objIDs := make([]domain.ObjectID, 205)
			refIDs := make([]string, 205)
			for i := range 205 {
				objIDs[i] = domain.ObjectID(fmt.Sprintf("miss-obj-%d", i))
				refIDs[i] = fmt.Sprintf("conv:b1:miss-ref-%d:0", i)
			}
			objIDs[0], objIDs[204] = objLive, objLive
			refIDs[0], refIDs[204] = refLive, refLive
			objs, err := st.Objects(user.Owner, objIDs)
			if err != nil {
				return err
			}
			if len(objs) != 1 || objs[0].ID() != objLive {
				t.Fatalf("Objects cross-chunk duplicate returned %d rows, want 1", len(objs))
			}
			gotRefs, err := st.ReferencesByRefIDs(user.Owner, refIDs)
			if err != nil {
				return err
			}
			if len(gotRefs) != 1 || gotRefs[0].RefID != refLive {
				t.Fatalf("ReferencesByRefIDs cross-chunk duplicate returned %d rows, want 1", len(gotRefs))
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestBindConversationUploadsPreservesUnicodeName(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		refs := app.NewRefService(f.db, f.bind, f.clock, f.cfg)
		keys := app.NewKeys(f.db, f.bind, f.blobs, false, f.clock, f.cfg)
		body := []byte("%PDF-1.7\n财务")
		key1, err := keys.Put(f.ctx, user.Owner, "idem-bind-zh-1", "application/pdf", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("keys.Put 1: %v", err)
		}
		key2, err := keys.Put(f.ctx, user.Owner, "idem-bind-zh-2", "application/pdf", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("keys.Put 2: %v", err)
		}

		var bound []app.BoundUpload
		if err := f.db.InTx(f.ctx, func(txCtx context.Context, tx store.Tx) error {
			var berr error
			bound, berr = refs.BindConversationUploadsInTx(txCtx, tx, app.BindUploadsRequest{
				Owner:    user.Owner,
				TreeID:   kernel.TreeID("tree-bind-zh"),
				BranchID: kernel.BranchID("br-bind-zh"),
				Items: []app.UploadBindItem{
					{
						Key:       key1,
						Name:      "财务报告.pdf",
						MediaType: "application/pdf",
						Size:      int64(len(body)),
						NodeID:    kernel.NodeID("n1"),
						PartIndex: 0,
					},
					{
						Key:       key2,
						Name:      "财务报告.pdf",
						MediaType: "application/pdf",
						Size:      int64(len(body)),
						NodeID:    kernel.NodeID("n1"),
						PartIndex: 1,
					},
				},
			})
			return berr
		}); err != nil {
			t.Fatalf("BindConversationUploadsInTx: %v", err)
		}
		if len(bound) != 2 {
			t.Fatalf("len(bound) = %d, want 2", len(bound))
		}
		if !strings.HasSuffix(bound[0].Path.String(), "/财务报告.pdf") {
			t.Fatalf("bound[0].Path = %q, want suffix /财务报告.pdf", bound[0].Path)
		}
		if !strings.HasSuffix(bound[1].Path.String(), "/财务报告 (2).pdf") {
			t.Fatalf("bound[1].Path = %q, want suffix /财务报告 (2).pdf", bound[1].Path)
		}
	})
}
