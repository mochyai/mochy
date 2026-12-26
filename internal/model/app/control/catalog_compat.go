package control

import (
	"context"
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/model/domain"
)

// UndeclaredCaps are the capabilities of a model created without any: no
// declared input (so every modality is accepted), text out, thinking that
// follows the family of its client key, and the given context window (0 means
// unknown; max output stays 0 until probed or explicitly declared).
func UndeclaredCaps(key string, window int) domain.Capabilities {
	return domain.Capabilities{
		Modalities: domain.Modalities{Out: []domain.Modality{domain.ModalityText}},
		Limits:     domain.Limits{ContextWindow: max(window, 0)},
	}
}

// invalid wraps a domain validation error so it also reads as ErrInvalid.
func invalid(err error) error {
	if err == nil || errors.Is(err, ErrInvalid) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrInvalid, err)
}

func newKeyedModel(scope domain.Scope, key, name string, window, maxOutput, compaction int, mode domain.CompactionMode, caps domain.Capabilities) (*domain.CatalogModel, error) {
	if key == "" || name == "" {
		return nil, fmt.Errorf("%w: id and name are required", ErrInvalid)
	}
	w, mo := window, maxOutput
	if w == 0 {
		w = caps.Limits.ContextWindow
	}
	if mo == 0 {
		mo = caps.Limits.MaxOutput
	}
	if caps.Limits == (domain.Limits{}) {
		t, mod, st, img := caps.Thinking, caps.Modalities, caps.SupportsTools, caps.Image
		caps = UndeclaredCaps(key, 0)
		caps.Thinking = t
		if len(mod.In) > 0 {
			caps.Modalities.In = mod.In
		}
		if len(mod.Out) > 0 {
			caps.Modalities.Out = mod.Out
		}
		caps.SupportsTools = st
		caps.Image = img
	} else {
		caps.Limits = domain.Limits{}
	}
	m, err := domain.NewCatalogModel(domain.ModelID(MintID("mdl")), scope, name, caps)
	if err != nil {
		return nil, invalid(err)
	}
	var modePtr *domain.CompactionMode
	if mode != "" {
		modePtr = &mode
	}
	for _, f := range []func() error{
		func() error { return m.SetClientKey(key) },
		func() error { return m.SetContextLimits(&w, &mo, &compaction, modePtr) },
	} {
		if err := f(); err != nil {
			return nil, invalid(err)
		}
	}
	return m, nil
}

// CreateModelInput is a catalog model addressed by a client key. Caps
// zero means undeclared.
type CreateModelInput struct {
	Scope               domain.Scope
	Key, Name           string
	Description         string
	ContextWindow       int
	MaxOutput           int
	CompactionThreshold int
	CompactionMode      domain.CompactionMode
	ReferenceModel      string
	Instructions        string
	Priority            domain.Priority
	Caps                domain.Capabilities
}

// CreateModel creates a keyed catalog model (code:model#74): key and name
// are required, a negative window is ErrInvalid and a key the owner
// already uses is ErrConflict. A hidden deployment-only seed row is claimed
// in place as owner-created so callers can add personal BYOK models without
// probing hidden deployment models.
func (s *Catalog) CreateModel(ctx context.Context, in CreateModelInput) (ModelView, error) {
	if err := s.opts.ensure(ctx, in.Scope.Owner()); err != nil {
		return ModelView{}, err
	}
	m, err := newKeyedModel(in.Scope, in.Key, in.Name, in.ContextWindow, in.MaxOutput, in.CompactionThreshold, in.CompactionMode, in.Caps)
	if err != nil {
		return ModelView{}, err
	}
	m.SetDescription(in.Description)
	if in.ReferenceModel != "" {
		m.SetReferenceModel(in.ReferenceModel)
	}
	if in.Instructions != "" {
		m.SetInstructions(in.Instructions)
	}
	m.SetPriority(in.Priority)
	if !in.Scope.IsSystem() {
		m.MarkUserCreated()
	}
	err = s.models.Save(ctx, m)
	if errors.Is(err, ErrConflict) && !in.Scope.IsSystem() && s.opts.System.ModelGated() {
		existing, kerr := s.models.GetByKey(ctx, in.Scope, in.Key)
		if kerr == nil && !existing.Personal() {
			if visErr := s.opts.System.requireModelVisible(ctx, in.Scope.Owner(), existing); errors.Is(visErr, ErrNotFound) {
				if cerr := existing.ClaimAsUserCreated(m); cerr != nil {
					return ModelView{}, invalid(cerr)
				}
				if serr := s.models.Save(ctx, existing); serr != nil {
					return ModelView{}, serr
				}
				return s.opts.System.projectModel(ctx, in.Scope, existing, s.opts.Bundle())
			} else if visErr != nil {
				return ModelView{}, visErr
			}
		}
	}
	if err != nil {
		return ModelView{}, err
	}
	return s.opts.System.projectModel(ctx, in.Scope, m, s.opts.Bundle())
}

// UpdateModelInput changes only the fields that are set. ContextWindow 0
// clears the window; a negative one is ErrInvalid.
type UpdateModelInput struct {
	Scope               domain.Scope
	ID                  domain.ModelID
	Version             int
	Name                *string
	Description         *string
	ContextWindow       *int
	MaxOutput           *int
	CompactionThreshold *int
	CompactionMode      *domain.CompactionMode
	ReferenceModel      *string
	Instructions        *string
	PriorityEnabled     *bool
	PriorityOrder       *[]domain.BindingRef
	// Thinking replaces the stored ladder; the rest of the stored
	// capabilities stay as declared, the registry overlay unwritten.
	Thinking *domain.ThinkingSupport
}

func (s *Catalog) UpdateModel(ctx context.Context, in UpdateModelInput) (ModelView, error) {
	return s.apply(ctx, in.Scope, in.ID, in.Version, func(m *domain.CatalogModel) error {
		if in.Name != nil {
			m.Rename(*in.Name)
		}
		if in.Description != nil {
			m.SetDescription(*in.Description)
		}
		if in.ContextWindow != nil || in.MaxOutput != nil || in.CompactionThreshold != nil || in.CompactionMode != nil {
			if err := m.SetContextLimits(in.ContextWindow, in.MaxOutput, in.CompactionThreshold, in.CompactionMode); err != nil {
				return invalid(err)
			}
		}
		if in.ReferenceModel != nil {
			m.SetReferenceModel(*in.ReferenceModel)
		}
		if in.Instructions != nil {
			m.SetInstructions(*in.Instructions)
		}
		if in.PriorityEnabled != nil || in.PriorityOrder != nil {
			p := m.Priority()
			if in.PriorityEnabled != nil {
				p.Enabled = *in.PriorityEnabled
			}
			if in.PriorityOrder != nil {
				p.Order = *in.PriorityOrder
			}
			m.SetPriority(p)
		}
		if in.Thinking != nil {
			caps := m.Capabilities()
			caps.Thinking = *in.Thinking
			return m.SetCapabilities(caps)
		}
		return nil
	})
}

// BindUpstream binds ch under upstream through the format subset fs; the
// channel may already serve the model under another upstream name.
func (s *Catalog) BindUpstream(ctx context.Context, scope domain.Scope, id domain.ModelID, version int,
	b domain.ModelBinding) (ModelView, error) {
	return s.apply(ctx, scope, id, version, func(m *domain.CatalogModel) error {
		c, err := s.channels.Get(ctx, scope, b.Channel)
		if err != nil {
			return err
		}
		return m.Bind(b, c.Scope(), c.Formats()...)
	})
}

// UnbindUpstream removes one binding and keeps the channel's others.
func (s *Catalog) UnbindUpstream(ctx context.Context, scope domain.Scope, id domain.ModelID, version int,
	ref domain.BindingRef) (ModelView, error) {
	return s.apply(ctx, scope, id, version, func(m *domain.CatalogModel) error { return m.UnbindUpstream(ref) })
}

func (s *Catalog) SetBindingFormats(ctx context.Context, scope domain.Scope, id domain.ModelID, version int,
	ref domain.BindingRef, fs []domain.Format) (ModelView, error) {
	set, err := domain.NewFormatSet(fs)
	if err != nil {
		return ModelView{}, err
	}
	return s.apply(ctx, scope, id, version, func(m *domain.CatalogModel) error {
		c, err := s.channels.Get(ctx, scope, ref.Channel)
		if err != nil {
			return err
		}
		return m.SetBindingFormats(ref, set, c.Formats()...)
	})
}

// FindModel resolves a catalog id first, then a client key, then a name.
func FindModel(entries []ModelEntry, s string) *ModelEntry {
	for _, match := range []func(ModelEntry) bool{
		func(e ModelEntry) bool { return string(e.ID) == s },
		func(e ModelEntry) bool { return e.Key == s },
		func(e ModelEntry) bool { return e.Name == s },
	} {
		for i := range entries {
			if match(entries[i]) {
				return &entries[i]
			}
		}
	}
	return nil
}
