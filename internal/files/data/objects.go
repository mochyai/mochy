package data

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

const objectCols = `owner, id, use, size, hash, md5, media_type, name, target, state, expires_at, blob_key, version, bound_epoch`

type scanner interface{ Scan(...any) error }

func scanObject(sc scanner) (domain.Object, app.Version, error) {
	var (
		owner, id, use, hash, md, mt, name, target, state string
		size, version                                     int64
		expires                                           time.Time
		key                                               sql.NullString
		boundEpoch                                        sql.NullInt64
	)
	if err := sc.Scan(&owner, &id, &use, &size, &hash, &md, &mt, &name, &target, &state, &expires, &key, &version, &boundEpoch); err != nil {
		return domain.Object{}, 0, soft(err)
	}
	h, err := domain.ParseContentHash(hash)
	if err != nil {
		return domain.Object{}, 0, fmt.Errorf("files: object %s: %w", id, err)
	}
	m, err := domain.ParseMD5(md)
	if err != nil {
		return domain.Object{}, 0, fmt.Errorf("files: object %s: %w", id, err)
	}
	p, err := domain.ParseDir(target)
	if err != nil {
		return domain.Object{}, 0, fmt.Errorf("files: object %s: %w", id, err)
	}
	var be *int64
	if boundEpoch.Valid {
		v := boundEpoch.Int64
		be = &v
	}
	o := domain.RestoreObject(domain.ObjectSnapshot{
		Owner: kernel.OwnerID(owner), ID: domain.ObjectID(id), Use: domain.Use(use),
		Declared: domain.Declared{Size: size, Hash: h, MD5: m, MediaType: mt, Name: name},
		Target:   p, State: domain.ObjectState(state), ExpiresAt: expires, Key: key.String, BoundEpoch: be,
	})
	return o, app.Version(version), nil
}

func (s txStore) Object(owner kernel.OwnerID, id domain.ObjectID) (domain.Object, app.Version, error) {
	return scanObject(query.Of(s.q).QueryRow(`SELECT `+objectCols+` FROM files_objects WHERE owner = ? AND id = ?`,
		string(owner), string(id)))
}

func (s txStore) ObjectByIdem(owner kernel.OwnerID, idemKey string) (domain.Object, app.Version, error) {
	return scanObject(query.Of(s.q).QueryRow(`SELECT `+objectCols+` FROM files_objects WHERE owner = ? AND idem_key = ?`,
		string(owner), idemKey))
}

func (s txStore) ObjectByKey(owner kernel.OwnerID, key string) (domain.Object, app.Version, error) {
	return scanObject(query.Of(s.q).QueryRow(`SELECT `+objectCols+` FROM files_objects WHERE owner = ? AND blob_key = ?`,
		string(owner), key))
}

const objectBatchSize = 200

func (s txStore) ObjectsByKeys(owner kernel.OwnerID, keys []string) (map[string]domain.Object, error) {
	out := make(map[string]domain.Object, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	for start := 0; start < len(keys); start += objectBatchSize {
		chunk := keys[start:min(start+objectBatchSize, len(keys))]
		args := make([]any, 0, len(chunk)+1)
		args = append(args, string(owner))
		for _, k := range chunk {
			args = append(args, k)
		}
		rows, err := query.Of(s.q).Query(`SELECT `+objectCols+` FROM files_objects WHERE owner = ? AND blob_key IN (`+
			strings.TrimSuffix(strings.Repeat("?, ", len(chunk)), ", ")+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			o, _, err := scanObject(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			out[o.Snapshot().Key] = o
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s txStore) Objects(owner kernel.OwnerID, ids []domain.ObjectID) ([]domain.Object, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	seen := make(map[domain.ObjectID]struct{}, len(ids))
	uniq := make([]domain.ObjectID, 0, len(ids))
	for _, id := range ids {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		uniq = append(uniq, id)
	}
	out := make([]domain.Object, 0, len(uniq))
	for start := 0; start < len(uniq); start += objectBatchSize {
		chunk := uniq[start:min(start+objectBatchSize, len(uniq))]
		args := make([]any, 0, len(chunk)+1)
		args = append(args, string(owner))
		for _, id := range chunk {
			args = append(args, string(id))
		}
		rows, err := query.Of(s.q).Query(`SELECT `+objectCols+` FROM files_objects WHERE owner = ? AND id IN (`+
			strings.TrimSuffix(strings.Repeat("?, ", len(chunk)), ", ")+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			o, _, err := scanObject(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, o)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// writeObject inserts at Expected 0, where any unique clash (id, or owner
// and idem key, or owner and named key) affects no row, else CASes state and
// finalized declaration fields by version.
func (s txStore) writeObject(w app.ObjectWrite) error {
	o := w.Obj
	d := o.Declared()
	if w.Expected == 0 {
		r, err := query.Of(s.q).Exec(`INSERT INTO files_objects (`+objectCols+`, idem_key)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?) ON CONFLICT DO NOTHING`,
			string(o.Owner()), string(o.ID()), string(o.Use()), d.Size, d.Hash.String(), d.MD5.String(), d.MediaType, d.Name,
			o.Target().String(), string(o.State()), o.ExpiresAt(), nullable(o.Snapshot().Key), nullableInt64(o.BoundEpoch()), nullable(w.IdemKey))
		if err != nil {
			return err
		}
		return soft(query.ExpectOne(r))
	}
	r, err := query.Of(s.q).Exec(`UPDATE files_objects SET size = ?, hash = ?, md5 = ?, media_type = ?, state = ?, expires_at = ?, blob_key = ?, bound_epoch = ?, version = version + 1
		WHERE owner = ? AND id = ? AND version = ?`,
		d.Size, d.Hash.String(), d.MD5.String(), d.MediaType, string(o.State()), o.ExpiresAt(), nullable(o.Snapshot().Key), nullableInt64(o.BoundEpoch()), string(o.Owner()), string(o.ID()), int64(w.Expected))
	if err != nil {
		return err
	}
	return soft(query.ExpectOne(r))
}

// dropObject deletes the row at Expected; a row already gone is done.
func (s txStore) dropObject(ref app.ObjectRef) error {
	r, err := query.Of(s.q).Exec(`DELETE FROM files_objects WHERE owner = ? AND id = ? AND version = ?`,
		string(ref.Owner), string(ref.ID), int64(ref.Expected))
	if err != nil {
		return err
	}
	if err := query.ExpectOne(r); !errors.Is(err, store.ErrVersionConflict) {
		return err
	}
	var one int64
	err = query.Of(s.q).QueryRow(`SELECT 1 FROM files_objects WHERE owner = ? AND id = ?`, string(ref.Owner), string(ref.ID)).Scan(&one)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("%w: drop %s at version %d", domain.ErrVersionConflict, ref.ID, ref.Expected)
}

// UpdateObjectTarget updates an entry object's recorded target path on rename.
func (s txStore) UpdateObjectTarget(owner kernel.OwnerID, id domain.ObjectID, target domain.Path) error {
	_, err := query.Of(s.q).Exec(`UPDATE files_objects SET target = ? WHERE owner = ? AND id = ? AND use = ?`,
		target.String(), string(owner), string(id), string(domain.UseEntry))
	return err
}

// PendingEntryObjects returns all pending UseEntry objects owned by owner.
func (s txStore) PendingEntryObjects(owner kernel.OwnerID) ([]domain.Object, []app.Version, error) {
	rows, err := query.Of(s.q).Query(
		`SELECT `+objectCols+` FROM files_objects WHERE owner = ? AND use = ? AND state = ?`,
		string(owner), string(domain.UseEntry), string(domain.Pending),
	)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var (
		objs []domain.Object
		vers []app.Version
	)
	for rows.Next() {
		o, v, err := scanObject(rows)
		if err != nil {
			return nil, nil, err
		}
		objs = append(objs, o)
		vers = append(vers, v)
	}
	return objs, vers, rows.Err()
}

// nullable stores "" as NULL, so the unique indexes skip it.
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullableInt64(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}
