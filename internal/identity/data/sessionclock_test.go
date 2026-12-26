package data_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/app"
	identitydata "github.com/mochyai/mochy/internal/identity/data"
	"github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// A session row survives the prune of a later Create exactly while the
// domain rule says the session is live at that moment: the SQL and
// Session.Check agree at the idle and absolute boundaries, and a row
// whose times lie in the future (a clock that jumped) is never pruned.
func testSessionPruneMatchesLiveness(t *testing.T, db store.DB) {
	ctx := context.Background()
	repo := identitydata.NewSessions(db)
	us := time.Microsecond
	at := now.Add(1000 * 24 * time.Hour)
	began := at.Add(-60 * 24 * time.Hour) // inside the absolute window, for the idle rows
	for _, c := range []struct {
		name             string
		created, renewed time.Time
		live             bool
	}{
		{"idle ended exactly now", began, at.Add(-domain.SessionIdle), false},
		{"idle ends a microsecond later", began, at.Add(-domain.SessionIdle + us), true},
		{"absolute ended exactly now", at.Add(-domain.SessionMax), at.Add(-time.Hour), false},
		{"absolute ends a microsecond later", at.Add(-domain.SessionMax + us), at.Add(-time.Hour), true},
		{"renewed in the future", began, at.Add(48 * time.Hour), true},
		{"created and renewed in the future", at.Add(24 * time.Hour), at.Add(48 * time.Hour), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			hash, s := newSession(t, c.created)
			s.Renewed = c.renewed
			must(t, "create the fixture", repo.Create(ctx, hash, s))
			trigger, ts := newSession(t, at)
			must(t, "create the session that prunes", repo.Create(ctx, trigger, ts))
			_, err := repo.Get(ctx, hash)
			kept := err == nil
			if err != nil && !errors.Is(err, app.ErrNotFound) {
				t.Fatalf("get: %v", err)
			}
			if kept != c.live {
				t.Fatalf("kept = %v; want %v", kept, c.live)
			}
			if rule := s.Check(at) == nil; rule != kept {
				t.Fatalf("the prune kept = %v but Session.Check says live = %v", kept, rule)
			}
		})
	}
}

// A renewal only ever moves renewed_at forward: a request stamped before
// the stored time (the clock stepped back, or a slower instance) leaves
// the row alone, and a time that is a whole renewal period ahead writes.
func testSessionRenewNeverMovesBack(t *testing.T, db store.DB) {
	ctx := context.Background()
	repo := identitydata.NewSessions(db)
	us := time.Microsecond
	hash, s := newSession(t, now)
	s.Renewed = now.Add(10 * 24 * time.Hour) // an earlier renewal stamped in the future
	must(t, "create", repo.Create(ctx, hash, s))
	for _, at := range []time.Time{
		now, now.Add(5 * 24 * time.Hour), s.Renewed.Add(-time.Hour),
		s.Renewed, s.Renewed.Add(domain.SessionRenewEvery - us),
	} {
		must(t, "renew", repo.Renew(ctx, hash, at))
		if got, _ := repo.Get(ctx, hash); !got.Renewed.Equal(s.Renewed) {
			t.Fatalf("a renewal at %v moved renewed_at to %v from %v", at, got.Renewed, s.Renewed)
		}
	}
	forward := s.Renewed.Add(domain.SessionRenewEvery)
	must(t, "renew a period later", repo.Renew(ctx, hash, forward))
	if got, _ := repo.Get(ctx, hash); !got.Renewed.Equal(forward) {
		t.Fatalf("renewed_at = %v after a renewal at %v", got.Renewed, forward)
	}
}

// Many requests carrying one session token at its absolute end are all
// refused and none renews it; a microsecond earlier they all pass.
func testSessionVerifyAtAbsoluteEnd(t *testing.T, db store.DB) {
	ctx := context.Background()
	repo := identitydata.NewSessions(db)
	clock := logicalclock.New(now)
	log := slog.New(slog.DiscardHandler)
	sessions := app.NewSessions(identitydata.NewAccounts(db), repo, app.NewProfiles(identitydata.NewAccounts(db), &memAvatars{}, log), clock, log)

	ref, err := domain.NewSubjectRef("https://idp.example", "sub-"+uniq())
	must(t, "ref", err)
	// seed stores a session in daily use until two days before its end.
	seeded := now.Add(domain.SessionMax - 48*time.Hour)
	seed := func() (token string, hash [32]byte) {
		token = uniq()
		hash = sha256.Sum256([]byte(token))
		s, err := domain.NewSession(ref, now)
		must(t, "session", err)
		s.Renewed = seeded
		must(t, "create", repo.Create(ctx, hash, s))
		return token, hash
	}
	verifyAll := func(token string, at time.Time) []error {
		clock.AdvanceTo(at)
		out := make([]error, 16)
		var wg sync.WaitGroup
		for i := range out {
			wg.Go(func() { _, out[i] = sessions.Verify(ctx, token) })
		}
		wg.Wait()
		return out
	}
	renewed := func(hash [32]byte) time.Time {
		got, err := repo.Get(ctx, hash)
		must(t, "get", err)
		return got.Renewed
	}
	refused := func(what string, errs []error) {
		t.Helper()
		for i, err := range errs {
			if !errors.Is(err, identity.ErrRejected) || errors.Is(err, identity.ErrUndetermined) {
				t.Fatalf("%s: verify %d: %v; want ErrRejected", what, i, err)
			}
		}
	}

	end := now.Add(domain.SessionMax)
	last := end.Add(-time.Microsecond)
	token, hash := seed()
	for i, err := range verifyAll(token, last) {
		if err != nil {
			t.Fatalf("verify %d a microsecond before the end: %v", i, err)
		}
	}
	if got := renewed(hash); !got.Equal(last) {
		t.Fatalf("renewed_at = %v; want the last request's time %v (every request ran at that instant)", got, last)
	}
	refused("at the end", verifyAll(token, end))

	// A refused request does not renew, even for a session that is due: one
	// never asked before its end keeps the renewal it had.
	fresh, freshHash := seed()
	refused("at the end, first ask", verifyAll(fresh, end))
	if got := renewed(freshHash); !got.Equal(seeded) {
		t.Fatalf("a refused request renewed the session to %v; want it left at %v", got, seeded)
	}
}
