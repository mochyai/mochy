package app

import (
	"context"
	"errors"
	"testing"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

// bindingSealer seals by recording the binding next to the plaintext, so
// Resolve proves the key was sealed against the channel's final Binding.
type bindingSealer struct{ vals map[string]domain.Binding }

func (s *bindingSealer) Seal(_ context.Context, b domain.Binding, p kernel.Secret) (domain.CredentialRef, error) {
	if s.vals == nil {
		s.vals = map[string]domain.Binding{}
	}
	s.vals[p.Reveal()] = b
	return domain.CredentialRef{Kind: domain.RefSealed, KeyID: "k1", Payload: []byte(p.Reveal())}, nil
}

func (s *bindingSealer) Resolve(_ context.Context, b domain.Binding, ref domain.CredentialRef) (kernel.Secret, error) {
	if s.vals[string(ref.Payload)] != b {
		return kernel.Secret{}, ErrCredentialUndecryptable
	}
	return kernel.NewSecret(string(ref.Payload)), nil
}

var server = domain.Location{Kind: egressdomain.LocationServer}

func createInput(scope domain.Scope, key Key) CreateChannelInput {
	return CreateChannelInput{Scope: scope, Name: "n", BaseURL: "https://api.example/v1",
		Format: domain.FormatOpenAI, Location: server, Key: key}
}

func TestChannelLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := newFakeChannels()
	mem := &bindingSealer{}
	uc := NewChannels(repo, mem, ownedMachines{"m1": true})
	alice := domain.OwnerScope("alice")

	v, err := uc.Create(ctx, createInput(alice, Key{Plain: kernel.NewSecret("sk-secret-1234")}))
	if err != nil {
		t.Fatal(err)
	}
	if v.KeyHint != "1234" || v.Version != 1 || v.KeyKind != domain.RefSealed {
		t.Fatalf("view = %+v", v)
	}
	ch, _ := repo.Get(ctx, alice, v.ID)
	s, err := mem.Resolve(ctx, ch.CredBinding(), ch.Ref())
	if err != nil || s.Reveal() != "sk-secret-1234" {
		t.Fatalf("sealed against the final binding: %q %v", s.Reveal(), err)
	}

	if _, err := uc.SetEnabled(ctx, alice, v.ID, 0, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale version: %v", err)
	}
	if _, err := uc.SetEnabled(ctx, domain.OwnerScope("bob"), v.ID, 1, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other owner: %v", err)
	}
	v, err = uc.SetEnabled(ctx, alice, v.ID, 1, false)
	if err != nil || v.State != domain.StateDisabled || v.Version != 2 {
		t.Fatalf("disable: %+v %v", v, err)
	}
	loc := domain.Location{Kind: egressdomain.LocationMachine, Machine: "m1"}
	v, err = uc.Update(ctx, UpdateChannelInput{Scope: alice, ID: v.ID, Version: 2,
		Endpoint: &Endpoint{BaseURL: "https://other.example", Format: domain.FormatAnthropic}, Location: &loc})
	if err != nil || v.Format != domain.FormatAnthropic || v.Location != loc {
		t.Fatalf("update: %+v %v", v, err)
	}
	v, err = uc.RotateKey(ctx, alice, v.ID, v.Version, Key{Plain: kernel.NewSecret("sk-new-9876")})
	if err != nil || v.KeyHint != "9876" {
		t.Fatalf("rotate: %+v %v", v, err)
	}
	if err := uc.Delete(ctx, alice, v.ID, v.Version); err != nil {
		t.Fatal(err)
	}
	if err := uc.Delete(ctx, alice, v.ID, v.Version+1); err != nil {
		t.Fatalf("second delete: %v", err)
	}
	if list, _ := uc.List(ctx, alice); len(list) != 0 {
		t.Fatalf("list after delete = %v", list)
	}
}

func TestChannelCreateRejects(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	uc := NewChannels(newFakeChannels(), &bindingSealer{}, ownedMachines{})
	cases := []struct {
		name string
		in   CreateChannelInput
		want error
	}{
		{"env key on owner", createInput(domain.OwnerScope("alice"), Key{EnvName: "OPENAI_API_KEY"}), domain.ErrEnvKeyScope},
		{"empty key", createInput(domain.OwnerScope("alice"), Key{}), domain.ErrInvalidCredential},
	}
	for _, c := range cases {
		if _, err := uc.Create(ctx, c.in); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
	responses := createInput(domain.OwnerScope("alice"), Key{Plain: kernel.NewSecret("sk-xxxxx")})
	responses.Format = "openairesponses"
	if _, err := uc.Create(ctx, responses); err != nil {
		t.Errorf("responses format: err = %v, want the channel created", err)
	}
	v, err := uc.Create(ctx, createInput(domain.SystemScope(), Key{EnvName: "OPENAI_API_KEY"}))
	if err != nil || v.KeyKind != domain.RefEnv || v.KeyHint != "" {
		t.Fatalf("system env channel: %+v %v", v, err)
	}
}

// Updating address, enabled state and credential in one Update commits all
// changes under one version increment, and any failing step leaves nothing
// half-applied.
func TestChannelAtomicUpdate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := newFakeChannels()
	mem := &bindingSealer{}
	uc := NewChannels(repo, mem, ownedMachines{"m1": true})
	alice := domain.OwnerScope("alice")

	v, err := uc.Create(ctx, createInput(alice, Key{Plain: kernel.NewSecret("sk-old-1111")}))
	if err != nil {
		t.Fatal(err)
	}

	name := "updated"
	off := false
	newKey := Key{Plain: kernel.NewSecret("sk-new-2222")}
	v, err = uc.Update(ctx, UpdateChannelInput{
		Scope:    alice,
		ID:       v.ID,
		Version:  v.Version,
		Name:     &name,
		Endpoint: &Endpoint{BaseURL: "https://new.example/v1", Format: domain.FormatAnthropic},
		Enabled:  &off,
		Key:      &newKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	if v.Version != 2 || v.BaseURL != "https://new.example/v1" || v.Format != domain.FormatAnthropic ||
		v.Name != "updated" || v.State != domain.StateDisabled || !v.HasKey || v.KeyHint != "2222" {
		t.Fatalf("combined update view = %+v", v)
	}
	ch, _ := repo.Get(ctx, alice, v.ID)
	sec, err := mem.Resolve(ctx, ch.CredBinding(), ch.Ref())
	if err != nil || sec.Reveal() != "sk-new-2222" {
		t.Fatalf("resolved key = %q, err = %v", sec.Reveal(), err)
	}

	// Failed key validation aborts the entire update without saving the new URL.
	badKey := Key{EnvName: "FORBIDDEN_ENV"}
	on := true
	if _, err := uc.Update(ctx, UpdateChannelInput{
		Scope:    alice,
		ID:       v.ID,
		Version:  v.Version,
		Endpoint: &Endpoint{BaseURL: "https://leaked.example/v1", Format: domain.FormatOpenAI},
		Enabled:  &on,
		Key:      &badKey,
	}); !errors.Is(err, domain.ErrEnvKeyScope) {
		t.Fatalf("bad key err = %v, want ErrEnvKeyScope", err)
	}
	afterFail, _ := repo.Get(ctx, alice, v.ID)
	if afterFail.Version() != 2 || afterFail.BaseURL() != "https://new.example/v1" ||
		afterFail.State() != domain.StateDisabled || afterFail.KeyHint() != "2222" {
		t.Fatalf("failed update left partial state: %+v", afterFail.Snapshot())
	}

	// Clearing the key alongside re-enabling and updating URL also commits once.
	v, err = uc.Update(ctx, UpdateChannelInput{
		Scope:    alice,
		ID:       v.ID,
		Version:  v.Version,
		Endpoint: &Endpoint{BaseURL: "https://cleared.example/v1", Format: domain.FormatOpenAI},
		Enabled:  &on,
		ClearKey: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if v.Version != 3 || v.HasKey || v.State != domain.StateEnabled || v.BaseURL != "https://cleared.example/v1" {
		t.Fatalf("clear key update view = %+v", v)
	}

	// Omitting Format in Endpoint preserves the channel's existing format.
	v, err = uc.Update(ctx, UpdateChannelInput{
		Scope:    alice,
		ID:       v.ID,
		Version:  v.Version,
		Endpoint: &Endpoint{BaseURL: "https://preserved.example/v1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if v.Version != 4 || v.BaseURL != "https://preserved.example/v1" || v.Format != domain.FormatOpenAI {
		t.Fatalf("format-preserving update view = %+v", v)
	}
}
