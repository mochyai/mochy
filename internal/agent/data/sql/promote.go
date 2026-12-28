package sql

import (
	"context"

	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// Promote writes updated over its base at baseVersion and deletes the
// draft at draftVersion in one transaction; either CAS failing rolls both
// back. updated carries the draft's whole Spec, so the base row the CAS
// replaces lends it only its place.
func (s *Store) Promote(ctx context.Context, updated domain.Preset, baseVersion int64, owner kernel.OwnerID, tree kernel.TreeID, draftVersion int64) (domain.Preset, error) {
	var stored domain.Preset
	err := s.write(ctx, func(tx store.Tx) error {
		stored = domain.Preset{}
		if err := s.endDraft(tx, owner, tree, draftVersion); err != nil {
			return err
		}
		var err error
		stored, err = s.editPreset(tx, updated.Owner(), updated.ID(), baseVersion, func(domain.Preset) (domain.Preset, error) {
			return updated, nil
		})
		return err
	})
	return stored, err
}

// SaveAs creates created and deletes the draft at draftVersion in one
// transaction. The same id with the same Spec returns the stored preset.
func (s *Store) SaveAs(ctx context.Context, created domain.Preset, owner kernel.OwnerID, tree kernel.TreeID, draftVersion int64) (domain.Preset, error) {
	var stored domain.Preset
	err := s.write(ctx, func(tx store.Tx) error {
		if err := s.endDraft(tx, owner, tree, draftVersion); err != nil {
			return err
		}
		var err error
		stored, err = s.insertPreset(tx, created)
		return err
	})
	return stored, err
}

func (s *Store) endDraft(tx store.Tx, owner kernel.OwnerID, tree kernel.TreeID, draftVersion int64) error {
	if err := deleteDraft(tx, owner, tree, draftVersion); err != nil {
		return err
	}
	return publish(s.db.Hints(), tx, kernel.PrefHint{Owner: owner, Topic: topicDraft, Tree: tree})
}
