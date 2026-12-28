package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type sessionEnv struct {
	s        *Sessions
	accounts *fakeAccounts
	store    *fakeSessions
	files    *fakeFiles
	clock    *logicalclock.Clock
	logs     *bytes.Buffer
}

func newSessionEnv() sessionEnv {
	e := sessionEnv{accounts: newFakeAccounts(), store: newFakeSessions(), files: newFakeFiles(),
		clock: logicalclock.New(time.Unix(1_000_000, 0)), logs: &bytes.Buffer{}}
	log := slog.New(slog.NewTextHandler(e.logs, nil))
	e.s = NewSessions(e.accounts, e.store, NewProfiles(e.accounts, e.files, log), e.clock, log)
	return e
}

func (e sessionEnv) advance(d time.Duration) { e.clock.AdvanceTo(e.clock.Now().Add(d)) }

func login(sub, name string) identity.External {
	return identity.External{Issuer: idp, Subject: sub,
		Profile: identity.ProfileClaims{DisplayName: name, Email: sub + "@x", EmailVerified: true}}
}

func (e sessionEnv) start(t *testing.T, ext identity.External) string {
	t.Helper()
	tok, exp, err := e.s.Start(context.Background(), ext)
	if err != nil || tok == "" || !exp.Equal(e.clock.Now().Add(domain.SessionMax)) {
		t.Fatalf("start = %q %v %v", tok, exp, err)
	}
	return tok
}

func expectClass(t *testing.T, what string, err, want error) {
	t.Helper()
	other := identity.ErrUndetermined
	if want == identity.ErrUndetermined {
		other = identity.ErrRejected
	}
	if !errors.Is(err, want) || errors.Is(err, other) {
		t.Fatalf("%s: err %v, want only %v", what, err, want)
	}
}

// Login: Start registers the subject, stores only the token's hash, and
// Verify answers the subject, the login's email and the session's id
// and expiry.
func TestSessionStartAndVerify(t *testing.T) {
	e := newSessionEnv()
	tok := e.start(t, login("u1", "Ann"))
	if _, ok := e.store.rows[sha256.Sum256([]byte(tok))]; !ok || len(e.store.rows) != 1 {
		t.Fatalf("stored rows %v; want one under the token's hash", e.store.rows)
	}
	if acc := e.accounts.get(domain.SubjectRef{Issuer: idp, Subject: "u1"}); acc.acc.DisplayName() != "Ann" {
		t.Fatalf("registered %+v", acc.acc.Snapshot())
	}
	ext, err := e.s.Verify(context.Background(), tok)
	if err != nil || ext.Issuer != idp || ext.Subject != "u1" || ext.Profile.Email != "u1@x" || !ext.Profile.EmailVerified ||
		ext.SessionID != SessionID(sha256.Sum256([]byte(tok))) || !ext.Expires.Equal(e.clock.Now().Add(domain.SessionIdle)) {
		t.Fatalf("verify = %+v, %v", ext, err)
	}
	expectClass(t, "unknown token", errOf(e.s.Verify(context.Background(), "nope")), identity.ErrRejected)
	expectClass(t, "no subject", errOf3(e.s.Start(context.Background(), identity.External{Issuer: idp})), identity.ErrRejected)
}

func errOf(_ identity.External, err error) error    { return err }
func errOf3(_ string, _ time.Time, err error) error { return err }

// Verify writes a renewal at most once a day and the renewal moves the idle
// end: after it, a session in use outlives the idle window that ends one
// left alone. (The expiry arithmetic belongs to the domain tests.)
func TestSessionRenewsOncePerDay(t *testing.T) {
	e := newSessionEnv()
	ctx := context.Background()
	t0 := e.clock.Now()
	used, idle := e.start(t, login("u1", "")), e.start(t, login("u2", ""))
	for range 3 {
		e.advance(time.Hour)
		if _, err := e.s.Verify(ctx, used); err != nil {
			t.Fatal(err)
		}
	}
	if e.store.renews != 0 {
		t.Fatalf("renewed %d times within a day; want none", e.store.renews)
	}
	e.advance(domain.SessionRenewEvery)
	for range 2 {
		if _, err := e.s.Verify(ctx, used); err != nil {
			t.Fatal(err)
		}
	}
	if e.store.renews != 1 {
		t.Fatalf("renewals %d after a day and two requests; want one", e.store.renews)
	}
	e.clock.AdvanceTo(t0.Add(domain.SessionIdle + time.Hour))
	if _, err := e.s.Verify(ctx, used); err != nil {
		t.Fatalf("the renewed session ended with the idle window of its start: %v", err)
	}
	renews := e.store.renews
	expectClass(t, "untouched past idle", errOf(e.s.Verify(ctx, idle)), identity.ErrRejected)
	// A refused request renews nothing: asked again, the session has not
	// come back to life.
	expectClass(t, "asked again", errOf(e.s.Verify(ctx, idle)), identity.ErrRejected)
	if e.store.renews != renews {
		t.Fatalf("renewals %d -> %d over refused requests; want none", renews, e.store.renews)
	}
}

// Verify refuses a session at its absolute end even when daily use keeps
// the idle window open.
func TestSessionAbsoluteExpiry(t *testing.T) {
	e := newSessionEnv()
	ctx := context.Background()
	tok := e.start(t, login("u1", ""))
	t0 := e.clock.Now()
	step := domain.SessionIdle - domain.SessionRenewEvery
	for d := step; d < domain.SessionMax; d += step {
		e.clock.AdvanceTo(t0.Add(d))
		if _, err := e.s.Verify(ctx, tok); err != nil {
			t.Fatalf("after %v: %v", d, err)
		}
	}
	e.clock.AdvanceTo(t0.Add(domain.SessionMax))
	expectClass(t, "at the absolute expiry", errOf(e.s.Verify(ctx, tok)), identity.ErrRejected)
}

// Logout, or an admin deleting the row: the next request is rejected,
// and only that session ends.
func TestSessionEnd(t *testing.T) {
	e := newSessionEnv()
	ctx := context.Background()
	a, b := e.start(t, login("u1", "")), e.start(t, login("u1", ""))
	if err := e.s.End(ctx, a); err != nil {
		t.Fatal(err)
	}
	expectClass(t, "ended session", errOf(e.s.Verify(ctx, a)), identity.ErrRejected)
	if _, err := e.s.Verify(ctx, b); err != nil {
		t.Fatalf("the user's other session: %v", err)
	}
	if err := e.s.End(ctx, a); err != nil {
		t.Fatalf("ending twice: %v", err)
	}
	if err := e.s.End(ctx, ""); err != nil || len(e.store.deleted) != 2 {
		t.Fatalf("empty token: %v, %d deletes", err, len(e.store.deleted))
	}
	e.store.mu.Lock()
	delete(e.store.rows, sha256.Sum256([]byte(b))) // an operator deleting the row
	e.store.mu.Unlock()
	expectClass(t, "deleted row", errOf(e.s.Verify(ctx, b)), identity.ErrRejected)
}

// Several tabs share one session: concurrent requests on a session due
// for renewal all pass, and the token never changes, so none is logged
// out by another.
func TestSessionConcurrentTabs(t *testing.T) {
	e := newSessionEnv()
	tok := e.start(t, login("u1", ""))
	e.advance(domain.SessionRenewEvery)
	var wg sync.WaitGroup
	errs := make(chan error, 50)
	for range 50 {
		wg.Go(func() {
			_, err := e.s.Verify(context.Background(), tok)
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("a concurrent tab was refused: %v", err)
		}
	}
	if e.store.renews != 1 {
		t.Fatalf("renewals %d; want one", e.store.renews)
	}
}

func TestSessionFailureClasses(t *testing.T) {
	ctx := context.Background()
	e := newSessionEnv()
	tok := e.start(t, login("u1", ""))
	e.store.fail = errDown
	expectClass(t, "store down on verify", errOf(e.s.Verify(ctx, tok)), identity.ErrUndetermined)
	expectClass(t, "store down on end", e.s.End(ctx, tok), identity.ErrUndetermined)
	expectClass(t, "store down on start", errOf3(e.s.Start(ctx, login("u2", ""))), identity.ErrUndetermined)
	e.store.fail = nil
	e.accounts.fail = errDown
	expectClass(t, "accounts down on start", errOf3(e.s.Start(ctx, login("u3", ""))), identity.ErrUndetermined)

	e = newSessionEnv()
	tok = e.start(t, login("u1", ""))
	e.advance(domain.SessionRenewEvery)
	e.store.renewErr = errDown
	if _, err := e.s.Verify(ctx, tok); err != nil || !bytes.Contains(e.logs.Bytes(), []byte("renew session")) {
		t.Fatalf("a failed renewal must only log: %v %s", err, e.logs)
	}
}

// The first login fills the name and the avatar; a later login changes
// neither, since the deployment maintains the profile from then on.
func TestSessionStartFillsOnlyEmptyFields(t *testing.T) {
	e := newSessionEnv()
	ref := domain.SubjectRef{Issuer: idp, Subject: "u1"}
	first := login("u1", "Ann")
	first.Profile.Picture = &identity.Picture{ContentType: "image/png", Data: png}
	e.start(t, first)
	acc := e.accounts.get(ref).acc
	if acc.DisplayName() != "Ann" || acc.Avatar().Kind != domain.AvatarFile || e.files.count() != 1 {
		t.Fatalf("after the first login %+v, %d files", acc.Snapshot(), e.files.count())
	}
	later := login("u1", "Annie")
	later.Profile.Picture = &identity.Picture{ContentType: "image/png", Data: []byte("\x89PNG\r\n\x1a\nother")}
	e.start(t, later)
	if got := e.accounts.get(ref).acc; got != acc || e.files.count() != 1 {
		t.Fatalf("a later login changed %+v to %+v", acc.Snapshot(), got.Snapshot())
	}
}

// An account imported (or registered by Resolve) without a name or
// avatar gets them at its first login; a refused picture or a failed
// save never fails the login.
func TestSessionStartFillEdges(t *testing.T) {
	ref := domain.SubjectRef{Issuer: idp, Subject: "u1"}
	e := newSessionEnv()
	imported, ev, _ := domain.Register(ref, "o1", "")
	e.accounts.Create(context.Background(), imported, ev)
	ext := login("u1", "Ann")
	ext.Profile.Picture = &identity.Picture{ContentType: "text/html", Data: []byte("<script>")}
	e.start(t, ext)
	if got := e.accounts.get(ref).acc; got.DisplayName() != "Ann" || got.Avatar().Kind != domain.AvatarNone || got.Owner() != "o1" {
		t.Fatalf("imported account after login %+v", got.Snapshot())
	}

	e = newSessionEnv()
	imported, ev, _ = domain.Register(ref, "o1", "")
	e.accounts.Create(context.Background(), imported, ev)
	e.accounts.saveErr = errDown
	ext.Profile.Picture = &identity.Picture{ContentType: "image/png", Data: png}
	e.start(t, ext)
	if e.files.count() != 0 || !bytes.Contains(e.logs.Bytes(), []byte("fill the profile")) {
		t.Fatalf("failed fill: %d files left, logs %s", e.files.count(), e.logs)
	}

	e = newSessionEnv()
	e.files.putErr = errDown
	e.start(t, ext)
	if got := e.accounts.get(ref).acc; got.DisplayName() != "Ann" {
		t.Fatalf("a failed avatar put must still fill the name: %+v", got.Snapshot())
	}
}

func TestSessionAliveReadOnlyAndNonRenewing(t *testing.T) {
	e := newSessionEnv()
	ctx := context.Background()
	tok := e.start(t, login("u1", "Ann"))
	sid := SessionID(sha256.Sum256([]byte(tok)))

	// Advance past SessionRenewEvery: SessionAlive must report alive WITHOUT renewing.
	e.advance(domain.SessionRenewEvery + time.Hour)
	alive, err := e.s.SessionAlive(ctx, sid)
	if err != nil || !alive {
		t.Fatalf("SessionAlive = %v, %v; want true, nil", alive, err)
	}
	if e.store.renews != 0 {
		t.Fatalf("SessionAlive triggered %d renewals, want 0", e.store.renews)
	}

	// Malformed or unknown session IDs report false cleanly.
	for _, bad := range []string{"", "not-hex", "abcd"} {
		if ok, err := e.s.SessionAlive(ctx, bad); err != nil || ok {
			t.Fatalf("SessionAlive(%q) = %v, %v; want false, nil", bad, ok, err)
		}
	}

	// Store failure surfaces as ErrUndetermined.
	e.store.fail = errDown
	if _, err := e.s.SessionAlive(ctx, sid); !errors.Is(err, identity.ErrUndetermined) {
		t.Fatalf("store down err = %v, want ErrUndetermined", err)
	}
	e.store.fail = nil

	// Revoked session reports false.
	if err := e.s.End(ctx, tok); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.s.SessionAlive(ctx, sid); err != nil || ok {
		t.Fatalf("after End SessionAlive = %v, %v; want false, nil", ok, err)
	}

	// Expired session reports false.
	tok2 := e.start(t, login("u2", "Bob"))
	sid2 := SessionID(sha256.Sum256([]byte(tok2)))
	e.advance(domain.SessionIdle + time.Minute)
	if ok, err := e.s.SessionAlive(ctx, sid2); err != nil || ok {
		t.Fatalf("after idle expiry SessionAlive = %v, %v; want false, nil", ok, err)
	}
}
