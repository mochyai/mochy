package data_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity/app"
	identitydata "github.com/mochyai/mochy/internal/identity/data"
	"github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest"
)

func testAccountRoundTrip(t *testing.T, db store.DB) {
	ctx := context.Background()
	repo := identitydata.NewAccounts(db)
	for _, c := range []struct {
		name, issuer, display string
		avatar                domain.FileKey
	}{
		{"single without avatar", "single", "Ann", ""},
		{"oidc with avatar", "https://idp.example", "Bob", ".profile/b"},
	} {
		t.Run(c.name, func(t *testing.T) {
			acc := newAccount(t, c.issuer, c.display)
			if c.avatar != "" {
				_, _, err := acc.SetAvatar(c.avatar)
				must(t, "avatar", err)
			}
			ev := domain.AccountRegistered{Owner: acc.Owner(), Ref: acc.Ref(), Kind: acc.Ref().Issuer.Kind()}
			must(t, "create", repo.Create(ctx, acc, ev))
			got, ver, err := repo.GetBySubject(ctx, acc.Ref())
			must(t, "get by subject", err)
			if got.Snapshot() != acc.Snapshot() || ver != 1 {
				t.Fatalf("GetBySubject = %+v v%d; want %+v v1", got.Snapshot(), ver, acc.Snapshot())
			}
			got, ver, err = repo.GetByOwner(ctx, acc.Owner())
			must(t, "get by owner", err)
			if got.Snapshot() != acc.Snapshot() || ver != 1 {
				t.Fatalf("GetByOwner = %+v v%d; want %+v v1", got.Snapshot(), ver, acc.Snapshot())
			}
		})
	}
	missing := newAccount(t, "single", "")
	if _, _, err := repo.GetBySubject(ctx, missing.Ref()); !errors.Is(err, app.ErrNotFound) {
		t.Fatalf("GetBySubject missing: err = %v; want ErrNotFound", err)
	}
	if _, _, err := repo.GetByOwner(ctx, missing.Owner()); !errors.Is(err, app.ErrNotFound) {
		t.Fatalf("GetByOwner missing: err = %v; want ErrNotFound", err)
	}
}

func testAccountCreateConflict(t *testing.T, db store.DB) {
	ctx := context.Background()
	repo := identitydata.NewAccounts(db)
	first := newAccount(t, "single", "first")
	must(t, "create", repo.Create(ctx, first, domain.AccountRegistered{}))
	other := newAccount(t, "single", "second")
	again, _, err := domain.Register(first.Ref(), other.Owner(), "second")
	must(t, "register", err)
	if err := repo.Create(ctx, again, domain.AccountRegistered{}); !errors.Is(err, domain.ErrSubjectConflict) {
		t.Fatalf("second Create: err = %v; want ErrSubjectConflict", err)
	}
	got, _, err := repo.GetBySubject(ctx, first.Ref())
	must(t, "get", err)
	if got.Owner() != first.Owner() {
		t.Fatalf("owner = %s; want the first registration's %s", got.Owner(), first.Owner())
	}
}

func testAccountSaveCAS(t *testing.T, db store.DB) {
	ctx := context.Background()
	repo := identitydata.NewAccounts(db)
	acc := newAccount(t, "single", "old")
	must(t, "create", repo.Create(ctx, acc, domain.AccountRegistered{}))
	ev, _, err := acc.SetDisplayName("new")
	must(t, "set name", err)
	must(t, "save v1", repo.Save(ctx, acc, 1, ev))
	if err := repo.Save(ctx, acc, 1, ev); !errors.Is(err, app.ErrVersionConflict) {
		t.Fatalf("stale Save: err = %v; want ErrVersionConflict", err)
	}
	got, ver, err := repo.GetBySubject(ctx, acc.Ref())
	must(t, "get", err)
	if got.DisplayName() != "new" || ver != 2 {
		t.Fatalf("after save: name %q v%d; want \"new\" v2", got.DisplayName(), ver)
	}
	zone, err := domain.ParseTimeZone("Australia/Lord_Howe")
	must(t, "zone", err)
	ev, _ = got.SetTimeZone(zone)
	must(t, "save the zone", repo.Save(ctx, got, 2, ev))
	if err := repo.Save(ctx, got, 2, ev); !errors.Is(err, app.ErrVersionConflict) {
		t.Fatalf("stale zone Save: err = %v; want ErrVersionConflict", err)
	}
	got, ver, err = repo.GetByOwner(ctx, acc.Owner())
	must(t, "get", err)
	if got.TimeZone() != zone || got.DisplayName() != "new" || ver != 3 {
		t.Fatalf("after the zone: %+v v%d", got.Snapshot(), ver)
	}
	errHook := errors.New("after hook failed")
	nextZone, err := domain.ParseTimeZone("UTC")
	must(t, "next zone", err)
	ev, _ = got.SetTimeZone(nextZone)
	if err := repo.SaveTimeZone(ctx, got, ver, ev, func(context.Context, store.Tx) error { return errHook }); !errors.Is(err, errHook) {
		t.Fatalf("Save with failing after hook: err = %v; want %v", err, errHook)
	}
	got, verAfter, err := repo.GetByOwner(ctx, acc.Owner())
	must(t, "get after rollback", err)
	if got.TimeZone() != zone || verAfter != ver {
		t.Fatalf("after rollback: zone %q v%d; want %q v%d", got.TimeZone(), verAfter, zone, ver)
	}
}

// testAccountSaveHint: a stale CAS Save publishes no pref hint, while a
// committed profile Save publishes kernel.PrefTopic with the owner and
// identity topic in the same Tx.
func testAccountSaveHint(t *testing.T, db store.DB) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	repo := identitydata.NewAccounts(db)
	acc := newAccount(t, "https://idp.example", "a")
	must(t, "create", repo.Create(ctx, acc, domain.AccountRegistered{}))
	hints := storetest.Subscribe(t, ctx, db, kernel.PrefTopic)

	if err := repo.Save(ctx, acc, 7, domain.ProfileChanged{}); !errors.Is(err, app.ErrVersionConflict) {
		t.Fatalf("stale Save: err = %v; want ErrVersionConflict", err)
	}
	for _, h := range storetest.AwaitMarker(t, db, hints, kernel.PrefTopic) {
		if h.Topic == kernel.PrefTopic {
			t.Fatalf("stale Save emitted unexpected pref hint: payload=%q", string(h.Payload))
		}
	}

	ev, _, err := acc.SetDisplayName("name 1")
	must(t, "set name", err)
	must(t, "save", repo.Save(ctx, acc, 1, ev))
	var matched bool
	for _, h := range storetest.AwaitMarker(t, db, hints, kernel.PrefTopic) {
		if h.Topic != kernel.PrefTopic {
			continue
		}
		ph, err := kernel.DecodePrefHint(h.Payload)
		if err != nil {
			continue
		}
		if ph.Owner == acc.Owner() {
			if ph.Topic != identitydata.HintTopic {
				t.Fatalf("pref hint topic %q; want %q", ph.Topic, identitydata.HintTopic)
			}
			matched = true
		}
	}
	if !matched {
		t.Fatal("no pref hint for the owner after a profile Save")
	}
}

// testAccountLegacyColumns: rows keep the columns the previous release
// reads filled as it needs them (authority "local", so a rolled-back
// release never overwrites the profile with IdP claims), and an IdP URL
// that release stored reads back as no avatar.
func testAccountLegacyColumns(t *testing.T, db store.DB) {
	ctx := context.Background()
	repo := identitydata.NewAccounts(db)
	acc := newAccount(t, "https://idp.example", "Ann")
	must(t, "create", repo.Create(ctx, acc, domain.AccountRegistered{}))
	legacy := func() (authority, url string) {
		t.Helper()
		must(t, "read legacy", db.Read(ctx, func(_ context.Context, rh store.Snapshot) error {
			return query.Of(rh).QueryRow(`SELECT authority, avatar_url FROM identity_accounts WHERE owner = ?`,
				acc.Owner()).Scan(&authority, &url)
		}))
		return
	}
	if a, u := legacy(); a != "local" || u != "" {
		t.Fatalf("created row authority %q avatar_url %q", a, u)
	}
	must(t, "previous release writes an IdP picture", db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`UPDATE identity_accounts SET authority = 'idp', avatar_kind = 'idp-url',
			avatar_url = 'https://idp.example/p.png', version = version + 1 WHERE owner = ?`, acc.Owner())
		return err
	}))
	got, ver, err := repo.GetByOwner(ctx, acc.Owner())
	must(t, "get", err)
	if got.Avatar() != (domain.AvatarRef{}) || got.DisplayName() != "Ann" {
		t.Fatalf("row the previous release wrote reads %+v", got.Snapshot())
	}
	ev, _, err := got.SetAvatar(".profile/a")
	must(t, "avatar", err)
	must(t, "save", repo.Save(ctx, got, ver, ev))
	if a, u := legacy(); a != "local" || u != "" {
		t.Fatalf("saved row authority %q avatar_url %q", a, u)
	}
}
