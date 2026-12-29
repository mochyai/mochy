package control

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
)

// SettingsRepo holds an owner's orderings, resets and switches. Every
// method is one transaction.
//
// ChannelOrder lists the owner's channels by client key, with the placed
// ones of system, the deployment channels' keys: the placed in stored
// order, then the owner's unplaced by name. SetChannelOrder takes client
// keys and fails with ErrInvalid unless keys are exactly the owner's
// channels plus any of system, each once; ReorderModels unless they are
// exactly the owner's models. ResetCatalog loads the owner's models in
// position order, calls plan and stores its result: keep in order (new
// models inserted), drop deleted with their bindings. ResetChannels
// deletes the owner's channels, their keys, bindings and channel order and
// stores chans, binding each by client key as binds says and storing the
// order of placed.
// SetManualSwitch publishes a pref hint when the value changes.
type SettingsRepo interface {
	ReplaceBinding(ctx context.Context, owner kernel.OwnerID, edit BindingEdit) error
	ChannelByKey(ctx context.Context, scope domain.Scope, key string) (*domain.Channel, error)
	ModelByKey(ctx context.Context, scope domain.Scope, key string) (*domain.CatalogModel, error)
	ChannelOrder(ctx context.Context, owner kernel.OwnerID, system []string) ([]string, error)
	SetChannelOrder(ctx context.Context, owner kernel.OwnerID, keys, system []string) error
	ReorderModels(ctx context.Context, owner kernel.OwnerID, keys, hidden []string) error
	ResetCatalog(ctx context.Context, owner kernel.OwnerID,
		plan func(existing []*domain.CatalogModel) (keep, drop []*domain.CatalogModel, err error)) error
	ResetChannels(ctx context.Context, owner kernel.OwnerID, chans []*domain.Channel, placed []domain.ChannelID,
		binds []ChannelModelBinding) error
	SetManualSwitchIn(tx store.Tx, owner kernel.OwnerID, on bool) error
	OwnerSettings(ctx context.Context, owner kernel.OwnerID) (OwnerSettings, error)
	OwnerSettingsIn(tx store.Tx, owner kernel.OwnerID) (OwnerSettings, error)
	UpdateOwnerSettings(ctx context.Context, owner kernel.OwnerID, patch OwnerSettingsPatch) (OwnerSettings, error)
	RoutingPolicy(ctx context.Context, owner kernel.OwnerID) (domain.RoutingOverrides, error)
	UpdateRoutingPolicy(ctx context.Context, owner kernel.OwnerID,
		update func(cur domain.RoutingOverrides) (domain.RoutingOverrides, error)) (domain.RoutingOverrides, error)
}

// OwnerSettings holds the owner-wide preference fields served by
// /model/settings.
type OwnerSettings struct {
	ManualChannelSwitch bool
	DefaultImageModel   string
	TitleSummaryEnabled bool
	TitleSummaryModel   string
}

// DefaultOwnerSettings returns the owner preference defaults used when no
// model_settings row exists yet.
func DefaultOwnerSettings() OwnerSettings {
	return OwnerSettings{TitleSummaryEnabled: true}
}

// OwnerSettingsPatch updates any non-nil field of OwnerSettings atomically.
type OwnerSettingsPatch struct {
	ManualChannelSwitch *bool
	DefaultImageModel   *string
	TitleSummaryEnabled *bool
	TitleSummaryModel   *string
}

// ChannelModelBinding binds the catalog model with client key Model to a
// channel being stored by ResetChannels; models that are absent are left
// unbound.
type ChannelModelBinding struct {
	Channel  domain.ChannelID
	Model    string
	Upstream string
}

// Settings holds the owner-wide model settings of the old /models and
// /providers routes.
type Settings struct {
	repo SettingsRepo
	opts Config
}

func NewSettings(repo SettingsRepo, opts ...Option) *Settings {
	return &Settings{repo: repo, opts: Collect(opts...)}
}

// ModelByKey and ChannelByKey address rows by client key; both are first
// reads and materialise the owner's defaults.
func (s *Settings) ModelByKey(ctx context.Context, owner kernel.OwnerID, key string) (ModelView, error) {
	var acc ChannelAccess
	var hasAcc bool
	if s.opts.System.ModelGated() && s.opts.System.officialOnly[key] {
		var err error
		if acc, err = s.opts.System.Access(ctx, owner); err != nil {
			return ModelView{}, err
		}
		hasAcc = true
		if err := s.opts.ensureFor(ctx, owner, acc); err != nil {
			return ModelView{}, err
		}
	} else if err := s.opts.ensure(ctx, owner); err != nil {
		return ModelView{}, err
	}
	m, err := s.repo.ModelByKey(ctx, domain.OwnerScope(owner), key)
	if err != nil {
		return ModelView{}, err
	}
	if hasAcc {
		return s.opts.System.projectModelWith(acc, m, s.opts.Bundle())
	}
	return s.opts.System.projectModel(ctx, domain.OwnerScope(owner), m, s.opts.Bundle())
}

func (s *Settings) ChannelByKey(ctx context.Context, owner kernel.OwnerID, key string) (ChannelView, error) {
	if err := s.opts.ensure(ctx, owner); err != nil {
		return ChannelView{}, err
	}
	c, err := s.repo.ChannelByKey(ctx, domain.OwnerScope(owner), key)
	if err != nil {
		return ChannelView{}, err
	}
	return viewOf(c), nil
}

// ChannelOrder is the owner's global channel order by client key, the
// visible deployment channels the owner placed included.
func (s *Settings) ChannelOrder(ctx context.Context, owner kernel.OwnerID) ([]string, error) {
	if err := s.opts.ensure(ctx, owner); err != nil {
		return nil, err
	}
	keys, err := s.opts.System.visibleKeys(ctx, owner)
	if err != nil {
		return nil, err
	}
	return s.repo.ChannelOrder(ctx, owner, keys)
}

// ReorderChannels sets the global channel order; keys must be exactly the
// owner's channels, with any visible deployment channels placed among them.
// A deployment channel left out is unplaced and goes after the owner's
// (old provider_repo.go Reorder).
func (s *Settings) ReorderChannels(ctx context.Context, owner kernel.OwnerID, keys []string) error {
	if err := s.opts.ensure(ctx, owner); err != nil {
		return err
	}
	sysKeys, err := s.opts.System.visibleKeys(ctx, owner)
	if err != nil {
		return err
	}
	return s.repo.SetChannelOrder(ctx, owner, keys, sysKeys)
}

// OfficialChannels lists the visible deployment channels in configuration
// order with where the owner placed each and the grant of each with a balance
// (old OfficialChannels.List); none is an empty list. The owner's balance
// is usage's.
func (s *Settings) OfficialChannels(ctx context.Context, owner kernel.OwnerID) ([]OfficialChannel, error) {
	if len(s.opts.System.entries) == 0 {
		return []OfficialChannel{}, nil
	}
	if err := s.opts.ensure(ctx, owner); err != nil {
		return nil, err
	}
	acc, err := s.opts.System.Access(ctx, owner)
	if err != nil {
		return nil, err
	}
	order, err := s.repo.ChannelOrder(ctx, owner, s.opts.System.visibleKeysOf(acc))
	if err != nil {
		return nil, err
	}
	return s.opts.System.officials(order, s.opts.Clock.Now(), acc), nil
}

// Reserved reports whether key is a deployment channel's, which an
// owner's channel cannot take.
func (s *Settings) Reserved(key string) bool { return s.opts.System.Reserved(key) }

// ReorderModels sets the catalog order; keys must be exactly the owner's
// visible models. Hidden deployment-only models are excluded from validation
// and appended after the visible order inside the transaction.
func (s *Settings) ReorderModels(ctx context.Context, owner kernel.OwnerID, keys []string) error {
	if err := s.opts.ensure(ctx, owner); err != nil {
		return err
	}
	var hidden []string
	if s.opts.Catalog != nil {
		var err error
		if hidden, err = s.opts.Catalog.hiddenModelKeys(ctx, owner); err != nil {
			return err
		}
	}
	return s.repo.ReorderModels(ctx, owner, keys, hidden)
}

// ResetCatalog restores the default catalog (model rows 59, 73, 80).
// Channels are not reset: a default model keeps only the bindings an
// existing model of its key already had. Without deployment defaults the
// default list is empty.
func (s *Settings) ResetCatalog(ctx context.Context, owner kernel.OwnerID) error {
	if s.opts.Refresher != nil {
		s.opts.Refresher.Refresh(ctx)
	}
	var acc ChannelAccess
	if s.opts.System.ModelGated() {
		var err error
		if acc, err = s.opts.System.Access(ctx, owner); err != nil {
			return err
		}
	}
	if err := s.opts.ensureFor(ctx, owner, acc); err != nil {
		return err
	}
	var models []*domain.CatalogModel
	if d := s.opts.Defaults; d != nil {
		var err error
		if models, err = d.modelsFor(domain.OwnerScope(owner), s.opts.System, acc); err != nil {
			return err
		}
	}
	return s.repo.ResetCatalog(ctx, owner, func(existing []*domain.CatalogModel) ([]*domain.CatalogModel, []*domain.CatalogModel, error) {
		return domain.PlanCatalogReset(existing, models)
	})
}

// ResetChannels deletes the owner's channels and keys and stores the
// default channels again, bound to the catalog models of their keys.
func (s *Settings) ResetChannels(ctx context.Context, owner kernel.OwnerID) error {
	if err := s.opts.ensure(ctx, owner); err != nil {
		return err
	}
	var (
		seed  Seed
		binds []ChannelModelBinding
	)
	if d := s.opts.Defaults; d != nil {
		var err error
		if seed, err = d.Build(ctx, owner); err != nil {
			return err
		}
		for _, m := range seed.Models {
			for _, b := range m.Bindings() {
				binds = append(binds, ChannelModelBinding{Channel: b.Channel, Model: m.ClientKey(), Upstream: b.Upstream})
			}
		}
	}
	return s.repo.ResetChannels(ctx, owner, seed.Channels, seed.Placed, binds)
}

// ManualSwitch is the owner's manual_channel_switch preference.
func (s *Settings) ManualSwitch(ctx context.Context, owner kernel.OwnerID) (bool, error) {
	st, err := s.repo.OwnerSettings(ctx, owner)
	if err != nil {
		return false, err
	}
	return st.ManualChannelSwitch, nil
}

func (s *Settings) SetManualSwitch(ctx context.Context, owner kernel.OwnerID, on bool) error {
	_, err := s.repo.UpdateOwnerSettings(ctx, owner, OwnerSettingsPatch{ManualChannelSwitch: &on})
	return err
}

// SetManualSwitchIn is SetManualSwitch inside the caller's tx, so the
// switch commits with the caller's other writes.
func (s *Settings) SetManualSwitchIn(tx store.Tx, owner kernel.OwnerID, on bool) error {
	return s.repo.SetManualSwitchIn(tx, owner, on)
}

// OwnerSettings returns the owner's model preference fields.
func (s *Settings) OwnerSettings(ctx context.Context, owner kernel.OwnerID) (OwnerSettings, error) {
	return s.repo.OwnerSettings(ctx, owner)
}

// OwnerSettingsIn reads the owner's model preference fields inside tx.
func (s *Settings) OwnerSettingsIn(tx store.Tx, owner kernel.OwnerID) (OwnerSettings, error) {
	return s.repo.OwnerSettingsIn(tx, owner)
}

// DefaultImageModel returns the owner's configured global default image model
// key (empty when unset).
func (s *Settings) DefaultImageModel(ctx context.Context, owner kernel.OwnerID) (string, error) {
	st, err := s.repo.OwnerSettings(ctx, owner)
	if err != nil {
		return "", err
	}
	return st.DefaultImageModel, nil
}

// UpdateOwnerSettings validates and applies a non-empty partial patch to the
// owner's model preference fields atomically, canonicalizing model references
// against the owner's catalog and publishing a pref hint when any value changes.
func (s *Settings) UpdateOwnerSettings(ctx context.Context, owner kernel.OwnerID, patch OwnerSettingsPatch) (OwnerSettings, error) {
	if patch.ManualChannelSwitch == nil && patch.DefaultImageModel == nil &&
		patch.TitleSummaryEnabled == nil && patch.TitleSummaryModel == nil {
		return OwnerSettings{}, fmt.Errorf("%w: at least one model setting field is required", ErrInvalid)
	}
	var entries []ModelEntry
	loadCatalog := func() ([]ModelEntry, error) {
		if entries != nil {
			return entries, nil
		}
		if s.opts.Catalog == nil {
			return nil, errors.New("model: catalog not configured on settings service")
		}
		var err error
		entries, err = s.opts.Catalog.List(ctx, owner)
		return entries, err
	}
	if patch.DefaultImageModel != nil {
		trimmed := strings.TrimSpace(*patch.DefaultImageModel)
		canonical := ""
		if trimmed != "" {
			list, err := loadCatalog()
			if err != nil {
				return OwnerSettings{}, err
			}
			canonical, err = validateDefaultImageModel(list, trimmed)
			if err != nil {
				return OwnerSettings{}, err
			}
		}
		patch.DefaultImageModel = &canonical
	}
	if patch.TitleSummaryModel != nil {
		trimmed := strings.TrimSpace(*patch.TitleSummaryModel)
		canonical := ""
		if trimmed != "" {
			list, err := loadCatalog()
			if err != nil {
				return OwnerSettings{}, err
			}
			canonical, err = validateTitleSummaryModel(list, trimmed)
			if err != nil {
				return OwnerSettings{}, err
			}
		}
		patch.TitleSummaryModel = &canonical
	}
	return s.repo.UpdateOwnerSettings(ctx, owner, patch)
}

func validateTitleSummaryModel(entries []ModelEntry, ref string) (string, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return "", nil
	}
	entry := FindModel(entries, trimmed)
	if entry == nil || !entry.Caps.OutputsText() {
		return "", fmt.Errorf("%w: title_summary_model %q is not a text-capable model in catalog", ErrInvalid, trimmed)
	}
	return ModelDisplayKey(entry), nil
}

// RoutingPolicy returns the owner's effective default routing policy.
func (s *Settings) RoutingPolicy(ctx context.Context, owner kernel.OwnerID) (domain.RoutingPolicy, error) {
	ov, err := s.repo.RoutingPolicy(ctx, owner)
	if err != nil {
		return domain.RoutingPolicy{}, err
	}
	return domain.ApplyRoutingOverrides(domain.DefaultRoutingPolicy(), ov), nil
}

// UpdateRoutingPolicy applies a non-empty partial patch to the owner's default
// routing policy and returns the new effective policy.
func (s *Settings) UpdateRoutingPolicy(ctx context.Context, owner kernel.OwnerID, patch domain.RoutingOverrides) (domain.RoutingPolicy, error) {
	if err := domain.ValidateUserRoutingPatch(patch); err != nil {
		return domain.RoutingPolicy{}, err
	}
	next, err := s.repo.UpdateRoutingPolicy(ctx, owner, func(cur domain.RoutingOverrides) (domain.RoutingOverrides, error) {
		return domain.MergeUserRoutingOverrides(cur, patch)
	})
	if err != nil {
		return domain.RoutingPolicy{}, err
	}
	return domain.ApplyRoutingOverrides(domain.DefaultRoutingPolicy(), next), nil
}

// BindingSide addresses a linked model at its version, or the channel
// at its version when Model is empty.
type BindingSide struct {
	Model    domain.ModelID
	Upstream string
	Version  int
}

type BindingEdit struct {
	Channel  domain.ChannelID
	From, To BindingSide
	Formats  domain.FormatSet
}

func (s *Settings) ReplaceBinding(ctx context.Context, owner kernel.OwnerID, edit BindingEdit) error {
	if edit.From.Upstream == "" || edit.To.Upstream == "" {
		return domain.ErrInvalidUpstream
	}
	if edit.From.Model == edit.To.Model && edit.From.Version != edit.To.Version {
		return ErrConflict
	}
	return s.repo.ReplaceBinding(ctx, owner, edit)
}
