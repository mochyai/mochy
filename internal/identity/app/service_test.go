package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

const idp = "https://idp.example"

type env struct {
	svc      *Service
	accounts *fakeAccounts
	sessions *fakeSessions
	feed     *fakeFeed
	clock    *logicalclock.Clock
}

func newEnv(admins ...domain.SubjectRef) env {
	e := env{
		accounts: newFakeAccounts(),
		sessions: newFakeSessions(),
		feed:     newFakeFeed(),
		clock:    logicalclock.New(time.Unix(1_000_000, 0)),
	}
	e.svc = NewService(Config{
		Accounts: e.accounts,
		Sessions: e.sessions,
		Feed:     e.feed,
		Clock:    e.clock,
		Admins:   admins,
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return e
}

func oidcExt(sub, name string) identity.External {
	return identity.External{Issuer: idp, Subject: sub, Profile: identity.ProfileClaims{DisplayName: name, Email: sub + "@x"}}
}

func TestResolveAdmin(t *testing.T) {
	admin := domain.SubjectRef{Issuer: idp, Subject: "boss"}
	cases := []struct {
		name string
		ext  identity.External
		want bool
	}{
		{"allowlisted oidc subject", oidcExt("boss", ""), true},
		{"other oidc subject", oidcExt("worker", ""), false},
		{"same subject other issuer", identity.External{Issuer: "https://other.example", Subject: "boss"}, false},
		{"email is not matched", identity.External{Issuer: idp, Subject: "u9", Profile: identity.ProfileClaims{Email: "boss"}}, false},
		{"single user is admin", identity.External{Issuer: "single", Subject: "local"}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(admin)
			p, err := e.svc.Resolve(context.Background(), c.ext)
			if err != nil || p.Admin != c.want || p.Subject != c.ext.Subject || p.Owner == "" {
				t.Fatalf("principal %+v err %v, want admin %v", p, err, c.want)
			}
		})
	}
}

// Resolve registers a subject it has never seen under a new Owner, and
// after that only reads: a later External's name changes nothing stored,
// since the deployment maintains the profile.
func TestResolveOwnerStableAndReadOnly(t *testing.T) {
	e := newEnv()
	ctx := context.Background()
	a, err := e.svc.Resolve(ctx, oidcExt("u1", "Ann"))
	if err != nil || a.DisplayName != "Ann" {
		t.Fatalf("first resolve %+v err %v", a, err)
	}
	b, err := e.svc.Resolve(ctx, oidcExt("u1", "Annie"))
	if err != nil || b.Owner != a.Owner || b.DisplayName != "Ann" {
		t.Fatalf("second resolve %+v err %v, first %+v", b, err, a)
	}
	c, _ := e.svc.Resolve(ctx, oidcExt("u2", ""))
	if c.Owner == a.Owner || c.DisplayName != "u2" {
		t.Fatalf("distinct subject got %+v", c)
	}
	if row := e.accounts.get(domain.SubjectRef{Issuer: idp, Subject: "u1"}); row.ver != 1 || len(e.accounts.saves) != 0 {
		t.Fatalf("version %d saves %d; Resolve must not write a known account", row.ver, len(e.accounts.saves))
	}
}

func TestResolveConcurrentRegistration(t *testing.T) {
	e := newEnv()
	ref := domain.SubjectRef{Issuer: idp, Subject: "u1"}
	winner, _, _ := domain.Register(ref, "winner", "")
	e.accounts.raceCreate = &winner
	p, err := e.svc.Resolve(context.Background(), oidcExt("u1", ""))
	if err != nil || p.Owner != "winner" {
		t.Fatalf("principal %+v err %v, want the winner's owner", p, err)
	}
}

func TestResolveFailureClasses(t *testing.T) {
	cases := []struct {
		name  string
		ext   identity.External
		setup func(e env)
		want  error
		other error
	}{
		{"empty subject rejected", identity.External{Issuer: idp}, nil, identity.ErrRejected, identity.ErrUndetermined},
		{"empty issuer rejected", identity.External{Subject: "u"}, nil, identity.ErrRejected, identity.ErrUndetermined},
		{"store down undetermined", oidcExt("u1", ""), func(e env) { e.accounts.fail = errDown }, identity.ErrUndetermined, identity.ErrRejected},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv()
			if c.setup != nil {
				c.setup(e)
			}
			p, err := e.svc.Resolve(context.Background(), c.ext)
			if !errors.Is(err, c.want) || errors.Is(err, c.other) || p.Owner != "" {
				t.Fatalf("principal %+v err %v, want only %v", p, err, c.want)
			}
		})
	}
}
