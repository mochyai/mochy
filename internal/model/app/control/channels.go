package control

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

// ChannelView is the outward projection of a channel: never a ciphertext.
type ChannelView struct {
	ID           domain.ChannelID
	Key          string
	Scope        domain.Scope
	Name         string
	BaseURL      string
	Format       domain.Format
	Formats      []domain.Format
	InlineImages bool
	HasKey       bool
	Params       domain.DialectParams
	Location     domain.Location
	KeyKind      domain.RefKind
	KeyHint      string
	State        domain.ChannelState
	// Endpoints is never nil; Unlinked is sorted by upstream.
	Endpoints        domain.Endpoints
	RoutingOverrides domain.RoutingOverrides
	BalanceAdapter   string
	Unlinked         []domain.UnlinkedBinding
	Version          int
}

func viewOf(c *domain.Channel) ChannelView {
	return ChannelView{ID: c.ID(), Key: c.ClientKey(), Scope: c.Scope(), Name: c.Name(), BaseURL: c.BaseURL(),
		Format: c.Format(), Formats: c.Formats(), InlineImages: c.InlineImages(), HasKey: c.HasKey(), Params: c.Params(), Location: c.Location(), KeyKind: c.Ref().Kind, KeyHint: c.KeyHint(),
		State: c.State(), Endpoints: c.Endpoints(), RoutingOverrides: c.RoutingOverrides(), BalanceAdapter: c.BalanceAdapter(), Unlinked: c.Unlinked(), Version: c.Version()}
}

// Key is a new channel key: a plaintext to seal, or the name of an
// operator environment variable (system channels only).
type Key struct {
	Plain   kernel.Secret
	EnvName string
}

// Channels holds the channel commands and the list query.
type Channels struct {
	repo     ChannelRepo
	sealer   CredentialSealer
	machines Machines
	opts     Config
}

// NewChannels checks a machine location's machine against the owner
// through machines on create and update.
func NewChannels(repo ChannelRepo, sealer CredentialSealer, machines Machines, opts ...Option) *Channels {
	return &Channels{repo: repo, sealer: sealer, machines: machines, opts: Collect(opts...)}
}

type CreateChannelInput struct {
	Scope    domain.Scope
	Name     string
	BaseURL  string
	Format   domain.Format
	Params   domain.DialectParams
	Location domain.Location
	Key      Key
	// The compat fields: ClientKey "" is the id; Formats nil is [Format];
	// NoKey creates the channel without a key.
	ClientKey        string
	Formats          []domain.Format
	InlineImages     bool
	NoKey            bool
	Disabled         bool
	Endpoints        domain.Endpoints
	RoutingOverrides domain.RoutingOverrides
	BalanceAdapter   string
}

// Create mints the id first so the key is sealed against its final Binding
// and the channel is stored by one Save.
func (s *Channels) Create(ctx context.Context, in CreateChannelInput) (ChannelView, error) {
	id := domain.ChannelID(MintID("ch"))
	if err := s.opts.ensure(ctx, in.Scope.Owner()); err != nil {
		return ChannelView{}, err
	}
	if err := s.checkMachine(ctx, in.Scope, in.Location); err != nil {
		return ChannelView{}, err
	}
	b := domain.Binding{ChannelID: id, Owner: in.Scope.Owner()}
	cred := domain.NoCredential()
	if !in.NoKey {
		var err error
		if cred, err = s.credential(ctx, b, in.Key); err != nil {
			return ChannelView{}, err
		}
	}
	c, err := domain.NewChannel(id, in.Scope, in.Name, in.BaseURL, in.Format, in.Location, cred, in.Params)
	if err != nil {
		return ChannelView{}, err
	}
	if err := applyCompat(c, in); err != nil {
		return ChannelView{}, err
	}
	if err := s.repo.Save(ctx, c); err != nil {
		return ChannelView{}, err
	}
	return viewOf(c), nil
}

func (s *Channels) credential(ctx context.Context, b domain.Binding, k Key) (domain.Credential, error) {
	if k.EnvName != "" {
		return domain.Credential{Ref: domain.CredentialRef{Kind: domain.RefEnv, Payload: []byte(k.EnvName)}}, nil
	}
	if k.Plain.Reveal() == "" {
		return domain.Credential{}, fmt.Errorf("%w: empty key", domain.ErrInvalidCredential)
	}
	ref, err := s.sealer.Seal(ctx, b, k.Plain)
	if err != nil {
		return domain.Credential{}, err
	}
	return domain.Credential{Ref: ref, Hint: domain.KeyHint(k.Plain.Reveal())}, nil
}

// load reads a channel of scope and checks the caller's version.
func (s *Channels) load(ctx context.Context, scope domain.Scope, id domain.ChannelID, version int) (*domain.Channel, error) {
	c, err := s.repo.Get(ctx, scope, id)
	if err != nil {
		return nil, err
	}
	if c.Version() != version {
		return nil, fmt.Errorf("%w: channel %s at version %d, not %d", ErrConflict, id, c.Version(), version)
	}
	return c, nil
}

func (s *Channels) apply(ctx context.Context, scope domain.Scope, id domain.ChannelID, version int,
	cmd func(*domain.Channel) error) (ChannelView, error) {
	c, err := s.load(ctx, scope, id, version)
	if err != nil {
		return ChannelView{}, err
	}
	if err := cmd(c); err != nil {
		return ChannelView{}, err
	}
	if err := s.repo.Save(ctx, c); err != nil {
		return ChannelView{}, err
	}
	return viewOf(c), nil
}

// Endpoint is the replaceable part of a channel's upstream.
type Endpoint struct {
	BaseURL string
	Format  domain.Format
	Params  domain.DialectParams
}

type UpdateChannelInput struct {
	Scope        domain.Scope
	ID           domain.ChannelID
	Version      int
	Endpoint     *Endpoint
	Location     *domain.Location
	Name         *string
	Formats      []domain.Format // nil keeps them
	InlineImages *bool
	// Endpoints nil keeps them, checked against the formats after this
	// update; changed formats alone drop the endpoints of formats no
	// longer listed.
	Endpoints *domain.Endpoints
	// RoutingOverrides nil keeps them; empty clears them; non-empty replaces them.
	RoutingOverrides *domain.RoutingOverrides
	Enabled          *bool
	// Key sets or rotates the channel's key; ClearKey removes it.
	Key      *Key
	ClearKey bool
}

func (s *Channels) Update(ctx context.Context, in UpdateChannelInput) (ChannelView, error) {
	if in.Location != nil {
		if err := s.checkMachine(ctx, in.Scope, *in.Location); err != nil {
			return ChannelView{}, err
		}
	}
	return s.apply(ctx, in.Scope, in.ID, in.Version, func(c *domain.Channel) error {
		if e := in.Endpoint; e != nil {
			format, params := e.Format, e.Params
			if format == "" {
				format = c.Format()
				if params == nil {
					params = c.Params()
				}
			}
			if err := c.SetEndpoint(e.BaseURL, format, params); err != nil {
				return err
			}
		}
		if in.Location != nil {
			if err := c.SetLocation(*in.Location); err != nil {
				return err
			}
		}
		if err := updateCompat(c, in); err != nil {
			return err
		}
		if in.Enabled != nil {
			var err error
			if *in.Enabled {
				err = c.Enable()
			} else {
				err = c.Disable()
			}
			if err != nil {
				return err
			}
		}
		switch {
		case in.ClearKey:
			return c.ClearKey()
		case in.Key != nil:
			cred, err := s.credential(ctx, c.CredBinding(), *in.Key)
			if err != nil {
				return err
			}
			return c.RotateKey(cred)
		}
		return nil
	})
}

func (s *Channels) RotateKey(ctx context.Context, scope domain.Scope, id domain.ChannelID, version int, k Key) (ChannelView, error) {
	return s.Update(ctx, UpdateChannelInput{Scope: scope, ID: id, Version: version, Key: &k})
}

func (s *Channels) SetEnabled(ctx context.Context, scope domain.Scope, id domain.ChannelID, version int, enabled bool) (ChannelView, error) {
	return s.Update(ctx, UpdateChannelInput{Scope: scope, ID: id, Version: version, Enabled: &enabled})
}

// Delete is idempotent: a missing channel is success.
func (s *Channels) Delete(ctx context.Context, scope domain.Scope, id domain.ChannelID, version int) error {
	_, err := s.apply(ctx, scope, id, version, func(c *domain.Channel) error { c.Delete(); return nil })
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// List materialises the owner's defaults on the first read.
func (s *Channels) List(ctx context.Context, scope domain.Scope) ([]ChannelView, error) {
	if err := s.opts.ensure(ctx, scope.Owner()); err != nil {
		return nil, err
	}
	cs, err := s.repo.List(ctx, scope)
	if err != nil {
		return nil, err
	}
	out := make([]ChannelView, len(cs))
	for i, c := range cs {
		out[i] = viewOf(c)
	}
	return out, nil
}

// mintID returns prefix plus 26 random base32 characters, a valid kernel ID.
// MintID generates a prefixed random identifier.
func MintID(prefix string) string { return prefix + "_" + rand.Text() }
