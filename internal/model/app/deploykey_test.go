package app

import (
	"context"
	"errors"
	"slices"
	"testing"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

// A deployment channel's key is read from the deployment configuration at
// call time (old OfficialChannels kept it in memory only): the key the
// running configuration holds is the one sent, and a channel whose
// configuration has no key is unavailable and switched away from.
func TestDeployKeyReadAtCallTime(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		key  string
		sent []string
		auth string
	}{
		{"rotated key", "sk-rotated", []string{"a"}, "sk-rotated"},
		{"no key configured", "", []string{"b"}, "sk-b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			snap := e.routes.chans["a"]
			snap.Cred = domain.DeployCredential("managed:official")
			e.routes.chans["a"] = snap
			s, err := NewSystemChannels([]SystemChannel{{ID: "official", Format: domain.FormatOpenAI,
				BaseURL: "https://official.example", Key: kernel.NewSecret(tt.key)}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			e.router = NewRouter(e.routes, e.states, e.sender, e.chats, NewCredentials(e.creds, nil, s, nil), e.images,
				e.usage.log(), true, WithSystem(s), noBackoff)
			b, err := e.router.Bind(context.Background(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			if _, err := agentRun(t, b, false, &n); err != nil {
				t.Fatal(err)
			}
			if got := e.sender.channels(); !slices.Equal(got, tt.sent) || e.sender.sent[0].Auth.Value.Reveal() != tt.auth {
				t.Fatalf("sent through %v with %q", got, e.sender.sent[0].Auth.Value.Reveal())
			}
		})
	}
}

// system is one deployment channel, "official", with key.
func system(t *testing.T, key string) *SystemChannels {
	t.Helper()
	s, err := NewSystemChannels([]SystemChannel{{ID: "official", Format: domain.FormatOpenAI,
		BaseURL: "https://official.example", Key: kernel.NewSecret(key)}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDeployKeyResolve(t *testing.T) {
	t.Parallel()
	d := system(t, "sk-1")
	tests := []struct {
		name string
		ref  domain.CredentialRef
		want string
		err  error
	}{
		{"configured", domain.DeployCredential("managed:official").Ref, "sk-1", nil},
		{"the bare configuration id", domain.DeployCredential("official").Ref, "", ErrCredentialNotFound},
		{"not a deployment channel", domain.DeployCredential("gone").Ref, "", ErrCredentialNotFound},
		{"another kind", domain.CredentialRef{Kind: domain.RefSealed, KeyID: "k", Payload: []byte("x")}, "", ErrUnsupportedRef},
	}
	for _, tt := range tests {
		s, err := d.Resolve(context.Background(), domain.Binding{}, tt.ref)
		if s.Reveal() != tt.want || !errors.Is(err, tt.err) {
			t.Errorf("%s: Resolve = %q, %v; want %q, %v", tt.name, s.Reveal(), err, tt.want, tt.err)
		}
	}
}

// Probing a deployment channel (listing its models) resolves its key
// through the same Credentials as a call does.
func TestRemoteModelsDeployKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := newFakeChannels()
	alice := domain.OwnerScope("alice")
	c, err := domain.NewChannel("off", alice, "Official", "https://off.example", domain.FormatOpenAI,
		domain.Location{Kind: egressdomain.LocationServer}, domain.DeployCredential("managed:official"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, c); err != nil {
		t.Fatal(err)
	}
	d := system(t, "sk-off")
	var key string
	reader := readerFunc(func(_ context.Context, c ProbeChannel) domain.ProbeResult {
		key = c.Key.Reveal()
		return domain.ProbeResult{Models: []domain.ChannelModel{{ID: "gpt-1"}}}
	})
	uc := NewProbe(repo, NewCredentials(keyring{}, nil, d, nil), reader, ownedMachines{})
	got, err := uc.Models(ctx, "alice", alice, "off")
	if err != nil || len(got) != 1 {
		t.Fatalf("list: %v %v", got, err)
	}
	if key != "sk-off" {
		t.Fatalf("read with key %q", key)
	}
}
