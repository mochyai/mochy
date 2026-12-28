package app

import (
	"context"
	"errors"

	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// readDraft reads a tree's draft at draftVersion. A missing draft, as after
// a committed promote or save-as, is ErrDraftNotFound.
func readDraft(ctx context.Context, a txRepos, owner kernel.OwnerID, tree kernel.TreeID, draftVersion int64) (domain.Draft, error) {
	var d *domain.Draft
	err := a.do(ctx, func(r Repos) error {
		var err error
		d, err = r.Drafts.Get(owner, tree)
		return err
	})
	switch {
	case err != nil:
		return domain.Draft{}, err
	case d == nil:
		return domain.Draft{}, domain.ErrDraftNotFound
	case d.Version() != draftVersion:
		return domain.Draft{}, domain.ErrConflict
	}
	return *d, nil
}

// PromoteDraft writes a draft back into its user base preset and deletes
// the draft. A retry after commit gets ErrDraftNotFound.
type PromoteDraft struct {
	tx         txRepos
	presets    Presets
	promotions Promotions
}

func NewPromoteDraft(t store.Transactor, b Binder, p Presets, pr Promotions) *PromoteDraft {
	return &PromoteDraft{tx: txRepos{t: t, b: b}, presets: p, promotions: pr}
}

func (u *PromoteDraft) Do(ctx context.Context, p kernel.Principal, tree kernel.TreeID, draftVersion int64) (domain.PresetView, error) {
	d, err := readDraft(ctx, u.tx, p.Owner, tree, draftVersion)
	if err != nil {
		return domain.PresetView{}, err
	}
	var base *domain.Preset
	if d.Base().Kind == domain.RefUser {
		b, err := u.presets.Get(ctx, p.Owner, d.Base().ID)
		switch {
		case err == nil:
			base = &b
		case !errors.Is(err, domain.ErrPresetNotFound):
			return domain.PresetView{}, err
		}
	}
	updated, err := domain.PromoteDraft(d, base)
	if err != nil {
		return domain.PresetView{}, err
	}
	stored, err := u.promotions.Promote(ctx, updated, d.Base().Version, p.Owner, tree, draftVersion)
	if err != nil {
		return domain.PresetView{}, err
	}
	return stored.View(), nil
}

// SaveDraftAsInput names the new preset; ID is client-generated so a retry
// with the same id and Spec returns the stored preset.
type SaveDraftAsInput struct {
	Tree         kernel.TreeID
	DraftVersion int64
	ID           domain.PresetID
	Name         string
}

// SaveAsStore commits a save-as and reads back the preset a committed one
// left behind, which is the only replay evidence once the draft is gone.
type SaveAsStore interface {
	Promotions
	Get(ctx context.Context, owner kernel.OwnerID, id domain.PresetID) (domain.Preset, error)
}

// SaveDraftAs creates a new user preset from a draft and deletes the draft.
type SaveDraftAs struct {
	tx    txRepos
	store SaveAsStore
}

func NewSaveDraftAs(t store.Transactor, b Binder, s SaveAsStore) *SaveDraftAs {
	return &SaveDraftAs{tx: txRepos{t: t, b: b}, store: s}
}

func (u *SaveDraftAs) Do(ctx context.Context, p kernel.Principal, in SaveDraftAsInput) (domain.PresetView, error) {
	d, err := readDraft(ctx, u.tx, p.Owner, in.Tree, in.DraftVersion)
	if errors.Is(err, domain.ErrDraftNotFound) {
		return u.replay(ctx, p.Owner, in, err)
	}
	if err != nil {
		return domain.PresetView{}, err
	}
	spec := d.Spec()
	spec.Name = in.Name
	created, _, err := domain.NewPreset(p.Owner, in.ID, spec)
	if err != nil {
		return domain.PresetView{}, err
	}
	stored, err := u.store.SaveAs(ctx, created, p.Owner, in.Tree, in.DraftVersion)
	if err != nil {
		return domain.PresetView{}, err
	}
	return stored.View(), nil
}

// replay answers a retry whose draft a committed save-as already deleted.
// The draft's Spec is gone with it, so the client-generated id plus the
// requested name identify the original request; another name is ErrConflict.
func (u *SaveDraftAs) replay(ctx context.Context, owner kernel.OwnerID, in SaveDraftAsInput, notFound error) (domain.PresetView, error) {
	if err := domain.ValidateUserPresetID(in.ID); err != nil {
		return domain.PresetView{}, err
	}
	stored, err := u.store.Get(ctx, owner, in.ID)
	switch {
	case errors.Is(err, domain.ErrPresetNotFound):
		return domain.PresetView{}, notFound
	case err != nil:
		return domain.PresetView{}, err
	case stored.Spec().Name != in.Name:
		return domain.PresetView{}, domain.ErrConflict
	}
	return stored.View(), nil
}
