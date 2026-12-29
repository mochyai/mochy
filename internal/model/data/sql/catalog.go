package sql

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/mochyai/mochy/internal/kernel"
	app "github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// Catalog implements app.CatalogRepo. Bindings live in model_bindings, one
// row per position.
type Catalog struct{ db store.DB }

var _ app.CatalogRepo = (*Catalog)(nil)

func NewCatalog(db store.DB) *Catalog { return &Catalog{db: db} }

func (r *Catalog) Get(ctx context.Context, scope domain.Scope, id domain.ModelID) (*domain.CatalogModel, error) {
	return r.one(ctx, "id = ? AND owner = ?", id, ownerCol(scope))
}

func (r *Catalog) GetByKey(ctx context.Context, scope domain.Scope, key string) (*domain.CatalogModel, error) {
	return r.one(ctx, "client_key = ? AND owner = ?", domain.ModelID(key), ownerCol(scope))
}

func (r *Catalog) GetVisible(ctx context.Context, owner kernel.OwnerID, id domain.ModelID) (*domain.CatalogModel, error) {
	return r.one(ctx, "id = ? AND owner IN (?, '')", id, string(owner))
}

func (r *Catalog) one(ctx context.Context, where string, id domain.ModelID, owner string) (*domain.CatalogModel, error) {
	var s domain.CatalogModelSnapshot
	err := read(ctx, r.db, func(q query.Q) error {
		var err error
		s, err = loadModel(q, id, where, string(id), owner)
		return err
	})
	if err != nil {
		return nil, err
	}
	return domain.RestoreCatalogModel(s), nil
}

func (r *Catalog) Save(ctx context.Context, m *domain.CatalogModel) error {
	s := m.Snapshot()
	var checks []domain.BindingFormatsChecked
	for _, ev := range m.Events() {
		if chk, ok := ev.(domain.BindingFormatsChecked); ok {
			checks = append(checks, chk)
		}
	}
	err := write(ctx, r.db, func(tx store.Tx) error {
		if err := lockOwner(tx, r.db.Engine(), ownerCol(s.Scope)); err != nil {
			return err
		}
		if err := checkBindingFormats(tx, r.db.Engine(), s.Scope, checks); err != nil {
			return err
		}
		if s.Version == 0 {
			return insertModel(tx, s, 1)
		}
		return updateModel(tx, s)
	})
	if err != nil {
		return err
	}
	m.MarkSaved()
	return nil
}

// checkBindingFormats locks and re-reads each referenced channel's formats in
// the save transaction before locking the model row (matching Channels.Save's
// channel-then-model lock order) so a concurrent channel format narrowing
// cannot be bypassed on retry or commit.
func checkBindingFormats(tx store.Tx, engine store.Engine, scope domain.Scope, checks []domain.BindingFormatsChecked) error {
	if len(checks) == 0 {
		return nil
	}
	sorted := slices.Clone(checks)
	slices.SortFunc(sorted, func(a, b domain.BindingFormatsChecked) int {
		return cmp.Compare(a.Channel, b.Channel)
	})
	for _, chk := range sorted {
		if err := checkChannelFormats(query.Of(tx), scope, chk.Channel, chk.Formats, query.Pick(engine, " FOR SHARE", "")); err != nil {
			return err
		}
	}
	return nil
}

func checkChannelFormats(q query.Q, scope domain.Scope, ch domain.ChannelID, fs domain.FormatSet, lock string) error {
	var raw string
	if err := q.QueryRow(`SELECT formats FROM model_channels WHERE id = ? AND owner = ?`+lock, string(ch), ownerCol(scope)).Scan(&raw); err != nil {
		return notFound(err, "channel", ch)
	}
	var formats []domain.Format
	if err := json.Unmarshal([]byte(raw), &formats); err != nil {
		return err
	}
	if !fs.SubsetOf(formats) {
		return domain.ErrBindingFormatsNotSubset
	}
	return nil
}

// updateModel is a version CAS of the row and its bindings.
func updateModel(tx store.Tx, s domain.CatalogModelSnapshot) error {
	caps, err := encodeCaps(s.Caps)
	if err != nil {
		return err
	}
	prio, err := encodePriority(s.Priority)
	if err != nil {
		return err
	}
	res, err := query.Of(tx).Exec(`UPDATE model_catalog SET name = ?, caps = ?, context_window = ?, max_output = ?, compaction_threshold = ?, compaction_mode = ?, reference_model = ?, instructions = ?, priority = ?, description = ?, user_created = ?,
		version = ? WHERE id = ? AND owner = ? AND version = ?`,
		s.Name, caps, s.Caps.Limits.ContextWindow, s.Caps.Limits.MaxOutput, s.CompactionThreshold, string(s.CompactionMode), s.ReferenceModel, s.Instructions, prio, s.Description, boolInt(s.UserCreated), s.Version+1, string(s.ID), ownerCol(s.Scope), s.Version)
	if err := cas(res, err, "catalog model", s.ID); err != nil {
		return err
	}
	return writeBindings(tx, s.ID, s.Bindings)
}

// Delete succeeds when no row of scope exists and conflicts on a stale
// version; the model's bindings stay on their channels as unlinked ids.
// Acquires lockOwner then bound channels in sorted ID order before locking
// model_catalog to match Catalog.Save, Channels.Save, and ResetChannels.
func (r *Catalog) Delete(ctx context.Context, scope domain.Scope, id domain.ModelID, version int) error {
	return write(ctx, r.db, func(tx store.Tx) error {
		if err := lockOwner(tx, r.db.Engine(), ownerCol(scope)); err != nil {
			return err
		}
		if err := lockModelChannels(tx, r.db.Engine(), id); err != nil {
			return err
		}
		res, err := query.Of(tx).Exec(`DELETE FROM model_catalog WHERE id = ? AND owner = ? AND version = ?`,
			string(id), ownerCol(scope), version)
		err = cas(res, err, "catalog model", id)
		if errors.Is(err, app.ErrConflict) {
			var n int64
			if err := query.Of(tx).QueryRow(`SELECT count(*) FROM model_catalog WHERE id = ? AND owner = ?`,
				string(id), ownerCol(scope)).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return nil
			}
			return err
		}
		if err != nil {
			return err
		}
		return unlinkBindings(tx, id)
	})
}

// lockModelChannels locks every channel bound to id in ascending ID order on PG
// so Catalog.Delete never locks model_catalog before model_channels.
func lockModelChannels(tx store.Tx, engine store.Engine, id domain.ModelID) error {
	if engine != store.EnginePG {
		return nil
	}
	rows, err := query.Of(tx).Query(`SELECT id FROM model_channels
		WHERE id IN (SELECT DISTINCT channel_id FROM model_bindings WHERE model_id = ?)
		ORDER BY id FOR UPDATE`, string(id))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var chID string
		if err := rows.Scan(&chID); err != nil {
			return err
		}
	}
	return rows.Err()
}

// unlinkBindings turns the deleted model's bindings into unlinked ids of
// their channels with their formats (main #154, old modelRepo.Delete); an
// id a channel already keeps unlinked stays as it was. Each such channel's
// version moves, so a channel save read before the delete conflicts
// instead of dropping the new ids.
func unlinkBindings(tx store.Tx, id domain.ModelID) error {
	if _, err := query.Of(tx).Exec(`INSERT INTO model_unlinked (channel_id, upstream, formats)
		SELECT channel_id, upstream, formats FROM model_bindings WHERE model_id = ? ORDER BY pos
		ON CONFLICT DO NOTHING`, string(id)); err != nil {
		return err
	}
	if _, err := query.Of(tx).Exec(`UPDATE model_channels SET version = version + 1
		WHERE id IN (SELECT channel_id FROM model_bindings WHERE model_id = ?)`, string(id)); err != nil {
		return err
	}
	_, err := query.Of(tx).Exec(`DELETE FROM model_bindings WHERE model_id = ?`, string(id))
	return err
}
