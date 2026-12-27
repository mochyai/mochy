package app_test

import (
	"errors"
	"io"
	"sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/store"
)

func TestCreateAttachmentIdempotent(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		id, err := f.attach(user, "w:1:0", "png")
		if err != nil {
			t.Fatal(err)
		}
		obj, _, ok := f.object(user.Owner, id)
		if !ok || obj.State() != domain.Committed {
			t.Fatalf("row %+v, %v", obj.Snapshot(), ok)
		}
		if byIdem, _, ok := f.objectByIdem(user.Owner, "w:1:0"); !ok || byIdem.ID() != id {
			t.Fatalf("object by idem key = %s, %v; want %s", byIdem.ID(), ok, id)
		}
		again, err := f.attach(user, "w:1:0", "png")
		if err != nil || again != id {
			t.Fatalf("retry = %s, %v; want %s", again, err, id)
		}
		if _, err := f.attach(user, "w:1:0", "other"); !errors.Is(err, domain.ErrContentMismatch) {
			t.Fatalf("same key other content = %v, want ErrContentMismatch", err)
		}
		if theirs, err := f.attach(other, "w:1:0", "png"); err != nil || theirs == id {
			t.Fatalf("other owner's key = %s, %v; want a separate object", theirs, err)
		}
		if _, err := f.attach(user, "", "png"); !errors.Is(err, domain.ErrInvalidDeclaration) {
			t.Fatalf("empty key = %v", err)
		}
	})
}

// A run that died after the blob write resumes from the pending row: Put
// returns ErrExists, Stat checks the content, and the commit lands.
func TestCreateAttachmentResumesPending(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		base := f.ctx
		f.ctx = f.fault.At(base, 2, errors.New("commit lost"), false, nil)
		if _, err := f.attach(user, "k", "png"); err == nil {
			t.Fatal("injected failure not returned")
		}
		f.ctx = base
		id, err := f.attach(user, "k", "png")
		if err != nil {
			t.Fatal(err)
		}
		obj, _, ok := f.object(user.Owner, id)
		if !ok || obj.State() != domain.Committed || len(f.pendingReclaimIDs()) != 1 {
			t.Fatalf("row %+v, %v; %d pending reclaims", obj.Snapshot(), ok, len(f.pendingReclaimIDs()))
		}
	})
}

func TestAttachEntryCopies(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		v := f.mustWrite(user, "docs/pic", "pixels", "")
		id, err := app.NewAttachEntry(f.db, f.bind, f.blobs, f.clock, f.cfg).Do(f.ctx, user, path(t, "docs/pic"))
		if err != nil {
			t.Fatal(err)
		}
		if id == domain.ObjectID(v.Token) {
			t.Fatal("attachment shares the entry object")
		}
		f.mustWrite(user, "docs/pic", "replaced", v.Token)
		rc, _, err := f.blobs.Get(f.ctx, f.key(user.Owner, id), blob.Whole)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(rc)
		rc.Close()
		if string(got) != "pixels" {
			t.Fatalf("attachment content %q after the entry changed", got)
		}
		if _, err := app.NewAttachEntry(f.db, f.bind, f.blobs, f.clock, f.cfg).Do(f.ctx, other, path(t, "docs/pic")); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("attach by other owner = %v, want ErrNotFound", err)
		}
	})
}

func TestCheckAttachments(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		a1, _ := f.attach(user, "a1", "one")
		a2, _ := f.attach(user, "a2", "two")
		theirs, _ := f.attach(other, "x", "x")
		pending, err := f.begin(user, domain.UseAttachment, declOf("p"), "")
		if err != nil {
			t.Fatal(err)
		}
		entry := f.mustWrite(user, "e", "e", "")
		check := app.NewCheckAttachments(f.db, f.bind)
		tests := []struct {
			name string
			ids  []domain.ObjectID
			want error
		}{
			{"committed", []domain.ObjectID{a2, a1}, nil},
			{"empty", nil, nil},
			{"other owner", []domain.ObjectID{a1, theirs}, domain.ErrNotFound},
			{"unknown", []domain.ObjectID{"NOPE"}, domain.ErrNotFound},
			{"pending", []domain.ObjectID{pending.ID}, domain.ErrObjectNotReady},
			{"entry object", []domain.ObjectID{entry.ObjectID}, domain.ErrObjectMisbound},
		}
		for _, tt := range tests {
			got, err := check.Do(f.ctx, user.Owner, tt.ids)
			if !errors.Is(err, tt.want) {
				t.Errorf("%s: err = %v, want %v", tt.name, err, tt.want)
				continue
			}
			for i := range got {
				if got[i].ID != tt.ids[i] {
					t.Errorf("%s: order %v", tt.name, got)
				}
			}
		}
	})
}

type conflictPendingStore struct {
	app.Store
	remaining *atomic.Int32
}

func (s conflictPendingStore) Apply(ch app.Changes) error {
	if len(ch.Objects) == 1 && ch.Objects[0].Expected == 0 && s.remaining.Add(-1) >= 0 {
		return domain.ErrVersionConflict
	}
	return s.Store.Apply(ch)
}

func TestAttachmentRetriesRepeatedVersionConflicts(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		var conflicts atomic.Int32
		conflicts.Store(6)
		bind := app.Binder{
			Rows: func(s store.Snapshot) app.Store {
				return conflictPendingStore{Store: f.bind.Rows(s), remaining: &conflicts}
			},
			Work: f.work,
		}
		id, err := app.NewCreateAttachment(f.db, bind, f.blobs, f.clock, f.cfg).Do(f.ctx, user, "retry:create", []byte("png"), "image/png")
		if err != nil {
			t.Fatalf("CreateAttachment after 6 conflicts: %v", err)
		}
		if obj, _, ok := f.object(user.Owner, id); !ok || obj.State() != domain.Committed {
			t.Fatalf("committed object = %+v, %v", obj.Snapshot(), ok)
		}

		f.mustWrite(user, "docs/src", "pixels", "")
		conflicts.Store(6)
		aid, err := app.NewAttachEntry(f.db, bind, f.blobs, f.clock, f.cfg).Do(f.ctx, user, path(t, "docs/src"))
		if err != nil {
			t.Fatalf("AttachEntry after 6 conflicts: %v", err)
		}
		if obj, _, ok := f.object(user.Owner, aid); !ok || obj.State() != domain.Committed {
			t.Fatalf("attached entry object = %+v, %v", obj.Snapshot(), ok)
		}

		// Exhausting the bounded retry budget returns ErrVersionConflict.
		conflicts.Store(32)
		if _, err := app.NewCreateAttachment(f.db, bind, f.blobs, f.clock, f.cfg).Do(f.ctx, user, "retry:exhausted", []byte("png2"), "image/png"); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("CreateAttachment past retry budget = %v, want ErrVersionConflict", err)
		}
		conflicts.Store(32)
		if _, err := app.NewAttachEntry(f.db, bind, f.blobs, f.clock, f.cfg).Do(f.ctx, user, path(t, "docs/src")); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("AttachEntry past retry budget = %v, want ErrVersionConflict", err)
		}
	})
}
