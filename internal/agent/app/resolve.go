package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
)

// Resolved is what admission freezes: the tool selection, and the whole
// RunConfig as opaque Snapshot bytes for run to persist.
type Resolved struct {
	Selection tool.Selection
	Snapshot  []byte
}

// ResolveRunConfig freezes the agent of a run. It runs outside the
// admission transaction.
type ResolveRunConfig struct {
	presets Presets
	tx      txRepos
	models  ModelCatalog
	groups  ToolGroups
	skills  skillReader
	o       options
}

func NewResolveRunConfig(p Presets, t Transactor, b Binder, m ModelCatalog, g ToolGroups, gs GlobalSkills, us UserSkills, opts ...Option) *ResolveRunConfig {
	var rb ReadBinder
	if rp, ok := p.(interface{ BindRead(store.Snapshot) Repos }); ok {
		rb = rp.BindRead
	}
	return &ResolveRunConfig{presets: p, tx: txRepos{t: t, b: b, rb: rb}, models: m, groups: g, skills: skillReader{gs, us}, o: newOptions(opts)}
}

func (u *ResolveRunConfig) Do(ctx context.Context, owner kernel.OwnerID, choice domain.AgentChoice, ov domain.RunOverrides) (Resolved, error) {
	return u.do(ctx, owner, choice, ov, nil)
}

func (u *ResolveRunConfig) do(ctx context.Context, owner kernel.OwnerID, choice domain.AgentChoice, ov domain.RunOverrides, sel *RunSelection) (Resolved, error) {
	if (ov.ToolGroups != nil || ov.Skills != nil) && (choice.PresetID == "" || choice.Inline != nil || choice.UseDraft != "") {
		return Resolved{}, fmt.Errorf("%w: tools and skills overrides require preset_id without inline or use_draft", domain.ErrInvalidSpec)
	}
	base, draft, err := u.source(ctx, owner, choice)
	if err != nil {
		return Resolved{}, err
	}
	ov, err = u.o.fillModel(ctx, owner, domain.Effective(base, draft, ov), ov)
	if err != nil {
		return Resolved{}, err
	}
	spec := domain.Effective(base, draft, ov)
	model, err := domain.EffectiveModel(base, draft, ov)
	if err != nil {
		return Resolved{}, err
	}
	c, err := u.models.Capabilities(ctx, owner, modeldomain.ModelID(model))
	if err != nil {
		return Resolved{}, err
	}
	caps := domain.ModelCaps{ThinkingLevels: c.Thinking.Levels, ThinkingDefault: c.Thinking.Default, Facts: FactsOf(c)}
	catalog, err := u.skills.catalogOf(ctx, owner, spec.Skills)
	if err != nil {
		return Resolved{}, err
	}
	cfg, err := domain.Resolve(base, draft, ov, caps, catalog)
	if err != nil {
		return Resolved{}, err
	}
	if len(cfg.ToolGroups) > 0 {
		if err := u.groups.KnownGroups(cfg.ToolGroups); err != nil {
			return Resolved{}, err
		}
	}
	snap, err := EncodeRunConfigWithSelection(cfg, catalog, sel)
	if err != nil {
		return Resolved{}, err
	}
	return Resolved{Selection: SelectionOf(cfg), Snapshot: snap}, nil
}

// FactsOf are the facts of a model a run decides on, as its catalog entry
// c reports them: what resolution freezes, and what a check of the catalog
// as it is now compares against.
func FactsOf(c modelapp.Capabilities) domain.ModelFacts {
	tools := c.SupportsTools
	return domain.ModelFacts{
		Key: c.Key, Name: c.Name, In: c.In, Out: c.Out,
		SupportsTools: &tools, Image: c.Image,
		CompactionThreshold: c.CompactionThreshold,
		Instructions:        c.Instructions,
	}
}

// source reads the chosen agent: a preset, a tree's draft and its base, or
// an inline Spec, standing alone or run as the preset it names. With WithAgentDefaults no choice is the
// chat built-in carrying those defaults; without it no choice stays
// ErrInvalidSpec. A draft whose base preset was deleted still resolves,
// against an empty base.
func (u *ResolveRunConfig) source(ctx context.Context, owner kernel.OwnerID, c domain.AgentChoice) (domain.PresetView, *domain.Draft, error) {
	builtins := u.o.builtins()
	set := 0
	for _, ok := range []bool{c.PresetID != "", c.UseDraft != "", c.Inline != nil} {
		if ok {
			set++
		}
	}
	named := c.Inline != nil && c.PresetID != ""
	if named {
		set--
	}
	switch {
	case set > 1:
		return domain.PresetView{}, nil, fmt.Errorf("%w: choose at most one of preset, draft or inline config", domain.ErrInvalidSpec)
	case set == 0 && u.o.defaults == nil:
		return domain.PresetView{}, nil, fmt.Errorf("%w: choose a preset, draft or inline config", domain.ErrInvalidSpec)
	case set == 0:
		v, err := agentView(ctx, u.presets, builtins, owner, domain.BuiltinPrefix+"chat")
		return v, nil, err
	case named:
		v, err := agentView(ctx, u.presets, builtins, owner, c.PresetID)
		if err != nil {
			return domain.PresetView{}, nil, err
		}
		return domain.NamedInlineView(*c.Inline, v), nil, nil
	case c.Inline != nil:
		return domain.InlineView(*c.Inline), nil, nil
	case c.PresetID != "":
		v, err := agentView(ctx, u.presets, builtins, owner, c.PresetID)
		return v, nil, err
	}
	var d *domain.Draft
	err := u.tx.read(ctx, func(r Repos) error {
		var err error
		d, err = r.Drafts.Get(owner, c.UseDraft)
		return err
	})
	if err != nil {
		return domain.PresetView{}, nil, err
	}
	if d == nil {
		return domain.PresetView{}, nil, domain.ErrDraftNotFound
	}
	base, err := agentView(ctx, u.presets, builtins, owner, d.Base().ID)
	if errors.Is(err, domain.ErrPresetNotFound) {
		return domain.PresetView{}, d, nil
	}
	return base, d, err
}
