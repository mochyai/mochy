package sql

import (
	"errors"
	"reflect"
	"testing"
	"time"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
)

func TestChannels(t *testing.T) {
	t.Parallel()
	runMatrix(t, []repoCase{
		{"RoundTrip", channelRoundTrip},
		{"ScopeIsolation", channelScopes},
		{"VersionCAS", channelCAS},
		{"DeleteByVersion", channelDelete},
		{"ListByScope", channelList},
		{"RoutingOverrides", channelRoutingOverrides},
		{"BalanceAdapter", channelBalanceAdapter},
		{"KeyRotatedClearsFailures", channelKeyRotatedClearsFailures},
	})
}

func channelRoundTrip(t *testing.T, db store.DB) {
	r := NewChannels(db)
	for _, scope := range []domain.Scope{domain.OwnerScope(owner()), domain.SystemScope()} {
		c := newChannel(t, scope, "main")
		if err := r.Save(t.Context(), c); err != nil {
			t.Fatalf("%v: Save: %v", scope, err)
		}
		if c.Version() != 1 || len(c.Events()) != 0 {
			t.Fatalf("%v: after Save version %d events %d, want 1 and 0", scope, c.Version(), len(c.Events()))
		}
		got, err := r.Get(t.Context(), scope, c.ID())
		if err != nil {
			t.Fatalf("%v: Get: %v", scope, err)
		}
		if !reflect.DeepEqual(got.Snapshot(), c.Snapshot()) {
			t.Fatalf("%v: Get\n got %+v\nwant %+v", scope, got.Snapshot(), c.Snapshot())
		}
	}
}

func channelScopes(t *testing.T, db store.DB) {
	r := NewChannels(db)
	alice, bob := owner(), owner()
	own := newChannel(t, domain.OwnerScope(alice), "alice")
	sys := newChannel(t, domain.SystemScope(), "sys")
	for _, c := range []*domain.Channel{own, sys} {
		if err := r.Save(t.Context(), c); err != nil {
			t.Fatalf("Save: %v", err)
		}
	}
	tests := []struct {
		name string
		get  func() (*domain.Channel, error)
		want error
	}{
		{"owner gets own", func() (*domain.Channel, error) { return r.Get(t.Context(), domain.OwnerScope(alice), own.ID()) }, nil},
		{"other owner", func() (*domain.Channel, error) { return r.Get(t.Context(), domain.OwnerScope(bob), own.ID()) }, app.ErrNotFound},
		{"system scope on owner row", func() (*domain.Channel, error) { return r.Get(t.Context(), domain.SystemScope(), own.ID()) }, app.ErrNotFound},
		{"owner scope on system row", func() (*domain.Channel, error) { return r.Get(t.Context(), domain.OwnerScope(alice), sys.ID()) }, app.ErrNotFound},
		{"missing", func() (*domain.Channel, error) { return r.Get(t.Context(), domain.SystemScope(), "ch_none") }, app.ErrNotFound},
		{"visible own", func() (*domain.Channel, error) { return r.GetVisible(t.Context(), alice, own.ID()) }, nil},
		{"visible system", func() (*domain.Channel, error) { return r.GetVisible(t.Context(), bob, sys.ID()) }, nil},
		{"invisible other", func() (*domain.Channel, error) { return r.GetVisible(t.Context(), bob, own.ID()) }, app.ErrNotFound},
	}
	for _, tt := range tests {
		_, err := tt.get()
		if !errors.Is(err, tt.want) || (tt.want == nil) != (err == nil) {
			t.Errorf("%s: err %v, want %v", tt.name, err, tt.want)
		}
	}
}

func channelCAS(t *testing.T, db store.DB) {
	r := NewChannels(db)
	scope := domain.OwnerScope(owner())
	c := newChannel(t, scope, "cas")
	if err := r.Save(t.Context(), c); err != nil {
		t.Fatalf("Save: %v", err)
	}
	dup := domain.RestoreChannel(withVersion(c.Snapshot(), 0))
	if err := r.Save(t.Context(), dup); !errors.Is(err, app.ErrConflict) {
		t.Fatalf("second insert: %v, want ErrConflict", err)
	}
	a, _ := r.Get(t.Context(), scope, c.ID())
	b, _ := r.Get(t.Context(), scope, c.ID())
	if err := a.Disable(); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(t.Context(), a); err != nil {
		t.Fatalf("first update: %v", err)
	}
	if err := b.SetLocation(domain.Location{Kind: egressdomain.LocationBrowser}); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(t.Context(), b); !errors.Is(err, app.ErrConflict) {
		t.Fatalf("stale update: %v, want ErrConflict", err)
	}
	got, _ := r.Get(t.Context(), scope, c.ID())
	if got.State() != domain.StateDisabled || got.Version() != 2 || got.Location().Kind != egressdomain.LocationMachine {
		t.Fatalf("after CAS: state %s version %d loc %s", got.State(), got.Version(), got.Location().Kind)
	}
	if b.Version() != 1 {
		t.Fatalf("a lost Save must not advance the version, got %d", b.Version())
	}
}

func withVersion(s domain.ChannelSnapshot, v int) domain.ChannelSnapshot {
	s.Version = v
	return s
}

func channelRoutingOverrides(t *testing.T, db store.DB) {
	r := NewChannels(db)
	scope := domain.OwnerScope(owner())
	c := newChannel(t, scope, "policy")
	ttl, slow, auto, hard := 0, 30, false, 180
	if err := c.SetRoutingOverrides(domain.RoutingOverrides{
		StickyTTLSec:         &ttl,
		SlowTTFTSec:          &slow,
		SlowTTFTAuto:         &auto,
		FirstFrameTimeoutSec: &hard,
	}); err != nil {
		t.Fatalf("SetRoutingOverrides: %v", err)
	}
	if err := r.Save(t.Context(), c); err != nil {
		t.Fatalf("Save insert: %v", err)
	}
	got, err := r.Get(t.Context(), scope, c.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !reflect.DeepEqual(got.Snapshot(), c.Snapshot()) {
		t.Fatalf("after insert\n got %+v\nwant %+v", got.RoutingOverrides(), c.RoutingOverrides())
	}

	// Update overrides to clear them back to empty.
	if err := got.SetRoutingOverrides(domain.RoutingOverrides{}); err != nil {
		t.Fatalf("clear overrides: %v", err)
	}
	if err := r.Save(t.Context(), got); err != nil {
		t.Fatalf("Save clear: %v", err)
	}
	cleared, err := r.Get(t.Context(), scope, c.ID())
	if err != nil {
		t.Fatalf("Get cleared: %v", err)
	}
	if !cleared.RoutingOverrides().Empty() {
		t.Fatalf("expected empty overrides after clear, got %+v", cleared.RoutingOverrides())
	}
}

func channelKeyRotatedClearsFailures(t *testing.T, db store.DB) {
	chRepo := NewChannels(db)
	routes := NewRoutes(db)
	alice, bob := owner(), owner()
	now := time.UnixMilli(10000)

	// Prefix-collision pair: ch_1 vs ch_10.
	mk := func(scope domain.Scope, id domain.ChannelID) *domain.Channel {
		t.Helper()
		cred := domain.Credential{Ref: domain.CredentialRef{Kind: domain.RefSealed, KeyID: "k1", Payload: []byte("ct")}, Hint: "1234"}
		if scope.IsSystem() {
			cred = domain.Credential{Ref: domain.CredentialRef{Kind: domain.RefEnv, Payload: []byte("ENV_KEY")}}
		}
		c, err := domain.NewChannel(id, scope, string(id), "https://api.example.com/v1", domain.FormatOpenAI,
			domain.Location{Kind: egressdomain.LocationServer}, cred, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := chRepo.Save(t.Context(), c); err != nil {
			t.Fatal(err)
		}
		return c
	}

	prefix := uid("rot")
	ch1 := mk(domain.OwnerScope(alice), domain.ChannelID(prefix+"_1"))
	ch10 := mk(domain.OwnerScope(alice), domain.ChannelID(prefix+"_10"))
	chSys := mk(domain.SystemScope(), domain.ChannelID(prefix+"_sys"))
	chSys2 := mk(domain.SystemScope(), domain.ChannelID(prefix+"_sys2"))

	// Seed failure rows across models, prefix-colliding channels, owners, and SystemScope.
	for _, seed := range []struct {
		o     domain.ChannelID
		scope domain.Scope
		up    string
	}{
		{ch1.ID(), domain.OwnerScope(alice), "m1"},
		{ch1.ID(), domain.OwnerScope(alice), "m2"},
		{ch10.ID(), domain.OwnerScope(alice), "m1"},
		{ch1.ID(), domain.OwnerScope(bob), "m1"},
		{chSys.ID(), domain.SystemScope(), "m1"},
		{chSys.ID(), domain.OwnerScope(alice), "m1"},
		{chSys.ID(), domain.OwnerScope(bob), "m1"},
		{chSys2.ID(), domain.SystemScope(), "m1"},
	} {
		if err := routes.MarkFailed(t.Context(), seed.scope, string(seed.o)+"|"+seed.up, now); err != nil {
			t.Fatal(err)
		}
	}

	// Non-key update must leave failures untouched.
	if err := ch1.Rename("renamed"); err != nil {
		t.Fatal(err)
	}
	if err := chRepo.Save(t.Context(), ch1); err != nil {
		t.Fatal(err)
	}
	mAlice := newModel(t, domain.OwnerScope(alice), "ma")
	bindSaved(t, db, mAlice, ch1, ch10)
	mBob := newModel(t, domain.OwnerScope(bob), "mb")
	bindSaved(t, db, mBob)

	inA, err := routes.Load(t.Context(), alice, mAlice.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := inA.Failures[domain.HealthEntry{Scope: domain.OwnerScope(alice), Key: string(ch1.ID()) + "|m1"}]; !ok {
		t.Fatalf("rename should not clear failures: %v", inA.Failures)
	}

	// Rotating key on user channel ch1 clears alice's ch1|* only, sparing ch10|* and bob's rows.
	if err := ch1.RotateKey(domain.Credential{Ref: domain.CredentialRef{Kind: domain.RefSealed, KeyID: "k2", Payload: []byte("ct2")}, Hint: "5678"}); err != nil {
		t.Fatal(err)
	}
	if err := chRepo.Save(t.Context(), ch1); err != nil {
		t.Fatal(err)
	}
	inA, err = routes.Load(t.Context(), alice, mAlice.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := inA.Failures[domain.HealthEntry{Scope: domain.OwnerScope(alice), Key: string(ch1.ID()) + "|m1"}]; ok {
		t.Fatalf("ch1|m1 should be cleared: %v", inA.Failures)
	}
	if _, ok := inA.Failures[domain.HealthEntry{Scope: domain.OwnerScope(alice), Key: string(ch1.ID()) + "|m2"}]; ok {
		t.Fatalf("ch1|m2 should be cleared: %v", inA.Failures)
	}
	if _, ok := inA.Failures[domain.HealthEntry{Scope: domain.OwnerScope(alice), Key: string(ch10.ID()) + "|m1"}]; !ok {
		t.Fatalf("ch10|m1 must be preserved: %v", inA.Failures)
	}
	inB, err := routes.Load(t.Context(), bob, mBob.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := inB.Failures[domain.HealthEntry{Scope: domain.OwnerScope(bob), Key: string(ch1.ID()) + "|m1"}]; !ok {
		t.Fatalf("other owner row must be preserved: %v", inB.Failures)
	}

	// ClearKey also clears failures.
	if err := routes.MarkFailed(t.Context(), domain.OwnerScope(alice), string(ch1.ID())+"|m3", now); err != nil {
		t.Fatal(err)
	}
	if err := ch1.ClearKey(); err != nil {
		t.Fatal(err)
	}
	if err := chRepo.Save(t.Context(), ch1); err != nil {
		t.Fatal(err)
	}
	inA, err = routes.Load(t.Context(), alice, mAlice.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := inA.Failures[domain.HealthEntry{Scope: domain.OwnerScope(alice), Key: string(ch1.ID()) + "|m3"}]; ok {
		t.Fatalf("ClearKey should clear failures: %v", inA.Failures)
	}

	// Rotating key on system channel clears failures across all owners for chSys, sparing chSys2.
	if err := chSys.RotateKey(domain.Credential{Ref: domain.CredentialRef{Kind: domain.RefEnv, Payload: []byte("ENV_KEY_2")}}); err != nil {
		t.Fatal(err)
	}
	if err := chRepo.Save(t.Context(), chSys); err != nil {
		t.Fatal(err)
	}
	inA, err = routes.Load(t.Context(), alice, mAlice.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := inA.Failures[domain.HealthEntry{Scope: domain.SystemScope(), Key: string(chSys.ID()) + "|m1"}]; ok {
		t.Fatalf("alice system chSys|m1 should be cleared: %v", inA.Failures)
	}
	if _, ok := inA.Failures[domain.HealthEntry{Scope: domain.OwnerScope(alice), Key: string(chSys.ID()) + "|m1"}]; ok {
		t.Fatalf("alice owner chSys|m1 should be cleared: %v", inA.Failures)
	}
	if _, ok := inA.Failures[domain.HealthEntry{Scope: domain.SystemScope(), Key: string(chSys2.ID()) + "|m1"}]; !ok {
		t.Fatalf("alice chSys2|m1 must be preserved: %v", inA.Failures)
	}
	inB, err = routes.Load(t.Context(), bob, mBob.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := inB.Failures[domain.HealthEntry{Scope: domain.SystemScope(), Key: string(chSys.ID()) + "|m1"}]; ok {
		t.Fatalf("bob system chSys|m1 should be cleared: %v", inB.Failures)
	}
	if _, ok := inB.Failures[domain.HealthEntry{Scope: domain.OwnerScope(bob), Key: string(chSys.ID()) + "|m1"}]; ok {
		t.Fatalf("bob owner chSys|m1 should be cleared: %v", inB.Failures)
	}
}
