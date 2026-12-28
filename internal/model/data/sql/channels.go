package sql

import (
	"context"
	"iter"

	"github.com/mochyai/mochy/internal/kernel"
	app "github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// sealedBatch is the number of sealed keys one SealedKeys read returns.
const sealedBatch = 200

const channelCols = `id, owner, name, base_url, format, params, loc_kind, machine_id,
	key_kind, key_id, key_payload, key_hint, state, client_key, formats, inline_images, endpoints, routing_policy, balance_adapter, version`

// Channels implements app.ChannelRepo.
type Channels struct{ db store.DB }

var _ app.ChannelRepo = (*Channels)(nil)

func NewChannels(db store.DB) *Channels { return &Channels{db: db} }

func (r *Channels) Get(ctx context.Context, scope domain.Scope, id domain.ChannelID) (*domain.Channel, error) {
	return r.one(ctx, "id = ? AND owner = ?", id, ownerCol(scope))
}

func (r *Channels) GetVisible(ctx context.Context, owner kernel.OwnerID, id domain.ChannelID) (*domain.Channel, error) {
	return r.one(ctx, "id = ? AND owner IN (?, '')", id, string(owner))
}

func (r *Channels) one(ctx context.Context, where string, id domain.ChannelID, owner string) (*domain.Channel, error) {
	var s domain.ChannelSnapshot
	err := read(ctx, r.db, func(q query.Q) error {
		var err error
		if s, err = scanChannel(q.QueryRow(`SELECT `+channelCols+` FROM model_channels WHERE `+where, id, owner)); err != nil {
			return err
		}
		return withUnlinked(q, []*domain.ChannelSnapshot{&s})
	})
	if err != nil {
		return nil, notFound(err, "channel", id)
	}
	return domain.RestoreChannel(s), nil
}

func (r *Channels) List(ctx context.Context, scope domain.Scope) ([]*domain.Channel, error) {
	var snaps []*domain.ChannelSnapshot
	err := read(ctx, r.db, func(q query.Q) error {
		rows, err := q.Query(`SELECT `+channelCols+` FROM model_channels WHERE owner = ? ORDER BY name, id`, ownerCol(scope))
		if err != nil {
			return err
		}
		for rows.Next() {
			s, err := scanChannel(rows)
			if err != nil {
				rows.Close()
				return err
			}
			snaps = append(snaps, &s)
		}
		err = rows.Err()
		if cerr := rows.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		return withUnlinked(q, snaps)
	})
	if err != nil {
		return nil, err
	}
	out := make([]*domain.Channel, len(snaps))
	for i, s := range snaps {
		out[i] = domain.RestoreChannel(*s)
	}
	return out, nil
}

// SealedKeys pages by id, one short read per batch.
func (r *Channels) SealedKeys(ctx context.Context) iter.Seq2[app.SealedKey, error] {
	return func(yield func(app.SealedKey, error) bool) {
		after := ""
		for {
			batch, err := r.sealedAfter(ctx, after)
			if err != nil {
				yield(app.SealedKey{}, err)
				return
			}
			for _, k := range batch {
				if !yield(k, nil) {
					return
				}
			}
			if len(batch) < sealedBatch {
				return
			}
			after = string(batch[len(batch)-1].Binding.ChannelID)
		}
	}
}

func (r *Channels) sealedAfter(ctx context.Context, after string) ([]app.SealedKey, error) {
	var out []app.SealedKey
	err := read(ctx, r.db, func(q query.Q) error {
		rows, err := q.Query(`SELECT id, owner, key_id, key_payload FROM model_channels
			WHERE key_kind = ? AND id > ? ORDER BY id LIMIT ?`, string(domain.RefSealed), after, sealedBatch)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, owner, keyID string
			var payload []byte
			if err := rows.Scan(&id, &owner, &keyID, &payload); err != nil {
				return err
			}
			out = append(out, app.SealedKey{
				Binding: domain.Binding{ChannelID: domain.ChannelID(id), Owner: kernel.OwnerID(owner)},
				Ref:     domain.CredentialRef{Kind: domain.RefSealed, KeyID: keyID, Payload: payload},
			})
		}
		return rows.Err()
	})
	return out, err
}

// SetBalanceAdapter caches a custom channel's detected balance adapter without
// advancing version. Matching version and an empty balance_adapter ensures a
// concurrent endpoint/location/key edit or earlier pin is never overwritten.
func (r *Channels) SetBalanceAdapter(ctx context.Context, scope domain.Scope, id domain.ChannelID, version int, adapter string) error {
	return write(ctx, r.db, func(tx store.Tx) error {
		_, err := query.Of(tx).Exec(
			`UPDATE model_channels SET balance_adapter = ? WHERE id = ? AND owner = ? AND version = ? AND balance_adapter = ''`,
			adapter, string(id), ownerCol(scope), version,
		)
		return err
	})
}
