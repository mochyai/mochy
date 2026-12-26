package app

import (
	"context"
	"errors"
	"slices"
	"testing"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/model/domain"
)

func seedChannel(t *testing.T, repo *fakeChannels, id domain.ChannelID, scope domain.Scope, keyID, key string) {
	t.Helper()
	cred := domain.Credential{Ref: domain.CredentialRef{Kind: domain.RefSealed, KeyID: keyID, Payload: []byte(key)}}
	c, err := domain.NewChannel(id, scope, "n", "https://"+string(id)+".example", domain.FormatOpenAI,
		domain.Location{Kind: egressdomain.LocationServer}, cred, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(context.Background(), c); err != nil {
		t.Fatal(err)
	}
}

// keyring resolves only refs whose KeyID it knows.
type keyring map[string]bool

func (k keyring) Resolve(ctx context.Context, _ domain.Binding, ref domain.CredentialRef) (kernel.Secret, error) {
	if err := ctx.Err(); err != nil {
		return kernel.Secret{}, err
	}
	if !k[ref.KeyID] {
		return kernel.Secret{}, ErrCredentialUndecryptable
	}
	return kernel.NewSecret(string(ref.Payload)), nil
}

func TestKeyringCheck(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := newFakeChannels()
	alice := domain.OwnerScope("alice")
	seedChannel(t, repo, "a", alice, "k1", "x")
	seedChannel(t, repo, "b", alice, "k1", "y")
	r, err := NewKeyringCheck(repo, keyring{"k1": true}).Run(ctx)
	if err != nil || r.Checked != 2 || len(r.Unreadable) != 0 {
		t.Fatalf("all readable: %+v %v", r, err)
	}
	seedChannel(t, repo, "c", alice, "k0", "z")
	seedChannel(t, repo, "d", alice, "k0", "w")
	r, err = NewKeyringCheck(repo, keyring{"k1": true}).Run(ctx)
	if !errors.Is(err, ErrKeyringMismatch) || r.Unreadable["k0"] != 2 || r.Checked != 4 {
		t.Fatalf("referenced missing key: %+v %v", r, err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := NewKeyringCheck(repo, keyring{"k1": true}).Run(cctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
}

func TestCatalogUseCases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	chans := newFakeChannels()
	alice, sys := domain.OwnerScope("alice"), domain.SystemScope()
	seedChannel(t, chans, "a", alice, "k", "x")
	seedChannel(t, chans, "b", alice, "k", "y")
	uc := NewCatalog(newFakeCatalog(), chans, nil)
	caps := domain.Capabilities{
		Modalities: domain.Modalities{In: []domain.Modality{domain.ModalityText}},
		Limits:     domain.Limits{ContextWindow: 10, MaxOutput: 5},
	}
	m, err := uc.Create(ctx, alice, "m", caps)
	if err != nil {
		t.Fatal(err)
	}
	// This catalog has no list reader. An ID hit must use the visible row alone.
	if key, err := uc.RunModelKey(ctx, "alice", string(m.ID)); err != nil || key != m.Key {
		t.Fatalf("run model ID: %q, %v, want %q", key, err, m.Key)
	}
	if m, err = uc.BindChannel(ctx, alice, m.ID, m.Version, "a", "gpt"); err != nil {
		t.Fatal(err)
	}
	if m, err = uc.BindChannel(ctx, alice, m.ID, m.Version, "b", "gpt"); err != nil {
		t.Fatal(err)
	}
	if _, err := uc.BindChannel(ctx, sys, m.ID, m.Version, "a", "gpt"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("system scope sees owner channel: %v", err)
	}
	if m, err = uc.ReorderBindings(ctx, alice, m.ID, m.Version, []domain.ChannelID{"b", "a"}); err != nil {
		t.Fatal(err)
	}
	if m.Bindings[0].Channel != "b" || m.Version != 4 {
		t.Fatalf("reorder: %+v", m)
	}
	if _, err := uc.UnbindChannel(ctx, alice, m.ID, 1, "a"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale: %v", err)
	}
	got, err := uc.Capabilities(ctx, "alice", m.ID)
	if err != nil || got.ContextWindow != 10 || !slices.Equal(got.Thinking.Levels, caps.Thinking.Levels) {
		t.Fatalf("caps: %+v %v", got, err)
	}
	if _, err := uc.Capabilities(ctx, "bob", m.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob sees alice's model: %v", err)
	}
	if err := uc.Delete(ctx, alice, m.ID, 1); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete stale: %v", err)
	}
	if err := uc.Delete(ctx, alice, m.ID, m.Version); err != nil {
		t.Fatal(err)
	}
	if err := uc.Delete(ctx, alice, m.ID, m.Version); err != nil {
		t.Fatalf("delete twice: %v", err)
	}
}

type runModelListing struct{ ListingQuery }

func (runModelListing) Models(_ context.Context, owner kernel.OwnerID) ([]control.ModelEntry, error) {
	if owner != "alice" {
		return nil, ErrNotFound
	}
	return []ModelEntry{{Key: "old-key", Name: "old-name"}, {Key: "old-name", Name: "another"}}, nil
}

func TestRunModelKeyLegacyReferences(t *testing.T) {
	t.Parallel()
	models := newFakeCatalog()
	c := NewCatalog(models, nil, runModelListing{})
	m, err := c.Create(t.Context(), domain.OwnerScope("bob"), "private", domain.Capabilities{Modalities: domain.Modalities{In: []domain.Modality{domain.ModalityText}}})
	if err != nil {
		t.Fatal(err)
	}
	for raw, want := range map[string]string{"old-key": "old-key", "old-name": "old-name", "another": "old-name", string(m.ID): string(m.ID)} {
		if got, err := c.RunModelKey(t.Context(), "alice", raw); err != nil || got != want {
			t.Errorf("resolve %q = %q, %v, want %q", raw, got, err, want)
		}
	}
}
