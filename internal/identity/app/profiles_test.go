package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

type profileEnv struct {
	u        *Profiles
	accounts *fakeAccounts
	files    *fakeFiles
	logs     *bytes.Buffer
	p        kernel.Principal
	ref      domain.SubjectRef
}

func newProfileEnv(t *testing.T, ref domain.SubjectRef, name string) profileEnv {
	t.Helper()
	e := profileEnv{accounts: newFakeAccounts(), files: newFakeFiles(), logs: &bytes.Buffer{}, ref: ref}
	e.u = NewProfiles(e.accounts, e.files, slog.New(slog.NewTextHandler(e.logs, nil)))
	acc, ev, err := domain.Register(ref, "o1", name)
	if err != nil {
		t.Fatal(err)
	}
	e.accounts.Create(context.Background(), acc, ev)
	e.p = kernel.Principal{Owner: "o1", Subject: ref.Subject}
	return e
}

var (
	localRef  = domain.SubjectRef{Issuer: domain.SingleIssuer, Subject: "local"}
	remoteRef = domain.SubjectRef{Issuer: idp, Subject: "u1"}
)

var png = []byte("\x89PNG\r\n\x1a\nimage")

func (e profileEnv) avatar(t *testing.T) (string, string, error) {
	t.Helper()
	rc, ct, err := e.u.Avatar(context.Background(), e.ref)
	if err != nil {
		return "", "", err
	}
	defer rc.Close()
	b, _ := io.ReadAll(rc)
	return string(b), ct, nil
}

// Every account, OIDC or single-user, maintains its own name.
func TestUpdateDisplayName(t *testing.T) {
	for _, ref := range []domain.SubjectRef{localRef, remoteRef} {
		e := newProfileEnv(t, ref, "Ann")
		if err := e.u.UpdateDisplayName(context.Background(), e.p, " Bob "); err != nil {
			t.Fatal(err)
		}
		if got := e.accounts.get(ref).acc.DisplayName(); got != "Bob" {
			t.Fatalf("%s: name %q", ref.Issuer, got)
		}
		if err := e.u.UpdateDisplayName(context.Background(), e.p, " "); !errors.Is(err, domain.ErrInvalidDisplayName) {
			t.Fatalf("blank name: %v", err)
		}
	}
}

// An OIDC account's avatar is a file in its own space; a new upload
// replaces the old file, which is then deleted, and Avatar reads it back.
func TestSetAvatarReplacesAndReads(t *testing.T) {
	e := newProfileEnv(t, remoteRef, "")
	if _, _, err := e.avatar(t); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no avatar yet: %v", err)
	}
	ctx := context.Background()
	if err := e.u.SetAvatar(ctx, e.p, "image/png", png); err != nil {
		t.Fatal(err)
	}
	first := e.accounts.get(remoteRef).acc.Avatar().Key
	if body, ct, err := e.avatar(t); err != nil || body != string(png) || ct != "image/png" {
		t.Fatalf("avatar = %q %q %v", body, ct, err)
	}
	if err := e.u.SetAvatar(ctx, e.p, "image/gif", []byte("GIF89a")); err != nil {
		t.Fatal(err)
	}
	if e.files.has(first) || e.files.count() != 1 {
		t.Fatalf("old file %s kept; %d files", first, e.files.count())
	}
	if body, ct, _ := e.avatar(t); body != "GIF89a" || ct != "image/gif" {
		t.Fatalf("after replace: %q %q", body, ct)
	}
}

func TestSetAvatarRefusedAndFailures(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		ct   string
		data []byte
	}{"svg": {"image/svg+xml", []byte("<svg/>")}, "empty": {"image/png", nil},
		"too large": {"image/png", make([]byte, 5<<20+1)}} {
		e := newProfileEnv(t, remoteRef, "")
		if err := e.u.SetAvatar(ctx, e.p, c.ct, c.data); !errors.Is(err, domain.ErrAvatarRejected) || e.files.count() != 0 {
			t.Fatalf("%s: err %v, %d files", name, err, e.files.count())
		}
	}
	e := newProfileEnv(t, remoteRef, "")
	e.accounts.saveErr = errDown
	if err := e.u.SetAvatar(ctx, e.p, "image/png", png); !errors.Is(err, errDown) || e.files.count() != 0 {
		t.Fatalf("failed save: err %v, %d files left", err, e.files.count())
	}
	e = newProfileEnv(t, remoteRef, "")
	e.files.putErr = errDown
	if err := e.u.SetAvatar(ctx, e.p, "image/png", png); !errors.Is(err, errDown) {
		t.Fatalf("failed put: %v", err)
	}
	if got := e.accounts.get(remoteRef).acc.Avatar(); got.Kind != domain.AvatarNone {
		t.Fatalf("failed put left avatar %+v", got)
	}
}

func TestClearAvatar(t *testing.T) {
	ctx := context.Background()
	e := newProfileEnv(t, remoteRef, "")
	if err := e.u.ClearAvatar(ctx, e.p); err != nil || len(e.accounts.saves) != 0 {
		t.Fatalf("clear without avatar: %v, %d saves", err, len(e.accounts.saves))
	}
	e.u.SetAvatar(ctx, e.p, "image/png", png)
	key := e.accounts.get(remoteRef).acc.Avatar().Key
	if err := e.u.ClearAvatar(ctx, e.p); err != nil {
		t.Fatal(err)
	}
	if e.files.has(key) {
		t.Fatal("cleared avatar's file kept")
	}
	if _, _, err := e.avatar(t); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after clear: %v", err)
	}
	e.u.SetAvatar(ctx, e.p, "image/png", png)
	e.files.delErr = errDown
	if err := e.u.ClearAvatar(ctx, e.p); err != nil || !bytes.Contains(e.logs.Bytes(), []byte("delete avatar file")) {
		t.Fatalf("a failed file delete only logs: %v %s", err, e.logs)
	}
}

func TestAvatarUnknownSubject(t *testing.T) {
	e := newProfileEnv(t, remoteRef, "")
	if _, _, err := e.u.Avatar(context.Background(), domain.SubjectRef{Issuer: idp, Subject: "nobody"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown subject: %v", err)
	}
}

func TestSetAvatarCommitUnknownKeepsNewBlob(t *testing.T) {
	ctx := context.Background()
	e := newProfileEnv(t, remoteRef, "")
	e.accounts.saveErr = store.ErrCommitUnknown
	if err := e.u.SetAvatar(ctx, e.p, "image/png", png); !errors.Is(err, store.ErrCommitUnknown) {
		t.Fatalf("SetAvatar err = %v, want ErrCommitUnknown", err)
	}
	if e.files.count() != 1 {
		t.Fatalf("commit-unknown save deleted new blob: files=%d, want 1", e.files.count())
	}
}

func TestFillSniffsPictureBytesAndRespectsCommitUnknown(t *testing.T) {
	ctx := context.Background()
	e := newProfileEnv(t, remoteRef, "")
	acc, ver, err := e.accounts.GetByOwner(ctx, e.p.Owner)
	if err != nil {
		t.Fatal(err)
	}
	// Disguised HTML claiming image/png must be ignored.
	e.u.fill(ctx, acc, ver, identity.ProfileClaims{
		Picture: &identity.Picture{ContentType: "image/png", Data: []byte("<!doctype html><script>x</script>")},
	})
	if e.files.count() != 0 {
		t.Fatalf("disguised HTML stored as avatar: files=%d", e.files.count())
	}
	// Valid PNG with wrong declared type is sniffed and stored as image/png.
	e.accounts.saveErr = store.ErrCommitUnknown
	e.u.fill(ctx, acc, ver, identity.ProfileClaims{
		Picture: &identity.Picture{ContentType: "application/octet-stream", Data: png},
	})
	if e.files.count() != 1 {
		t.Fatalf("commit-unknown fill deleted new blob: files=%d, want 1", e.files.count())
	}
	e.files.mu.Lock()
	defer e.files.mu.Unlock()
	for k, obj := range e.files.objects {
		if obj.contentType != "image/png" {
			t.Fatalf("stored blob %q contentType = %q, want sniffed image/png", k, obj.contentType)
		}
	}
}
