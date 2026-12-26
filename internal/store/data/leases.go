package data

import (
	"errors"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/domain"
	"github.com/mochyai/mochy/internal/store/query"
)

// Leases implements app.LeaseRepo on store_leases (key, gen, holder). A
// holder is alive while its store_processes row is unexpired by the DB
// clock. Conflicts show as no row, never as an SQL error.
type Leases struct{ e store.Engine }

// liveSQL is true when the holder named by col has an unexpired liveness
// row.
func (l Leases) liveSQL(col string) string {
	return `EXISTS (SELECT 1 FROM store_processes p WHERE p.holder = ` + col + ` AND p.expires_at > ` + nowSQL(l.e) + `)`
}

// Acquire inserts an absent key, or moves Gen on when the key has no live
// holder, in one conditional statement that also checks that me itself is
// alive; steal skips the holder condition. Nothing moved: ErrLeaseHeld,
// or ErrProcessStopped when me is not alive.
func (l Leases) Acquire(tx query.Q, key, me string, steal bool) (kernel.LeaseRef, error) {
	ref := kernel.LeaseRef{Key: key}
	err := tx.QueryRow(`INSERT INTO store_leases (key, holder, gen)
		SELECT ?, ?, 1 WHERE `+l.liveSQL("?")+`
		ON CONFLICT (key) DO NOTHING RETURNING gen`, key, me, me).Scan(&ref.Gen)
	if err == nil || !errors.Is(err, store.ErrNotFound) {
		return ref, err
	}
	cond := ` AND (holder = '' OR NOT ` + l.liveSQL("store_leases.holder") + `)`
	if steal {
		cond = ""
	}
	err = tx.QueryRow(`UPDATE store_leases SET gen = gen + 1, holder = ?
		WHERE key = ?`+cond+` AND `+l.liveSQL("?")+` RETURNING gen`, me, key, me).Scan(&ref.Gen)
	if err == nil || !errors.Is(err, store.ErrNotFound) {
		return ref, err
	}
	var one int64
	err = tx.QueryRow(`SELECT 1 WHERE `+l.liveSQL("?"), me).Scan(&one)
	switch {
	case err == nil:
		return ref, store.ErrLeaseHeld
	case errors.Is(err, store.ErrNotFound):
		return ref, store.ErrProcessStopped
	}
	return ref, err
}

// LockFree locks key when it has no live holder without advancing gen. When
// key is absent it inserts an uncommitted (key, ”, 0) placeholder row to hold
// the row lock; when key exists and is free it takes the row lock in place.
func (l Leases) LockFree(tx query.Q, key, me string) (int64, bool, error) {
	var gen int64
	err := tx.QueryRow(`INSERT INTO store_leases (key, holder, gen)
		SELECT ?, '', 0 WHERE `+l.liveSQL("?")+`
		ON CONFLICT (key) DO NOTHING RETURNING gen`, key, me).Scan(&gen)
	if err == nil {
		return gen, true, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return 0, false, err
	}
	err = tx.QueryRow(`UPDATE store_leases SET holder = store_leases.holder
		WHERE key = ? AND (holder = '' OR NOT `+l.liveSQL("store_leases.holder")+`) AND `+l.liveSQL("?")+` RETURNING gen`,
		key, me).Scan(&gen)
	if err == nil {
		return gen, false, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return 0, false, err
	}
	var one int64
	err = tx.QueryRow(`SELECT 1 WHERE `+l.liveSQL("?"), me).Scan(&one)
	switch {
	case err == nil:
		return 0, false, store.ErrLeaseHeld
	case errors.Is(err, store.ErrNotFound):
		return 0, false, store.ErrProcessStopped
	}
	return 0, false, err
}

func (l Leases) CommitTransient(tx query.Q, key string, prevGen, nextGen int64) (bool, error) {
	r, err := tx.Exec(`UPDATE store_leases SET gen = ?, holder = '' WHERE key = ? AND gen = ?`, nextGen, key, prevGen)
	return affected(r, err)
}

func (l Leases) DiscardTransient(tx query.Q, key string) error {
	_, err := tx.Exec(`DELETE FROM store_leases WHERE key = ? AND gen = 0 AND holder = ''`, key)
	return err
}

func (l Leases) Release(tx query.Q, ref kernel.LeaseRef) (bool, error) {
	r, err := tx.Exec(`UPDATE store_leases SET holder = '' WHERE key = ? AND gen = ? AND holder <> ''`, ref.Key, ref.Gen)
	return affected(r, err)
}

func affected(r query.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}

// Share locks the rows FOR SHARE on PG (SQLite's one writer needs no lock).
func (l Leases) Share(tx query.Q, keys []string) (map[string]domain.LeaseState, error) {
	return l.leaseRows(tx, keys, query.Pick(l.e, " FOR SHARE", ""))
}

// Lock locks the rows FOR NO KEY UPDATE on PG (SQLite's one writer needs no
// lock), avoiding FOR SHARE -> FOR NO KEY UPDATE upgrade deadlocks when a
// fenced transaction releases a lease in the same transaction.
func (l Leases) Lock(tx query.Q, keys []string) (map[string]domain.LeaseState, error) {
	return l.leaseRows(tx, keys, query.Pick(l.e, " FOR NO KEY UPDATE", ""))
}

// leaseRows reads keys' rows in one statement with suffix as its locking
// clause.
func (l Leases) leaseRows(tx query.Q, keys []string, suffix string) (map[string]domain.LeaseState, error) {
	rs, err := tx.Query(`SELECT key, holder, gen FROM store_leases WHERE `+keyInSQL(l.e, "key")+
		` ORDER BY key`+suffix, jsonKeys(keys))
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := make(map[string]domain.LeaseState, len(keys))
	for rs.Next() {
		var s domain.LeaseState
		if err := rs.Scan(&s.Key, &s.Holder, &s.Gen); err != nil {
			return nil, err
		}
		out[s.Key] = s
	}
	return out, rs.Err()
}

// ShareSkipLocked is Share, but a row another transaction holds is skipped
// and named busy; a plain read then finds the committed rows the lock read
// did not return, since it takes no lock and does not wait. Absent keys are
// in neither result.
func (l Leases) ShareSkipLocked(tx query.Q, keys []string) (map[string]domain.LeaseState, []string, error) {
	out, err := l.leaseRows(tx, keys, query.Pick(l.e, " FOR SHARE SKIP LOCKED", ""))
	if err != nil {
		return nil, nil, err
	}
	if len(out) == len(keys) {
		return out, nil, nil
	}
	prs, err := tx.Query(`SELECT key FROM store_leases WHERE `+keyInSQL(l.e, "key")+` ORDER BY key`, jsonKeys(keys))
	if err != nil {
		return nil, nil, err
	}
	defer prs.Close()
	var busy []string
	for prs.Next() {
		var key string
		if err := prs.Scan(&key); err != nil {
			return nil, nil, err
		}
		if _, ok := out[key]; !ok {
			busy = append(busy, key)
		}
	}
	return out, busy, prs.Err()
}

// Get reads keys by primary key with their holders' liveness.
func (l Leases) Get(q query.Q, keys []string) ([]store.LeaseInfo, error) {
	rs, err := q.Query(`SELECT key, holder, gen, holder <> '' AND `+l.liveSQL("store_leases.holder")+`
		FROM store_leases WHERE `+keyInSQL(l.e, "key"), jsonKeys(keys))
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []store.LeaseInfo
	for rs.Next() {
		var info store.LeaseInfo
		if err := rs.Scan(&info.Ref.Key, &info.Holder, &info.Ref.Gen, &info.Live); err != nil {
			return nil, err
		}
		out = append(out, info)
	}
	return out, rs.Err()
}

// Forget deletes a key with no live holder; on no row deleted, a second
// read tells a live holder from an absent row.
func (l Leases) Forget(tx query.Q, key string) error {
	r, err := tx.Exec(`DELETE FROM store_leases WHERE key = ? AND (holder = '' OR NOT `+
		l.liveSQL("store_leases.holder")+`)`, key)
	if ok, err := affected(r, err); ok || err != nil {
		return err
	}
	var one int64
	err = tx.QueryRow("SELECT 1 FROM store_leases WHERE key = ?", key).Scan(&one)
	switch {
	case err == nil:
		return store.ErrLeaseHeld
	case errors.Is(err, store.ErrNotFound):
		return nil
	}
	return err
}
