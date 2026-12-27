package sql

import (
	"context"
	"errors"

	"github.com/mochyai/mochy/internal/kernel"
	app "github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// ownerModels loads the owner's catalog models in position order in one statement.
func ownerModels(q query.Q, owner kernel.OwnerID) ([]*domain.CatalogModel, error) {
	snaps, err := loadModels(q, "m.owner = ?", string(owner))
	if err != nil {
		return nil, err
	}
	out := make([]*domain.CatalogModel, len(snaps))
	for i, s := range snaps {
		out[i] = domain.RestoreCatalogModel(s)
	}
	return out, nil
}

// ResetCatalog applies plan to the owner's models in one transaction.
func (r *Settings) ResetCatalog(ctx context.Context, owner kernel.OwnerID,
	plan func([]*domain.CatalogModel) ([]*domain.CatalogModel, []*domain.CatalogModel, error)) error {
	return write(ctx, r.db, func(tx store.Tx) error {
		if err := lockOwner(tx, r.db.Engine(), string(owner)); err != nil {
			return err
		}
		existing, err := ownerModels(query.Of(tx), owner)
		if err != nil {
			return err
		}
		keep, drop, err := plan(existing)
		if err != nil {
			return err
		}
		for _, m := range drop {
			if _, err := query.Of(tx).Exec(`DELETE FROM model_catalog WHERE id = ?`, string(m.ID())); err != nil {
				return err
			}
			if _, err := query.Of(tx).Exec(`DELETE FROM model_bindings WHERE model_id = ?`, string(m.ID())); err != nil {
				return err
			}
		}
		for i, m := range keep {
			s := m.Snapshot()
			if s.Version == 0 {
				err = insertModel(tx, s, 1)
			} else {
				err = updateModel(tx, s)
			}
			if err != nil {
				return err
			}
			if _, err := query.Of(tx).Exec(`UPDATE model_catalog SET position = ? WHERE id = ?`, i, string(s.ID)); err != nil {
				return err
			}
		}
		return nil
	})
}

// ResetChannels replaces the owner's channels in one transaction.
func (r *Settings) ResetChannels(ctx context.Context, owner kernel.OwnerID, chans []*domain.Channel,
	placed []domain.ChannelID, binds []app.ChannelModelBinding) error {
	return write(ctx, r.db, func(tx store.Tx) error {
		if err := lockOwner(tx, r.db.Engine(), string(owner)); err != nil {
			return err
		}
		if r.db.Engine() == store.EnginePG {
			rows, err := query.Of(tx).Query(`SELECT id FROM model_channels WHERE owner = ? ORDER BY id FOR UPDATE`, string(owner))
			if err != nil {
				return err
			}
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					_ = rows.Close()
					return err
				}
			}
			if err := errors.Join(rows.Err(), rows.Close()); err != nil {
				return err
			}
		}
		sub := `channel_id IN (SELECT id FROM model_channels WHERE owner = ?)`
		if err := dropChannelRefs(tx, sub, string(owner)); err != nil {
			return err
		}
		if _, err := query.Of(tx).Exec(`DELETE FROM model_channels WHERE owner = ?`, string(owner)); err != nil {
			return err
		}
		// The deployment channels go back after the defaults (old ResetRow).
		if _, err := query.Of(tx).Exec(`DELETE FROM model_channel_order WHERE owner = ?`, string(owner)); err != nil {
			return err
		}
		if err := insertChannels(tx, owner, chans, placed); err != nil {
			return err
		}
		for _, b := range binds {
			if err := appendBinding(tx, owner, b); err != nil {
				return err
			}
		}
		return nil
	})
}

// appendBinding binds the owner's model of key b.Model at the lowest
// priority; an absent model is left alone. The version moves first, so
// the row lock orders it with other writers of the model's bindings.
func appendBinding(tx store.Tx, owner kernel.OwnerID, b app.ChannelModelBinding) error {
	var id string
	err := query.Of(tx).QueryRow(`SELECT id FROM model_catalog WHERE owner = ? AND client_key = ?`, string(owner), b.Model).Scan(&id)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := query.Of(tx).Exec(`UPDATE model_catalog SET version = version + 1 WHERE id = ?`, id); err != nil {
		return err
	}
	_, err = query.Of(tx).Exec(`INSERT INTO model_bindings (model_id, pos, channel_id, upstream, formats)
		SELECT ?, COALESCE(MAX(pos) + 1, 0), ?, ?, 0 FROM model_bindings WHERE model_id = ?`,
		id, string(b.Channel), b.Upstream, id)
	return err
}
