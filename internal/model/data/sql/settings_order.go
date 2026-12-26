package sql

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/mochyai/mochy/internal/kernel"
	app "github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// ChannelOrder lists the owner's channel keys: placed channels in stored
// order, then the rest by name. A deployment channel is placed by its
// client key, which is its channel id; only those of system are listed,
// so one no longer configured drops out.
func (r *Settings) ChannelOrder(ctx context.Context, owner kernel.OwnerID, system []string) ([]string, error) {
	var out []string
	err := read(ctx, r.db, func(q query.Q) error {
		args := []any{string(owner)}
		sys := ""
		if len(system) > 0 {
			sys = `UNION ALL SELECT channel_id, pos, '', channel_id FROM model_channel_order
				WHERE owner = ? AND channel_id IN (` + marks(len(system)) + `)`
			args = append(args, string(owner))
			for _, k := range system {
				args = append(args, k)
			}
		}
		rows, err := q.Query(`SELECT k FROM (SELECT c.client_key AS k, o.pos AS pos, c.name AS name, c.id AS id
			FROM model_channels c LEFT JOIN model_channel_order o ON o.owner = c.owner AND o.channel_id = c.id
			WHERE c.owner = ? `+sys+`) t ORDER BY pos IS NULL, pos, name, id`, args...)
		if err != nil {
			return err
		}
		out, err = scanStrings(rows)
		return err
	})
	return out, err
}

func marks(n int) string { return strings.TrimSuffix(strings.Repeat("?, ", n), ", ") }

func scanStrings(rows query.Rows) ([]string, error) {
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// keyIDs maps the client keys of the owner's rows in table to their ids.
func keyIDs(q query.Q, table string, owner kernel.OwnerID) (map[string]string, []string, error) {
	order := ""
	if table == "model_catalog" {
		order = " ORDER BY position, name, id"
	}
	rows, err := q.Query(`SELECT client_key, id FROM `+table+` WHERE owner = ?`+order, string(owner))
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	ids := map[string]string{}
	var keys []string
	for rows.Next() {
		var k, id string
		if err := rows.Scan(&k, &id); err != nil {
			return nil, nil, err
		}
		ids[k] = id
		keys = append(keys, k)
	}
	return ids, keys, rows.Err()
}

// reorder writes keys' positions with set when keys are exactly the
// owner's non-hidden rows of table plus any of system, each once; otherwise it
// changes nothing. Hidden rows keep their relative stored order after keys.
// A key of system is its own id. clear runs first, when it is not nil.
func (r *Settings) reorder(ctx context.Context, table string, owner kernel.OwnerID, keys, system, hidden []string,
	clear func(tx store.Tx) error, set func(tx store.Tx, pos int, id string) error) error {
	return write(ctx, r.db, func(tx store.Tx) error {
		if err := lockOwner(tx, r.db.Engine(), string(owner)); err != nil {
			return err
		}
		ids, have, err := keyIDs(query.Of(tx), table, owner)
		if err != nil {
			return err
		}
		var visible, kept []string
		if len(hidden) == 0 {
			visible = have
		} else {
			visible = make([]string, 0, len(have))
			for _, k := range have {
				if slices.Contains(hidden, k) {
					kept = append(kept, k)
				} else {
					visible = append(visible, k)
				}
			}
		}
		var own, placed []string
		for _, k := range keys {
			if slices.Contains(system, k) {
				placed = append(placed, k)
				ids[k] = k
			} else {
				own = append(own, k)
			}
		}
		if !domain.CheckPermutation(visible, own) || len(slices.Compact(slices.Sorted(slices.Values(placed)))) != len(placed) {
			return fmt.Errorf("%w: order must list each of the %d ids exactly once", app.ErrInvalid, len(visible))
		}
		if clear != nil {
			if err := clear(tx); err != nil {
				return err
			}
		}
		for i, k := range keys {
			if err := set(tx, i, ids[k]); err != nil {
				return err
			}
		}
		for i, k := range kept {
			if err := set(tx, len(keys)+i, ids[k]); err != nil {
				return err
			}
		}
		return nil
	})
}

// SetChannelOrder replaces the owner's stored channel order; system are the
// deployment channels' keys, which keys may place.
func (r *Settings) SetChannelOrder(ctx context.Context, owner kernel.OwnerID, keys, system []string) error {
	clear := func(tx store.Tx) error {
		_, err := query.Of(tx).Exec(`DELETE FROM model_channel_order WHERE owner = ?`, string(owner))
		return err
	}
	return r.reorder(ctx, "model_channels", owner, keys, system, nil, clear, func(tx store.Tx, pos int, id string) error {
		_, err := query.Of(tx).Exec(`INSERT INTO model_channel_order (owner, channel_id, pos) VALUES (?, ?, ?)`,
			string(owner), id, pos)
		return err
	})
}

// ReorderModels sets catalog positions; the position is listing order,
// not model state, so versions stay. Hidden deployment-only models are
// excluded from the permutation check and appended after the visible order
// preserving their existing relative order.
func (r *Settings) ReorderModels(ctx context.Context, owner kernel.OwnerID, keys, hidden []string) error {
	return r.reorder(ctx, "model_catalog", owner, keys, nil, hidden, nil, func(tx store.Tx, pos int, id string) error {
		_, err := query.Of(tx).Exec(`UPDATE model_catalog SET position = ? WHERE id = ?`, pos, id)
		return err
	})
}
