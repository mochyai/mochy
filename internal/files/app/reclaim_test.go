package app_test

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/store"
)

func TestReclaimPendingUpload(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		d := declOf("abandoned")
		up, err := f.begin(user, domain.UseAttachment, d, "")
		if err != nil {
			t.Fatal(err)
		}
		key := f.key(user.Owner, up.ID)
		if err := f.put(key, []byte("abandoned"), putOpts(d)); err != nil {
			t.Fatal(err)
		}
		at, err := f.reclaimRun("u1", up.ID, app.StagePending)
		if err != nil || !at.Equal(t0.Add(pendingTTL+testPolicy.UploadGrace)) {
			t.Fatalf("early run = %v, %v; want retry at ExpiresAt+UploadGrace", at, err)
		}
		f.clock.advance(pendingTTL + testPolicy.UploadGrace)
		if at, err := f.reclaimRun("u1", up.ID, app.StagePending); err != nil || !at.IsZero() {
			t.Fatalf("due run = %v, %v", at, err)
		}
		if _, _, ok := f.object(user.Owner, up.ID); ok || f.has(key) {
			t.Fatal("row or blob survived reclaim")
		}
		if _, err := f.commit(user, up.ID, ""); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("commit after reclaim = %v, want ErrNotFound", err)
		}
		if at, err := f.reclaimRun("u1", up.ID, app.StagePending); err != nil || !at.IsZero() {
			t.Fatalf("rerun = %v, %v; want done", at, err)
		}
	})
}

// A crash after the Expired CAS or after the blob delete is finished by
// the next run.
func TestReclaimIsReentrant(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		up, err := f.begin(user, domain.UseAttachment, declOf("x"), "")
		if err != nil {
			t.Fatal(err)
		}
		f.clock.advance(pendingTTL)
		base := f.ctx
		f.ctx = f.fault.At(base, 2, errors.New("drop lost"), false, nil)
		if _, err := f.reclaimRun("u1", up.ID, app.StagePending); err == nil {
			t.Fatal("injected failure not returned")
		}
		f.ctx = base
		if obj, ver, _ := f.object(user.Owner, up.ID); obj.State() != domain.Expired || ver != 2 {
			t.Fatalf("after crash: %+v v%d", obj.Snapshot(), ver)
		}
		if _, err := f.commit(user, up.ID, ""); err == nil {
			t.Fatal("commit of an expired object succeeded")
		}
		if _, err := f.reclaimRun("u1", up.ID, app.StagePending); err != nil {
			t.Fatal(err)
		}
		if _, _, ok := f.object(user.Owner, up.ID); ok {
			t.Fatal("row survived")
		}
	})
}

func TestReclaimKeepsLiveAndWaitsForReleased(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		att, err := f.attach(user, "k", "keep")
		if err != nil {
			t.Fatal(err)
		}
		v1 := f.mustWrite(user, "a", "v1", "")
		f.mustWrite(user, "a", "v2", v1.Token)
		old := v1.ObjectID
		f.clock.advance(pendingTTL + testPolicy.UploadGrace)

		tests := []struct {
			name  string
			id    domain.ObjectID
			stage app.Stage
			gone  bool
		}{
			{"committed attachment kept", att, app.StagePending, false},
			{"released left to its released item", old, app.StagePending, false},
			{"released item deletes", old, app.StageReleased, true},
		}
		for _, tt := range tests {
			key := f.key(user.Owner, tt.id)
			if _, err := f.reclaimRun("u1", tt.id, tt.stage); err != nil {
				t.Fatalf("%s: %v", tt.name, err)
			}
			_, _, ok := f.object(user.Owner, tt.id)
			if ok == tt.gone || f.has(key) == tt.gone {
				t.Errorf("%s: row present %v, want gone=%v", tt.name, ok, tt.gone)
			}
		}
	})
}

func TestReclaimOtherOwnerIsNoop(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		v := f.mustWrite(user, "a", "x", "")
		if at, err := f.reclaimRun("u2", v.ObjectID, app.StageReleased); err != nil || !at.IsZero() {
			t.Fatalf("= %v, %v", at, err)
		}
		if _, _, ok := f.object(user.Owner, v.ObjectID); !ok {
			t.Fatal("other owner's reclaim deleted the row")
		}
	})
}

func TestReclaimSharedUseEntryDraftExpiry(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		k := f.keys(false)
		v1 := f.mustWrite(user, "docs/shared.txt", "v1", "")
		if err := f.db.InTx(f.ctx, func(txCtx context.Context, tx store.Tx) error {
			return k.ShareFileIDs(txCtx, tx, user.Owner, []app.FileShareTarget{{FileID: v1.FileID, ObjectID: v1.ObjectID}})
		}); err != nil {
			t.Fatal(err)
		}
		// Replace the entry while a queued turn is never delivered (abandoned).
		f.mustWrite(user, "docs/shared.txt", "v2", v1.Token)
		if obj, _, ok := f.object(user.Owner, v1.ObjectID); !ok || !obj.Live() {
			t.Fatalf("shared v1 before DraftOrphanTTL = %+v (ok=%v), want Live", obj.Snapshot(), ok)
		}

		// Before DraftOrphanTTL, StageDraft keeps v1 live and returns a retry time.
		retryAt, err := f.reclaimRun(string(user.Owner), v1.ObjectID, app.StageDraft)
		if err != nil || retryAt.IsZero() {
			t.Fatalf("early StageDraft = (%v, %v), want non-zero retryAt", retryAt, err)
		}
		if obj, _, ok := f.object(user.Owner, v1.ObjectID); !ok || !obj.Live() {
			t.Fatalf("shared v1 after early StageDraft = %+v (ok=%v), want Live", obj.Snapshot(), ok)
		}

		// Past DraftOrphanTTL with zero entries and zero refs, StageDraft releases v1
		// and schedules StageReleased, which then removes both blob and row.
		f.clock.advance(app.DraftOrphanTTL)
		if at, err := f.reclaimRun(string(user.Owner), v1.ObjectID, app.StageDraft); err != nil || !at.IsZero() {
			t.Fatalf("due StageDraft = (%v, %v), want zero retry", at, err)
		}
		if obj, _, ok := f.object(user.Owner, v1.ObjectID); !ok || obj.State() != domain.Released {
			t.Fatalf("shared v1 after due StageDraft = %+v (ok=%v), want Released", obj.Snapshot(), ok)
		}
		if _, ok := f.reclaim(v1.ObjectID, app.StageReleased); !ok {
			t.Fatal("expected StageReleased scheduled after StageDraft release")
		}
		key := f.key(user.Owner, v1.ObjectID)
		if at, err := f.reclaimRun(string(user.Owner), v1.ObjectID, app.StageReleased); err != nil || !at.IsZero() {
			t.Fatalf("StageReleased = (%v, %v)", at, err)
		}
		if _, _, ok := f.object(user.Owner, v1.ObjectID); ok || f.has(key) {
			t.Fatal("abandoned shared UseEntry row or blob survived StageReleased")
		}
	})
}
