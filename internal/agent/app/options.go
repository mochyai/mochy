package app

import (
	"context"
	"errors"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"slices"

	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// DefaultModel gives the model a run uses when the request, draft, preset
// and inline config all leave it empty; model's Defaults satisfies it. An
// empty ID or model's ErrNotFound (the owner deleted it) means there is
// none, and resolution then fails with ErrModelRequired.
type DefaultModel interface {
	DefaultModel(ctx context.Context, owner kernel.OwnerID) (modeldomain.ModelID, error)
}

// Option configures the deployment-wide parts of the agent use cases. Each
// is additive: a use case built without options behaves as before.
type Option func(*options)

type options struct {
	defaults   *domain.AgentDefaults
	registered []string
	groups     ToolGroups
	model      DefaultModel
	readBind   ReadBinder
}

// WithAgentDefaults sets the deployment's agent defaults and the groups the
// agent built-in carries. registered is every tool group this process
// registered, in the order to show them;
// groups, when not nil, decides which names (aliases included) an explicit
// list may keep; nil keeps only the registered names.
func WithAgentDefaults(d domain.AgentDefaults, registered []string, groups ToolGroups) Option {
	reg := append([]string(nil), registered...)
	return func(o *options) { o.defaults, o.registered, o.groups = &d, reg, groups }
}

// WithDefaultModel sets the port an empty model resolves through; nil keeps
// no default.
func WithDefaultModel(m DefaultModel) Option { return func(o *options) { o.model = m } }

// WithReadBinder configures the read-only snapshot binder used for draft and
// branch-selection reads on store.Snapshot.
func WithReadBinder(rb ReadBinder) Option { return func(o *options) { o.readBind = rb } }

func newOptions(opts []Option) options {
	var o options
	for _, f := range opts {
		f(&o)
	}
	return o
}

// defaultSpec is the deployment's default Spec, recomputed on every call so
// no caller can change another's; nil without WithAgentDefaults.
func (o options) defaultSpec() *domain.Spec {
	if o.defaults == nil {
		return nil
	}
	avail := func(g string) bool { return slices.Contains(o.registered, g) }
	if o.groups != nil {
		avail = func(g string) bool { return o.groups.KnownGroups([]string{g}) == nil }
	}
	s := domain.DefaultSpec(*o.defaults, o.registered, avail)
	return &s
}

func (o options) builtins() []domain.PresetView { return domain.BuiltinsWith(o.registered) }

// fillModel sets ov.Model from the DefaultModel port when s has no model.
func (o options) fillModel(ctx context.Context, owner kernel.OwnerID, s domain.Spec, ov domain.RunOverrides) (domain.RunOverrides, error) {
	if s.Model != "" || o.model == nil {
		return ov, nil
	}
	id, err := o.model.DefaultModel(ctx, owner)
	if errors.Is(err, modelapp.ErrNotFound) {
		return ov, nil
	}
	if err != nil || id == "" {
		return ov, err
	}
	m := domain.CatalogModelID(id)
	ov.Model = &m
	return ov, nil
}

// DefaultConfig is the deployment's default agent config: what a new agent
// starts from and what compat hands out as default_config. Each call is
// independent of the others.
type DefaultConfig struct{ o options }

func NewDefaultConfig(opts ...Option) *DefaultConfig { return &DefaultConfig{o: newOptions(opts)} }

// Do returns the default Spec; without WithAgentDefaults it has no tool
// groups, instructions or skills.
func (u *DefaultConfig) Do() domain.Spec {
	if s := u.o.defaultSpec(); s != nil {
		return *s
	}
	return domain.DefaultSpec(domain.AgentDefaults{ToolGroups: &[]string{}}, nil, nil)
}
