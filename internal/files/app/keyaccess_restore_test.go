package app_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/store"
)

// Restores old internal/ctxutil/ctxutil.go:331-357: a key the caller names
// is checked only for safety and the u/<owner>/ prefix, so an object the
// files store has no record of (one the old system stored) is allowed,
// read and signed by its key; whether it exists is the read's question.
func TestKeyAccessUnrecorded(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		const old = "u/u1/images/legacy-upload.png"
		if _, err := f.blobs.Put(context.Background(), old, strings.NewReader("png"),
			blob.PutOpts{Size: 3, SHA256: sha256.Sum256([]byte("png"))}); err != nil {
			t.Fatal(err)
		}
		mine, err := f.upload(user, app.UploadImage, "a.png", "image/png", pngBytes)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{old, "u/u1/files/NOSUCHOBJECT", strings.Replace(mine.Key, ".png", ".gif", 1)} {
			m, err := app.NewKeyAccess(f.db, f.bind).Do(f.ctx, user.Owner, key)
			if err != nil || m.Key != key {
				t.Errorf("key %q = %+v, %v; want allowed", key, m, err)
			}
		}
		data, _, err := app.NewReadBytes(f.db, f.bind, f.blobs, f.cfg).Do(f.ctx, user.Owner, old, app.MaxInlineBytes)
		if err != nil || string(data) != "png" {
			t.Fatalf("read = %q, %v", data, err)
		}
		if _, _, err := app.NewReadBytes(f.db, f.bind, f.blobs, f.cfg).Do(f.ctx, user.Owner, old, 2); !errors.Is(err, domain.ErrTooLarge) {
			t.Fatalf("over the bound = %v, want ErrTooLarge", err)
		}
		if _, err := app.NewKeyURL(f.db, f.bind, f.blobs, f.clock).Do(f.ctx, user.Owner, old); err != nil {
			t.Fatalf("sign = %v", err)
		}
		for _, key := range []string{old, "u/u1/../u2/a.png", "/u/u1/a.png"} {
			if _, err := app.NewKeyAccess(f.db, f.bind).Do(f.ctx, other.Owner, key); !errors.Is(err, domain.ErrForbiddenKey) {
				t.Errorf("key %q of u2 = %v, want ErrForbiddenKey", key, err)
			}
		}
	})
}

func TestKeyAccessFailClosedStagingAndObjectKeys(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		ka := app.NewKeyAccess(f.db, f.bind)

		// 1. Staging keys are always rejected with ErrForbiddenKey.
		for _, key := range []string{
			"u/u1/.staging/draft.png",
			"u/u1/sub/.staging/draft.png",
			"u/u1/.staging",
			blob.StagingKey("u/u1/a.png"),
		} {
			if _, err := ka.Do(f.ctx, user.Owner, key); !errors.Is(err, domain.ErrForbiddenKey) {
				t.Errorf("staging key %q = %v, want ErrForbiddenKey", key, err)
			}
		}

		// 2. Unrecorded u/<owner>/o/<id> keys fail closed even when a blob exists.
		unrecordedObjKey := domain.ObjectKey(user.Owner, domain.NewObjectID())
		if _, err := f.blobs.Put(context.Background(), unrecordedObjKey, strings.NewReader("raw"),
			blob.PutOpts{Size: 3, SHA256: sha256.Sum256([]byte("raw"))}); err != nil {
			t.Fatal(err)
		}
		if _, err := ka.Do(f.ctx, user.Owner, unrecordedObjKey); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Errorf("unrecorded object key %q = %v, want ErrForbiddenKey", unrecordedObjKey, err)
		}
		if _, err := ka.Do(f.ctx, user.Owner, "u/u1/o/not-recorded/file.png"); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Errorf("unrecorded nested o/ key = %v, want ErrForbiddenKey", err)
		}

		// 3. UseEntry objects stored at u/<owner>/o/<id> are rejected by KeyAccess.
		ev := f.mustWrite(user, "docs/secret.txt", "secret", "")
		entryObjKey := domain.ObjectKey(user.Owner, ev.ObjectID)
		if _, err := ka.Do(f.ctx, user.Owner, entryObjKey); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Errorf("UseEntry key %q = %v, want ErrForbiddenKey", entryObjKey, err)
		}

		// 4. Key-mismatched u/<owner>/o/<id> (object exists as named attachment
		// under another key) fails closed.
		named, err := f.upload(user, app.UploadImage, "pic.png", "image/png", pngBytes)
		if err != nil {
			t.Fatal(err)
		}
		mismatchKey := domain.ObjectKey(user.Owner, named.ID)
		if _, err := ka.Do(f.ctx, user.Owner, mismatchKey); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Errorf("key-mismatched object key %q = %v, want ErrForbiddenKey", mismatchKey, err)
		}

		// 5. Legitimate committed u/<owner>/o/<id> draft attachment and
		// stepped-aside named attachment under o/ are allowed.
		k := f.keys(false)
		draft, err := k.UploadDraft(f.ctx, app.UploadRequest{
			Actor: user, Kind: app.UploadImage, Filename: "shot.png", MediaType: "image/png", Data: pngBytes,
		}, "draft-ok")
		if err != nil {
			t.Fatal(err)
		}
		got, err := ka.Do(f.ctx, user.Owner, draft.Key)
		if err != nil || got.ID != draft.ID {
			t.Fatalf("live draft object key %q = %+v, %v; want %s", draft.Key, got, err, draft.ID)
		}
		stepped, err := k.Upload(f.ctx, app.UploadRequest{
			Actor: user, Kind: app.UploadFile, Dir: "o", Filename: "note.txt", MediaType: "text/plain", Data: []byte("hi"),
		})
		if err != nil {
			t.Fatal(err)
		}
		if got, err := ka.Do(f.ctx, user.Owner, stepped.Key); err != nil || got.ID != stepped.ID {
			t.Fatalf("stepped-aside named key %q = %+v, %v; want %s", stepped.Key, got, err, stepped.ID)
		}

		// 6. A UseEntry object stays fail-closed after read-only LookupFileID,
		// becomes accessible through KeyAccess once explicitly shared via
		// ShareFileIDs inside a transaction for the exact observed ObjectID,
		// and fails closed again after the entry is deleted (releasing the object).
		shareInTx := func(targets ...app.FileShareTarget) error {
			return f.db.InTx(f.ctx, func(txCtx context.Context, tx store.Tx) error {
				return k.ShareFileIDs(txCtx, tx, user.Owner, targets)
			})
		}
		resolvedEv, resolvedKey, err := k.LookupFileID(f.ctx, user.Owner, ev.FileID)
		if err != nil || resolvedKey != entryObjKey || resolvedEv.FileID != ev.FileID || resolvedEv.ObjectID != ev.ObjectID {
			t.Fatalf("LookupFileID(%s) = (%+v, %q, %v)", ev.FileID, resolvedEv, resolvedKey, err)
		}
		if _, err := ka.Do(f.ctx, user.Owner, entryObjKey); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Errorf("LookupFileID must stay read-only: key %q = %v, want ErrForbiddenKey", entryObjKey, err)
		}
		if err := k.ShareFileIDs(f.ctx, nil, user.Owner, []app.FileShareTarget{{FileID: resolvedEv.FileID, ObjectID: resolvedEv.ObjectID}}); err == nil {
			t.Fatal("ShareFileIDs with nil tx must return an error")
		}
		if err := shareInTx(app.FileShareTarget{FileID: resolvedEv.FileID, ObjectID: resolvedEv.ObjectID}); err != nil {
			t.Fatalf("ShareFileIDs(%s): %v", resolvedEv.FileID, err)
		}
		if got, err := ka.Do(f.ctx, user.Owner, entryObjKey); err != nil || got.ID != ev.ObjectID {
			t.Fatalf("shared UseEntry key %q = %+v, %v; want %s", entryObjKey, got, err, ev.ObjectID)
		}
		sp := app.NewSpace(f.db, f.bind, f.blobs, f.clock, f.cfg, []byte("test-grant-key-32-bytes-long!!!!"), 5*time.Minute)
		if err := sp.DeleteEntryWithImpact(f.ctx, user.Owner, ev.Path, "", false, "", nil); err != nil {
			t.Fatalf("delete shared entry: %v", err)
		}
		if _, err := ka.Do(f.ctx, user.Owner, entryObjKey); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Errorf("deleted shared UseEntry key %q = %v, want ErrForbiddenKey", entryObjKey, err)
		}

		// 7. Phase 1 -> Phase 3 TOCTOU protection: if an entry is replaced
		// between LookupFileID and ShareFileIDs, ShareFileIDs rejects with
		// ErrVersionConflict and grants neither the old nor the new object.
		v1 := f.mustWrite(user, "docs/toctou.txt", "version-1", "")
		lkEv, lkKey, err := k.LookupFileID(f.ctx, user.Owner, v1.FileID)
		if err != nil || lkEv.ObjectID != v1.ObjectID {
			t.Fatalf("LookupFileID(toctou) = (%+v, %q, %v)", lkEv, lkKey, err)
		}
		v2 := f.mustWrite(user, "docs/toctou.txt", "version-2", v1.Token)
		if v2.FileID != v1.FileID || v2.ObjectID == v1.ObjectID {
			t.Fatalf("expected overwrite to keep file_id and replace object_id: v1=%+v v2=%+v", v1, v2)
		}
		if err := shareInTx(app.FileShareTarget{FileID: lkEv.FileID, ObjectID: lkEv.ObjectID}); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("stale ShareFileIDs = %v, want ErrVersionConflict", err)
		}
		if _, err := ka.Do(f.ctx, user.Owner, lkKey); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Errorf("old object key %q leaked grant: %v", lkKey, err)
		}
		v2Key := domain.ObjectKey(user.Owner, v2.ObjectID)
		if _, err := ka.Do(f.ctx, user.Owner, v2Key); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Errorf("new object key %q leaked grant on stale share: %v", v2Key, err)
		}
		// Fresh (FileID, v2.ObjectID) succeeds and grants v2Key only.
		if err := shareInTx(app.FileShareTarget{FileID: v2.FileID, ObjectID: v2.ObjectID}); err != nil {
			t.Fatalf("fresh ShareFileIDs = %v", err)
		}
		if got, err := ka.Do(f.ctx, user.Owner, v2Key); err != nil || got.ID != v2.ObjectID {
			t.Fatalf("shared v2 key %q = %+v, %v; want %s", v2Key, got, err, v2.ObjectID)
		}
		if _, err := ka.Do(f.ctx, user.Owner, lkKey); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Errorf("replaced v1 key %q = %v, want ErrForbiddenKey", lkKey, err)
		}

		// 8. Replacing a File Space entry after ShareFileIDs keeps the shared
		// UseEntry object live during DraftOrphanTTL for KeyAccess and
		// BindConversationUploadsInTx while a queued turn awaits delivery.
		queuedV1 := f.mustWrite(user, "docs/queued.txt", "queued-v1", "")
		queuedKey := domain.ObjectKey(user.Owner, queuedV1.ObjectID)
		if err := shareInTx(app.FileShareTarget{FileID: queuedV1.FileID, ObjectID: queuedV1.ObjectID}); err != nil {
			t.Fatalf("ShareFileIDs(queuedV1): %v", err)
		}
		// Edit the space file before the queued turn binds its reference.
		queuedV2 := f.mustWrite(user, "docs/queued.txt", "queued-v2", queuedV1.Token)
		if queuedV2.ObjectID == queuedV1.ObjectID {
			t.Fatalf("expected new object on edit: v1=%+v v2=%+v", queuedV1, queuedV2)
		}
		if obj, _, ok := f.object(user.Owner, queuedV1.ObjectID); !ok || !obj.Live() {
			t.Fatalf("shared queuedV1 object after edit = %+v (ok=%v), want Live", obj.Snapshot(), ok)
		}
		if _, ok := f.reclaim(queuedV1.ObjectID, app.StageDraft); !ok {
			t.Fatal("expected StageDraft reclaim scheduled for replaced shared UseEntry")
		}
		if got, err := ka.Do(f.ctx, user.Owner, queuedKey); err != nil || got.ID != queuedV1.ObjectID {
			t.Fatalf("KeyAccess after edit of shared UseEntry = %+v, %v; want %s", got, err, queuedV1.ObjectID)
		}
		// Queued turn now delivers and binds queuedV1 via BindConversationUploadsInTx.
		var bound []app.BoundUpload
		if err := f.db.InTx(f.ctx, func(txCtx context.Context, tx store.Tx) error {
			var berr error
			bound, berr = sp.Refs().BindConversationUploadsInTx(txCtx, tx, app.BindUploadsRequest{
				Owner:    user.Owner,
				TreeID:   "t-queued",
				BranchID: "b-queued",
				Items: []app.UploadBindItem{{
					ObjectID:  queuedV1.ObjectID,
					Key:       queuedKey,
					FileID:    queuedV1.FileID,
					Name:      "queued.txt",
					MediaType: "text/plain",
					NodeID:    "n-queued",
					PartIndex: 0,
				}},
			})
			return berr
		}); err != nil {
			t.Fatalf("BindConversationUploadsInTx(queuedV1): %v", err)
		}
		if len(bound) != 1 || bound[0].ObjectID != queuedV1.ObjectID {
			t.Fatalf("bound queuedV1 = %+v, want object %s", bound, queuedV1.ObjectID)
		}

		// 9. UseAttachment-backed File Space entry (e.g. saved to Downloads/ via
		// CopyAttachment, zero active refs) queued via ShareFileIDs and
		// overwritten in File Space must stay live during DraftOrphanTTL.
		attDraft, err := k.UploadDraft(f.ctx, app.UploadRequest{
			Actor: user, Kind: app.UploadFile, Filename: "saved-att.txt", MediaType: "text/plain", Data: []byte("att-v1"),
		}, "saved-att-1")
		if err != nil {
			t.Fatalf("UploadDraft: %v", err)
		}
		dlPath, _ := domain.ParsePath("Downloads/saved-att.txt")
		dlV1, err := sp.CopyAttachment(f.ctx, user.Owner, attDraft.Key, dlPath, nil)
		if err != nil {
			t.Fatalf("CopyAttachment: %v", err)
		}
		// Advance clock past initial draft expiry so ShareFileIDs must refresh DraftOrphanTTL.
		f.clock.advance(app.DraftOrphanTTL + time.Minute)
		if err := shareInTx(app.FileShareTarget{FileID: dlV1.FileID, ObjectID: dlV1.ObjectID}); err != nil {
			t.Fatalf("ShareFileIDs(dlV1): %v", err)
		}
		dlV2 := f.mustWrite(user, "Downloads/saved-att.txt", "att-v2", dlV1.Token)
		if dlV2.ObjectID == dlV1.ObjectID {
			t.Fatalf("expected new object on overwrite: v1=%+v v2=%+v", dlV1, dlV2)
		}
		if obj, _, ok := f.object(user.Owner, dlV1.ObjectID); !ok || !obj.Live() {
			t.Fatalf("shared UseAttachment object after overwrite = %+v (ok=%v), want Live", obj.Snapshot(), ok)
		}
		if _, ok := f.reclaim(dlV1.ObjectID, app.StageDraft); !ok {
			t.Fatal("expected StageDraft reclaim scheduled for overwritten UseAttachment-backed entry")
		}
		if got, err := ka.Do(f.ctx, user.Owner, attDraft.Key); err != nil || got.ID != dlV1.ObjectID {
			t.Fatalf("KeyAccess after overwrite of shared UseAttachment = %+v, %v; want %s", got, err, dlV1.ObjectID)
		}
	})
}
