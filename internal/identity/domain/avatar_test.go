package domain

import (
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
)

func TestSetAvatar(t *testing.T) {
	cases := []struct {
		name string
		ref  SubjectRef
		key  FileKey
		err  error
	}{
		{"profile key", singleRef, ".profile/a1.png", nil},
		{"outside prefix", singleRef, "docs/a.png", ErrAvatarNotOwned},
		{"bare prefix", singleRef, ".profile/", ErrAvatarNotOwned},
		{"parent escape", singleRef, ".profile/../secret", ErrAvatarNotOwned},
		{"absolute", singleRef, "/.profile/a.png", ErrAvatarNotOwned},
		{"unclean", singleRef, ".profile//a.png", ErrAvatarNotOwned},
		{"backslash", singleRef, `.profile/a\b.png`, ErrAvatarNotOwned},
		{"control char", singleRef, ".profile/a\nb.png", ErrAvatarNotOwned},
		{"oidc account", oidcRef, ".profile/a1.png", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			acc, _, _ := Register(c.ref, "o1", "")
			ev, ok, err := acc.SetAvatar(c.key)
			if !errors.Is(err, c.err) || (c.err == nil) != (err == nil) {
				t.Fatalf("err = %v, want %v", err, c.err)
			}
			if err != nil {
				if acc.Avatar().Kind != AvatarNone {
					t.Fatalf("failed command mutated avatar: %+v", acc.Avatar())
				}
				return
			}
			want := AvatarRef{Kind: AvatarFile, Key: c.key}
			if !ok || acc.Avatar() != want || ev.Avatar != want {
				t.Fatalf("ok=%v avatar=%+v event=%+v", ok, acc.Avatar(), ev)
			}
		})
	}
}

func TestClearAvatar(t *testing.T) {
	acc, _, _ := Register(oidcRef, "o1", "")
	if _, ok := acc.ClearAvatar(); ok {
		t.Fatal("clear empty reported a change")
	}
	acc.SetAvatar(".profile/a.png")
	if _, ok := acc.ClearAvatar(); !ok || acc.Avatar().Kind != AvatarNone {
		t.Fatalf("clear set: ok=%v avatar=%+v", ok, acc.Avatar())
	}
}

func TestCheckAvatar(t *testing.T) {
	cases := []struct {
		name string
		ct   string
		size int64
		ok   bool
	}{
		{"png", "image/png", 100, true},
		{"jpeg at limit", "image/jpeg", 5 << 20, true},
		{"webp", "image/webp", 1, true},
		{"gif", "image/gif", 100, true},
		{"over limit", "image/png", 5<<20 + 1, false},
		{"empty", "image/png", 0, false},
		{"svg", "image/svg+xml", 100, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := CheckAvatar(c.ct, c.size, DefaultAvatarPolicy)
			if (err == nil) != c.ok || (err != nil && !errors.Is(err, ErrAvatarRejected)) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestRestoreRoundTrip(t *testing.T) {
	acc, _, _ := Register(oidcRef, "o1", "Ann")
	if got := RestoreAccount(acc.Snapshot()); got != acc {
		t.Fatalf("restore = %+v, want %+v", got.Snapshot(), acc.Snapshot())
	}
}

func TestAvatarBlobKey(t *testing.T) {
	cases := []struct {
		name  string
		owner kernel.OwnerID
		key   FileKey
		want  string
		ok    bool
	}{
		{"valid generated", "own-1", ".profile/avatar-0123456789abcdef01234567", "u/own-1/.profile/avatar-0123456789abcdef01234567", true},
		{"valid legacy short", "o1", ".profile/a", "u/o1/.profile/a", true},
		{"empty owner", "", ".profile/a", "", false},
		{"dot owner", ".", ".profile/a", "", false},
		{"dotdot owner", "..", ".profile/a", "", false},
		{"slash in owner", "o1/o2", ".profile/a", "", false},
		{"backslash in owner", `o1\o2`, ".profile/a", "", false},
		{"control in owner", "o1\x00", ".profile/a", "", false},
		{"outside prefix", "o1", "other/a", "", false},
		{"parent escape", "o1", ".profile/../secret", "", false},
		{"backslash in key", "o1", `.profile/a\b`, "", false},
		{"control in key", "o1", ".profile/a\nb", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := AvatarBlobKey(tc.owner, tc.key)
			if tc.ok {
				if err != nil || got != tc.want {
					t.Fatalf("AvatarBlobKey(%q, %q) = (%q, %v), want (%q, nil)", tc.owner, tc.key, got, err, tc.want)
				}
				return
			}
			if !errors.Is(err, ErrAvatarNotOwned) {
				t.Fatalf("AvatarBlobKey(%q, %q) = (%q, %v), want ErrAvatarNotOwned", tc.owner, tc.key, got, err)
			}
		})
	}
}
