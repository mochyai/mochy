package app_test

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
)

func TestBeginUploadSignsAndSchedules(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		d := declOf("hello")
		up, err := f.begin(user, domain.UseEntry, d, "docs/a.txt")
		if err != nil {
			t.Fatal(err)
		}
		obj, ver, ok := f.object(user.Owner, up.ID)
		if !ok || obj.State() != domain.Pending || ver != 1 {
			t.Fatalf("pending row = %+v v%d, %v", obj.Snapshot(), ver, ok)
		}
		s := f.blobs.signs()[0]
		if s.Method != http.MethodPut || s.TTL != testPolicy.SignTTL || s.Size != d.Size ||
			s.SHA256 != [32]byte(d.Hash) || s.ContentType != d.MediaType {
			t.Fatalf("signed PUT opts %+v", s)
		}
		if !up.Signed.ExpiresAt.Equal(t0.Add(testPolicy.SignTTL)) || up.Signed.Headers.Get("Content-Type") != "text/plain" {
			t.Fatalf("signed %+v", up.Signed)
		}
		at, ok := f.reclaim(up.ID, app.StagePending)
		if !ok || !at.Equal(t0.Add(pendingTTL+testPolicy.UploadGrace)) {
			t.Fatalf("pending reclaim = %v, %v", at, ok)
		}
	})
}

func TestBeginUploadRejects(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		tests := []struct {
			name   string
			a      domain.Actor
			use    domain.Use
			d      domain.Declared
			target string
			want   error
		}{
			{"too large", user, domain.UseEntry, domain.Declared{Size: 33, Hash: declOf("x").Hash, MediaType: "a/b"}, "a", domain.ErrTooLarge},
			{"user on protected", user, domain.UseEntry, declOf("x"), ".memory/m", domain.ErrProtectedPrefix},
			{"no hash", user, domain.UseAttachment, domain.Declared{Size: 1, MediaType: "a/b"}, "", domain.ErrInvalidDeclaration},
			{"entry without target", user, domain.UseEntry, declOf("x"), "", domain.ErrInvalidDeclaration},
		}
		for _, tt := range tests {
			if _, err := f.begin(tt.a, tt.use, tt.d, tt.target); !errors.Is(err, tt.want) {
				t.Errorf("%s: err = %v, want %v", tt.name, err, tt.want)
			}
		}
		if f.applies != 0 {
			t.Fatalf("rejected begins wrote %d times", f.applies)
		}
	})
}

func TestSignedPutNeverOutlivesPending(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		lim, _ := domain.NewLimits(map[domain.Use]int64{domain.UseAttachment: 64, domain.UseEntry: 32}, 10*time.Minute)
		p := testPolicy
		p.SignTTL = 10 * time.Minute
		cfg, err := app.NewConfig(lim, domain.GrantTable{}, p)
		if err != nil {
			t.Fatal(err)
		}
		f.cfg = cfg
		up, err := f.begin(user, domain.UseAttachment, declOf("x"), "")
		if err != nil {
			t.Fatal(err)
		}
		obj, _, _ := f.object(user.Owner, up.ID)
		if up.Signed.ExpiresAt.After(obj.ExpiresAt()) {
			t.Fatalf("URL expires %v after pending %v", up.Signed.ExpiresAt, obj.ExpiresAt())
		}
	})
}

func TestCommitAttachmentUpload(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		d := declOf("image")
		up, err := f.begin(user, domain.UseAttachment, d, "")
		if err != nil {
			t.Fatal(err)
		}
		key := f.key(user.Owner, up.ID)
		if _, err := f.commit(user, up.ID, ""); !errors.Is(err, domain.ErrObjectNotReady) {
			t.Fatalf("commit before upload = %v, want ErrObjectNotReady", err)
		}
		if err := f.put(key, []byte("image"), putOpts(d)); err != nil {
			t.Fatal(err)
		}
		if _, err := f.commit(other, up.ID, ""); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("commit by other owner = %v, want ErrNotFound", err)
		}
		c, err := f.commit(user, up.ID, "")
		if err != nil || c.Object.ID != up.ID || c.Entry != nil || c.Object.Size != d.Size {
			t.Fatalf("commit = %+v, %v", c, err)
		}
		if again, err := f.commit(user, up.ID, ""); err != nil || again.Object != c.Object {
			t.Fatalf("retry = %+v, %v", again, err)
		}
		if obj, _, _ := f.object(user.Owner, up.ID); obj.State() != domain.Committed {
			t.Fatalf("state %s", obj.State())
		}
	})
}

func TestCommitAfterExpiry(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		d := declOf("late")
		up, err := f.begin(user, domain.UseAttachment, d, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := f.put(f.key(user.Owner, up.ID), []byte("late"), putOpts(d)); err != nil {
			t.Fatal(err)
		}
		f.clock.advance(pendingTTL)
		if _, err := f.commit(user, up.ID, ""); !errors.Is(err, domain.ErrObjectExpired) {
			t.Fatalf("commit at expiry = %v, want ErrObjectExpired", err)
		}
	})
}
