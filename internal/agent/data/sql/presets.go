package sql

import (
	"context"
	"errors"
	"time"

	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

func (s *Store) read(ctx context.Context, fn func(q query.Q) error) error {
	return s.db.Read(ctx, func(_ context.Context, rh store.Snapshot) error {
		q := query.Of(rh)
		return fn(q)
	})
}

func (s *Store) write(ctx context.Context, fn func(tx store.Tx) error) error {
	return s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error { return fn(tx) })
}

func (s *Store) Get(ctx context.Context, owner kernel.OwnerID, id domain.PresetID) (domain.Preset, error) {
	var p domain.Preset
	err := s.read(ctx, func(q query.Q) error {
		var err error
		p, err = getPreset(q, owner, id)
		return err
	})
	return p, err
}

func (s *Store) List(ctx context.Context, owner kernel.OwnerID) ([]domain.Preset, error) {
	var out []domain.Preset
	err := s.db.Read(ctx, func(_ context.Context, rh store.Snapshot) error {
		var err error
		out, err = s.ListAt(rh, owner)
		return err
	})
	return out, err
}

// ListAt lists owner's presets in list order on the caller's snapshot
// without opening a new transaction.
func (s *Store) ListAt(sn store.Snapshot, owner kernel.OwnerID) ([]domain.Preset, error) {
	rows, err := query.Of(sn).Query(`SELECT `+presetCols+` FROM agent_presets WHERE owner = ? ORDER BY position, name, id`, string(owner))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Preset
	for rows.Next() {
		p, err := scanPreset(rows, owner)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) Create(ctx context.Context, p domain.Preset) (domain.Preset, error) {
	var stored domain.Preset
	err := s.write(ctx, func(tx store.Tx) error {
		var err error
		stored, err = s.insertPreset(tx, p)
		return err
	})
	return stored, err
}

func (s *Store) Save(ctx context.Context, owner kernel.OwnerID, id domain.PresetID, expectedVersion int64, spec domain.Spec) (domain.Preset, error) {
	return s.edit(ctx, owner, id, expectedVersion, func(cur domain.Preset) (domain.Preset, error) {
		next, _, err := cur.Replace(spec)
		return next, err
	})
}

func (s *Store) Patch(ctx context.Context, owner kernel.OwnerID, id domain.PresetID, expectedVersion int64, name *string, ov domain.PresetOverrides) (domain.Preset, error) {
	return s.edit(ctx, owner, id, expectedVersion, func(cur domain.Preset) (domain.Preset, error) {
		next, _, err := cur.ApplyOverrides(ov, name)
		return next, err
	})
}

// edit runs editPreset in a write transaction of its own.
func (s *Store) edit(ctx context.Context, owner kernel.OwnerID, id domain.PresetID, expectedVersion int64, apply func(domain.Preset) (domain.Preset, error)) (domain.Preset, error) {
	var stored domain.Preset
	err := s.write(ctx, func(tx store.Tx) error {
		stored = domain.Preset{}
		var err error
		stored, err = s.editPreset(tx, owner, id, expectedVersion, apply)
		return err
	})
	return stored, err
}

func (s *Store) Delete(ctx context.Context, owner kernel.OwnerID, id domain.PresetID, expectedVersion int64) error {
	return s.write(ctx, func(tx store.Tx) error {
		if _, err := deletePreset(tx, owner, id, expectedVersion); err != nil {
			return err
		}
		return publish(s.db.Hints(), tx, kernel.PrefHint{Owner: owner, Topic: topicPresets})
	})
}

// scanner is a query.Row or query.Rows.
type scanner interface{ Scan(...any) error }

const presetCols = `id, spec, version, position, created_at, updated_at`

func scanPreset(r scanner, owner kernel.OwnerID) (domain.Preset, error) {
	var id, spec string
	var version, position, created, updated int64
	if err := r.Scan(&id, &spec, &version, &position, &created, &updated); err != nil {
		return domain.Preset{}, err
	}
	sp, err := decodeSpec(spec)
	if err != nil {
		return domain.Preset{}, err
	}
	p, err := domain.RestorePreset(domain.PresetSnapshot{Owner: owner, ID: domain.PresetID(id), Version: version, Spec: sp})
	return p.AtPosition(position).Stamped(unixMilli(created), unixMilli(updated)), err
}

// unixMilli is a stored time; 0 is a row written before times were kept,
// the zero time.
func unixMilli(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func getPreset(q query.Q, owner kernel.OwnerID, id domain.PresetID) (domain.Preset, error) {
	row := q.QueryRow(`SELECT `+presetCols+` FROM agent_presets WHERE owner = ? AND id = ?`, string(owner), string(id))
	p, err := scanPreset(row, owner)
	if errors.Is(err, store.ErrNotFound) {
		return domain.Preset{}, domain.ErrPresetNotFound
	}
	return p, err
}

// insertPreset adds p at the owner's next position, counting a row a
// running Reorder parked at its old place, so p lands past every place the
// Reorder writes. When a key is taken
// it reads the row of p's id: the same Spec returns it unchanged, another
// Spec is ErrConflict, and a taken name is ErrNameTaken. Neither means a
// concurrent create took the position first (the (owner, position)
// index), and the next statement sees its row, so p tries the next one.
func (s *Store) insertPreset(tx store.Tx, p domain.Preset) (domain.Preset, error) {
	for {
		var next int64
		if err := query.Of(tx).QueryRow(`SELECT COALESCE(MAX(CASE WHEN position < 0 THEN -1 - position ELSE position END) + 1, 0) FROM agent_presets WHERE owner = ?`, string(p.Owner())).Scan(&next); err != nil {
			return domain.Preset{}, err
		}
		now := s.now()
		p = p.AtPosition(next).Stamped(now, now)
		n, err := insertPresetRow(tx, p)
		if err != nil {
			return domain.Preset{}, err
		}
		if n == 1 {
			return p, publish(s.db.Hints(), tx, kernel.PrefHint{Owner: p.Owner(), Topic: topicPresets})
		}
		cur, err := getPreset(query.Of(tx), p.Owner(), p.ID())
		switch {
		case errors.Is(err, domain.ErrPresetNotFound):
			taken, err := nameTaken(query.Of(tx), p.Owner(), p.Spec().Name)
			switch {
			case err != nil:
				return domain.Preset{}, err
			case taken:
				return domain.Preset{}, domain.ErrNameTaken
			}
			continue
		case err != nil:
			return domain.Preset{}, err
		}
		same, err := sameSpec(cur.Spec(), p.Spec())
		if err != nil {
			return domain.Preset{}, err
		}
		if !same {
			return domain.Preset{}, domain.ErrConflict
		}
		return cur, nil
	}
}

// now is the write time to the millisecond a row keeps.
func (s *Store) now() time.Time { return s.clock.Now().UTC().Truncate(time.Millisecond) }

// insertPresetRow writes p with its stamps.
func insertPresetRow(tx store.Tx, p domain.Preset) (int64, error) {
	spec, err := encodeSpec(p.Spec())
	if err != nil {
		return 0, err
	}
	v := p.View()
	res, err := query.Of(tx).Exec(`INSERT INTO agent_presets (owner, id, name, spec, version, position, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		string(p.Owner()), string(p.ID()), p.Spec().Name, spec, p.Version(), p.Position(), millis(v.CreatedAt), millis(v.UpdatedAt))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// millis is t as stored; the zero time is 0.
func millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// editPreset atomically removes the row at expectedVersion, applies the
// edit to the exact deleted row (a PUT's Replace, a PATCH's ApplyOverrides,
// a promoted draft), and reinserts the result keeping its stored position
// and creation time, stamped updated now. Reading the row by the delete
// itself means a row deleted and recreated under the same id and version
// since the client read it is the one edited, never a copy read before. A
// name clash shows as a skipped insert (ErrNameTaken) rather than an
// engine-specific unique-violation error; it and any validation error roll
// back the delete with the caller's Tx.
func (s *Store) editPreset(tx store.Tx, owner kernel.OwnerID, id domain.PresetID, expectedVersion int64, apply func(domain.Preset) (domain.Preset, error)) (domain.Preset, error) {
	row, err := deletePreset(tx, owner, id, expectedVersion)
	if err != nil {
		return domain.Preset{}, err
	}
	sp, err := decodeSpec(row.spec)
	if err != nil {
		return domain.Preset{}, err
	}
	cur, err := domain.RestorePreset(domain.PresetSnapshot{Owner: owner, ID: id, Version: expectedVersion, Spec: sp})
	if err != nil {
		return domain.Preset{}, err
	}
	next, err := apply(cur.AtPosition(row.position).Stamped(unixMilli(row.created), unixMilli(row.updated)))
	if err != nil {
		return domain.Preset{}, err
	}
	stored := next.AtPosition(row.position).Stamped(unixMilli(row.created), s.now())
	n, err := insertPresetRow(tx, stored)
	if err != nil {
		return domain.Preset{}, err
	}
	if n != 1 {
		return domain.Preset{}, domain.ErrNameTaken
	}
	return stored, publish(s.db.Hints(), tx, kernel.PrefHint{Owner: owner, Topic: topicPresets})
}

// deletedRow is a preset row as its delete returned it.
type deletedRow struct {
	position, created, updated int64
	spec                       string
}

// deletePreset removes the row at expectedVersion and returns it, read by
// the delete so a concurrent Reorder cannot move it in between: a missing
// row is ErrPresetNotFound, another version ErrConflict.
func deletePreset(tx store.Tx, owner kernel.OwnerID, id domain.PresetID, expectedVersion int64) (deletedRow, error) {
	var row deletedRow
	err := query.Of(tx).QueryRow(`DELETE FROM agent_presets WHERE owner = ? AND id = ? AND version = ? RETURNING position, created_at, updated_at, spec`,
		string(owner), string(id), expectedVersion).Scan(&row.position, &row.created, &row.updated, &row.spec)
	if !errors.Is(err, store.ErrNotFound) {
		return row, err
	}
	if _, err := getPreset(query.Of(tx), owner, id); err != nil {
		return deletedRow{}, err
	}
	return deletedRow{}, domain.ErrConflict
}

func nameTaken(q query.Q, owner kernel.OwnerID, name string) (bool, error) {
	var n int64
	err := q.QueryRow(`SELECT count(*) FROM agent_presets WHERE owner = ? AND name = ?`, string(owner), name).Scan(&n)
	return n > 0, err
}

func sameSpec(a, b domain.Spec) (bool, error) {
	ea, err := encodeSpec(a)
	if err != nil {
		return false, err
	}
	eb, err := encodeSpec(b)
	return ea == eb, err
}

// Reorder sets the positions of owner's presets to their index in order,
// checked against the rows it moved, and stamps each updated now (old
// agent_repo Reorder). It first moves every row to a
// negative place, which locks the owner's rows and keeps the (owner,
// position) index free while the new places are written; a create that
// committed before is in the check, one after takes the next place.
func (s *Store) Reorder(ctx context.Context, owner kernel.OwnerID, order []domain.PresetID) error {
	return s.write(ctx, func(tx store.Tx) error {
		cur, err := s.parkPresets(query.Of(tx), owner)
		if err != nil {
			return err
		}
		if err := domain.CheckOrder(cur, order); err != nil {
			return err
		}
		now := millis(s.now())
		for i, id := range order {
			if _, err := query.Of(tx).Exec(`UPDATE agent_presets SET position = ?, updated_at = ? WHERE owner = ? AND id = ?`, int64(i), now, string(owner), string(id)); err != nil {
				return err
			}
		}
		return publish(s.db.Hints(), tx, kernel.PrefHint{Owner: owner, Topic: topicPresets})
	})
}

// parkPresets moves each of owner's rows from p to -1-p and returns their
// ids. The rows are locked in id order first, so concurrent Reorders queue
// instead of deadlocking.
func (s *Store) parkPresets(q query.Q, owner kernel.OwnerID) ([]domain.PresetID, error) {
	lock := query.Pick(s.db.Engine(), " ORDER BY id FOR UPDATE", "")
	rows, err := q.Query(`UPDATE agent_presets SET position = -1 - position WHERE owner = ? AND id IN
		(SELECT id FROM agent_presets WHERE owner = ?`+lock+`) RETURNING id`, string(owner), string(owner))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.PresetID
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, domain.PresetID(id))
	}
	return out, rows.Err()
}
