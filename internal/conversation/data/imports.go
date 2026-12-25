package data

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// imports implements app.ImportRepo on conv_imports and conv_import_quota.
type imports struct{ *repos }

func (r imports) Find(_ context.Context, owner kernel.OwnerID, source, key string) (domain.ImportReceipt, bool, error) {
	rc := domain.ImportReceipt{Owner: owner}
	var hash, nos string
	err := r.q.QueryRow("SELECT content_hash, tree, branch, nos FROM conv_imports WHERE owner = ? AND source = ? AND key = ?",
		owner, source, key).Scan(&hash, &rc.Tree, &rc.Branch, &nos)
	if errors.Is(err, store.ErrNotFound) {
		return domain.ImportReceipt{}, false, nil
	}
	if err != nil {
		return domain.ImportReceipt{}, false, err
	}
	if err := json.Unmarshal([]byte(nos), &rc.Nos); err != nil {
		return domain.ImportReceipt{}, false, err
	}
	rc.Key = domain.RestoreImportKey(source, key, hash)
	return rc, true, nil
}

func (r imports) Insert(_ context.Context, rc domain.ImportReceipt) (bool, error) {
	tx, err := r.writeTx()
	if err != nil {
		return false, err
	}
	nos, err := json.Marshal(rc.Nos)
	if err != nil {
		return false, err
	}
	res, err := query.Of(tx).Exec("INSERT INTO conv_imports (owner, source, key, content_hash, tree, branch, nos) "+
		"VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING",
		rc.Owner, rc.Key.Source(), rc.Key.Key(), rc.Key.ContentHash(), rc.Tree, rc.Branch, string(nos))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// Take is one upsert: the first request inserts the row; a later one
// restarts the window once it is over, else counts while under limit. The
// WHERE that refuses it updates no row, so the request is refused with
// nothing counted.
func (r imports) Take(_ context.Context, owner kernel.OwnerID, now time.Time, window time.Duration, limit int) (bool, error) {
	tx, err := r.writeTx()
	if err != nil {
		return false, err
	}
	res, err := query.Of(tx).Exec("INSERT INTO conv_import_quota (owner, started, used) VALUES (?, ?, 1) "+
		"ON CONFLICT (owner) DO UPDATE SET "+
		"started = CASE WHEN conv_import_quota.started <= ? THEN excluded.started ELSE conv_import_quota.started END, "+
		"used = CASE WHEN conv_import_quota.started <= ? THEN 1 ELSE conv_import_quota.used + 1 END "+
		"WHERE conv_import_quota.started <= ? OR conv_import_quota.used < ?",
		owner, now, now.Add(-window), now.Add(-window), now.Add(-window), limit)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}
