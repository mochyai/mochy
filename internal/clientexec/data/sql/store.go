// Package sql persists browser executor sessions and cross-replica relay calls
// on the dual-engine store seam (SQLite and PostgreSQL).
package sql

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"time"

	"github.com/mochyai/mochy/internal/clientexec/app"
	"github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

//go:embed migrations
var migrationFiles embed.FS

// Migrations returns the clientexec schema migrations for PG and SQLite.
func Migrations() store.Migrations {
	return store.Migrations{
		Component: "clientexec",
		PG:        sub("migrations/pg"),
		SQLite:    sub("migrations/sqlite"),
	}
}

func sub(dir string) fs.FS {
	f, err := fs.Sub(migrationFiles, dir)
	if err != nil {
		panic(err) // fixed at build time
	}
	return f
}

const (
	bodyTable = "clientexec_bodies"
	chunkType = "chunk"
	chunkVer  = 1
)

// Store implements app.Store over store.DB.
type Store struct {
	db store.DB
}

var _ app.Store = (*Store)(nil)

// New returns a Store backed by db.
func New(db store.DB) *Store {
	return &Store{db: db}
}

func execTopic(id domain.ExecutorID) string { return "clientexec/exec/" + string(id) }
func callTopic(id domain.CallID) string     { return "clientexec/call/" + string(id) }

var (
	errSessionNotMatched = errors.New("clientexec/sql: session did not match")
	errVersionConflict   = errors.New("clientexec/sql: version conflict")
)

func leaseMap(s store.Snapshot, db store.DB, keys []string) (map[string]store.LeaseInfo, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	infos, err := db.Leases().Get(s, keys...)
	if err != nil {
		return nil, err
	}
	byKey := make(map[string]store.LeaseInfo, len(infos))
	for _, info := range infos {
		byKey[info.Ref.Key] = info
	}
	return byKey, nil
}

func (s *Store) AttachSession(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, instance domain.InstanceID, now, expiresAt time.Time, maxPerOwner int) (domain.Session, error) {
	var out domain.Session
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		q := query.Of(tx)
		// Serialize concurrent attaches per owner on PG even when no session
		// rows exist yet for this owner (READ COMMITTED FOR UPDATE cannot lock
		// zero rows or prevent concurrent inserts).
		if maxPerOwner > 0 && s.db.Engine() == store.EnginePG {
			if _, err := q.Exec(`SELECT pg_advisory_xact_lock(hashtextextended(?, 0))`, "clientexec:owner:"+string(owner)); err != nil {
				return err
			}
		}
		rows, err := q.Query(`
			SELECT executor_id, epoch, expires_at_ms
			FROM clientexec_sessions
			WHERE owner_id = ?`+query.Pick(s.db.Engine(), " FOR UPDATE", ""),
			string(owner))
		if err != nil {
			return err
		}
		type existing struct {
			id    domain.ExecutorID
			epoch int64
			expMs int64
		}
		var cand []existing
		for rows.Next() {
			var e existing
			var eid string
			if err := rows.Scan(&eid, &e.epoch, &e.expMs); err != nil {
				_ = rows.Close() // closing cursor on scan error
				return err
			}
			e.id = domain.ExecutorID(eid)
			cand = append(cand, e)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close() // closing cursor on iteration error
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}

		if len(cand) > 0 && maxPerOwner > 0 {
			keys := make([]string, len(cand))
			for i, c := range cand {
				keys[i] = domain.LeaseKey(c.id)
			}
			byKey, err := leaseMap(tx, s.db, keys)
			if err != nil {
				return err
			}
			liveCount := 0
			nowMs := now.UnixMilli()
			for _, c := range cand {
				info, ok := byKey[domain.LeaseKey(c.id)]
				if c.expMs > nowMs && ok && info.Live && info.Ref.Gen == c.epoch {
					liveCount++
				}
			}
			if liveCount >= maxPerOwner {
				return domain.ErrTooManySessions
			}
		}

		ref, err := s.db.Leases().Acquire(tx, domain.LeaseKey(id))
		if err != nil {
			return err
		}
		if _, err := q.Exec(`
			INSERT INTO clientexec_sessions
				(executor_id, owner_id, instance_id, epoch, expires_at_ms, created_at_ms)
			VALUES (?, ?, ?, ?, ?, ?)
		`, string(id), string(owner), string(instance), ref.Gen, expiresAt.UnixMilli(), now.UnixMilli()); err != nil {
			return err
		}
		sess := domain.Session{
			ExecutorID: id,
			Owner:      owner,
			InstanceID: instance,
			Epoch:      ref.Gen,
			ExpiresAt:  expiresAt.UTC(),
			CreatedAt:  now.UTC(),
		}
		tx.OnCommit(func() { out = sess })
		return nil
	})
	return out, err
}

func (s *Store) RenewSession(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, instance domain.InstanceID, now, expiresAt time.Time) (bool, error) {
	var (
		ok          bool
		needCleanup bool
		cleanEpoch  int64
		cleanLive   bool
	)
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		q := query.Of(tx)
		var (
			gotOwner, gotInstance string
			epoch, expMs          int64
		)
		err := q.QueryRow(`
			SELECT owner_id, instance_id, epoch, expires_at_ms
			FROM clientexec_sessions
			WHERE executor_id = ?`+query.Pick(s.db.Engine(), " FOR UPDATE", ""),
			string(id)).Scan(&gotOwner, &gotInstance, &epoch, &expMs)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if kernel.OwnerID(gotOwner) != owner || domain.InstanceID(gotInstance) != instance {
			return nil
		}
		key := domain.LeaseKey(id)
		infos, err := s.db.Leases().Get(tx, key)
		if err != nil {
			return err
		}
		live := len(infos) == 1 && infos[0].Live && infos[0].Ref.Gen == epoch
		if !live || expMs <= now.UnixMilli() {
			tx.OnCommit(func() {
				needCleanup = true
				cleanEpoch = epoch
				cleanLive = live
			})
			return nil
		}
		if _, err := q.Exec(`UPDATE clientexec_sessions SET expires_at_ms = ? WHERE executor_id = ?`,
			expiresAt.UnixMilli(), string(id)); err != nil {
			return err
		}
		tx.OnCommit(func() { ok = true })
		return nil
	})
	if err != nil || !needCleanup {
		return ok, err
	}
	if cerr := s.cleanupExpiredSession(ctx, id, cleanEpoch, cleanLive, now); cerr != nil {
		return false, cerr
	}
	return false, nil
}

// cleanupExpiredSession removes an expired or dead-holder session while
// preserving the global lock order (store_leases -> clientexec_sessions ->
// clientexec_calls) and re-checking expires_at_ms under FOR UPDATE so a
// concurrent RenewSession is never lost.
func (s *Store) cleanupExpiredSession(ctx context.Context, id domain.ExecutorID, epoch int64, wasLive bool, now time.Time) error {
	key := domain.LeaseKey(id)
	if wasLive {
		holderRef := kernel.LeaseRef{Key: key, Gen: epoch}
		err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			q := query.Of(tx)
			var gotEpoch, expMs int64
			err := q.QueryRow(`
				SELECT epoch, expires_at_ms
				FROM clientexec_sessions
				WHERE executor_id = ?`+query.Pick(s.db.Engine(), " FOR UPDATE", ""),
				string(id)).Scan(&gotEpoch, &expMs)
			if errors.Is(err, store.ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if gotEpoch != epoch || expMs > now.UnixMilli() {
				return nil
			}
			if _, err := q.Exec(`DELETE FROM clientexec_sessions WHERE executor_id = ?`, string(id)); err != nil {
				return err
			}
			if err := s.settleExecutorCallsTx(tx, id, now); err != nil {
				return err
			}
			if rerr := s.db.Leases().Release(tx, holderRef); rerr != nil && !errors.Is(rerr, store.ErrLeaseLost) {
				return rerr
			}
			if err := s.db.Hints().Publish(tx, execTopic(id), []byte("expired")); err != nil {
				return err
			}
			if ferr := s.db.Leases().Forget(tx, key); ferr != nil && !errors.Is(ferr, store.ErrLeaseHeld) {
				return ferr
			}
			return nil
		}, store.FencedRelease(holderRef))
		if !errors.Is(err, store.ErrLeaseLost) {
			return err
		}
	}

	return s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		q := query.Of(tx)
		var gotEpoch, expMs int64
		err := q.QueryRow(`
			SELECT epoch, expires_at_ms
			FROM clientexec_sessions
			WHERE executor_id = ?`+query.Pick(s.db.Engine(), " FOR UPDATE", ""),
			string(id)).Scan(&gotEpoch, &expMs)
		if errors.Is(err, store.ErrNotFound) {
			if ferr := s.db.Leases().Forget(tx, key); ferr != nil && !errors.Is(ferr, store.ErrLeaseHeld) {
				return ferr
			}
			return nil
		}
		if err != nil {
			return err
		}
		if gotEpoch != epoch {
			return nil
		}
		infos, err := s.db.Leases().Get(tx, key)
		if err != nil {
			return err
		}
		if len(infos) == 1 && infos[0].Live && infos[0].Ref.Gen == gotEpoch {
			return nil
		}
		if _, err := q.Exec(`DELETE FROM clientexec_sessions WHERE executor_id = ?`, string(id)); err != nil {
			return err
		}
		if err := s.settleExecutorCallsTx(tx, id, now); err != nil {
			return err
		}
		if ferr := s.db.Leases().Forget(tx, key); ferr != nil && !errors.Is(ferr, store.ErrLeaseHeld) {
			return ferr
		}
		return nil
	})
}

func (s *Store) DetachSession(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, holderRef kernel.LeaseRef, now time.Time) error {
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		q := query.Of(tx)
		if _, err := q.Exec(`
			DELETE FROM clientexec_sessions
			WHERE executor_id = ? AND owner_id = ? AND epoch = ?
		`, string(id), string(owner), holderRef.Gen); err != nil {
			return err
		}
		if err := s.settleExecutorCallsTx(tx, id, now); err != nil {
			return err
		}
		if rerr := s.db.Leases().Release(tx, holderRef); rerr != nil && !errors.Is(rerr, store.ErrLeaseLost) {
			return rerr
		}
		if ferr := s.db.Leases().Forget(tx, holderRef.Key); ferr != nil && !errors.Is(ferr, store.ErrLeaseHeld) {
			return ferr
		}
		return s.db.Hints().Publish(tx, execTopic(id), []byte("detached"))
	}, store.FencedRelease(holderRef))
	if errors.Is(err, store.ErrLeaseLost) {
		// Lease was already released (e.g. remote Revoke or process stop);
		// ensure no session row or open calls remain for this epoch.
		return s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			res, err := query.Of(tx).Exec(`
				DELETE FROM clientexec_sessions
				WHERE executor_id = ? AND owner_id = ? AND epoch = ?
			`, string(id), string(owner), holderRef.Gen)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if err := s.settleExecutorCallsTx(tx, id, now); err != nil {
				return err
			}
			if ferr := s.db.Leases().Forget(tx, holderRef.Key); ferr != nil && !errors.Is(ferr, store.ErrLeaseHeld) {
				return ferr
			}
			if n > 0 {
				return s.db.Hints().Publish(tx, execTopic(id), []byte("detached"))
			}
			return nil
		})
	}
	return err
}

func (s *Store) RevokeSession(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, instance domain.InstanceID, now time.Time) (bool, error) {
	var (
		epoch int64
		found bool
	)
	if err := s.db.Read(ctx, func(_ context.Context, snap store.Snapshot) error {
		found = false
		var gotEpoch int64
		err := query.Of(snap).QueryRow(`
			SELECT epoch FROM clientexec_sessions
			WHERE executor_id = ? AND owner_id = ? AND instance_id = ?
		`, string(id), string(owner), string(instance)).Scan(&gotEpoch)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		epoch = gotEpoch
		found = true
		return nil
	}); err != nil {
		return false, err
	}
	if !found {
		return false, nil
	}

	holderRef := kernel.LeaseRef{Key: domain.LeaseKey(id), Gen: epoch}
	var removed bool
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		n, err := deleteMatchingSessionTx(tx, owner, id, instance)
		if err != nil {
			return err
		}
		if n == 0 {
			return errSessionNotMatched
		}
		if err := s.settleExecutorCallsTx(tx, id, now); err != nil {
			return err
		}
		if rerr := s.db.Leases().Release(tx, holderRef); rerr != nil && !errors.Is(rerr, store.ErrLeaseLost) {
			return rerr
		}
		if ferr := s.db.Leases().Forget(tx, holderRef.Key); ferr != nil && !errors.Is(ferr, store.ErrLeaseHeld) {
			return ferr
		}
		if err := s.db.Hints().Publish(tx, execTopic(id), []byte("revoked")); err != nil {
			return err
		}
		tx.OnCommit(func() { removed = true })
		return nil
	}, store.FencedRelease(holderRef))
	if errors.Is(err, errSessionNotMatched) {
		return false, nil
	}
	if errors.Is(err, store.ErrLeaseLost) {
		err = s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			n, err := deleteMatchingSessionTx(tx, owner, id, instance)
			if err != nil {
				return err
			}
			if n == 0 {
				return nil
			}
			if err := s.settleExecutorCallsTx(tx, id, now); err != nil {
				return err
			}
			if ferr := s.db.Leases().Forget(tx, holderRef.Key); ferr != nil && !errors.Is(ferr, store.ErrLeaseHeld) {
				return ferr
			}
			if err := s.db.Hints().Publish(tx, execTopic(id), []byte("revoked")); err != nil {
				return err
			}
			tx.OnCommit(func() { removed = true })
			return nil
		})
	}
	return removed, err
}

func deleteMatchingSessionTx(tx store.Tx, owner kernel.OwnerID, id domain.ExecutorID, instance domain.InstanceID) (int64, error) {
	res, err := query.Of(tx).Exec(`
		DELETE FROM clientexec_sessions
		WHERE executor_id = ? AND owner_id = ? AND instance_id = ?
	`, string(id), string(owner), string(instance))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) ActiveSessions(ctx context.Context, owner kernel.OwnerID, now time.Time) ([]domain.Session, error) {
	var out []domain.Session
	err := s.db.Read(ctx, func(_ context.Context, snap store.Snapshot) error {
		out = nil
		rows, err := query.Of(snap).Query(`
			SELECT executor_id, owner_id, instance_id, epoch, expires_at_ms, created_at_ms
			FROM clientexec_sessions
			WHERE owner_id = ? AND expires_at_ms > ?
			ORDER BY expires_at_ms DESC, created_at_ms DESC
		`, string(owner), now.UnixMilli())
		if err != nil {
			return err
		}
		var cand []domain.Session
		for rows.Next() {
			var (
				execID, ownerID, instID string
				epoch, expMs, createdMs int64
			)
			if err := rows.Scan(&execID, &ownerID, &instID, &epoch, &expMs, &createdMs); err != nil {
				_ = rows.Close() // closing cursor on scan error
				return err
			}
			cand = append(cand, domain.Session{
				ExecutorID: domain.ExecutorID(execID),
				Owner:      kernel.OwnerID(ownerID),
				InstanceID: domain.InstanceID(instID),
				Epoch:      epoch,
				ExpiresAt:  time.UnixMilli(expMs).UTC(),
				CreatedAt:  time.UnixMilli(createdMs).UTC(),
			})
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close() // closing cursor on iteration error
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if len(cand) == 0 {
			return nil
		}
		keys := make([]string, len(cand))
		for i, c := range cand {
			keys[i] = domain.LeaseKey(c.ExecutorID)
		}
		byKey, err := leaseMap(snap, s.db, keys)
		if err != nil {
			return err
		}
		for _, c := range cand {
			info, ok := byKey[domain.LeaseKey(c.ExecutorID)]
			if ok && info.Live && info.Ref.Gen == c.Epoch {
				out = append(out, c)
			}
		}
		return nil
	})
	return out, err
}

func (s *Store) VerifyLocalAdmit(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, epoch int64, caller kernel.LeaseRef, now time.Time) (bool, bool, error) {
	var (
		sessionLive bool
		callerLive  bool
	)
	err := s.db.Read(ctx, func(_ context.Context, snap store.Snapshot) error {
		sessionLive = false
		callerLive = caller.Key == ""
		rowOK, err := sessionRowMatchesSnap(snap, owner, id, epoch, now)
		if err != nil {
			return err
		}
		keys := []string{domain.LeaseKey(id)}
		if caller.Key != "" {
			keys = append(keys, caller.Key)
		}
		byKey, err := leaseMap(snap, s.db, keys)
		if err != nil {
			return err
		}
		if rowOK {
			info, ok := byKey[domain.LeaseKey(id)]
			sessionLive = ok && info.Live && info.Ref.Gen == epoch
		}
		if caller.Key != "" {
			info, ok := byKey[caller.Key]
			callerLive = ok && info.Live && info.Ref.Gen == caller.Gen
		}
		return nil
	})
	return sessionLive, callerLive, err
}

// CheckHold verifies session liveness and checks whether any queued calls are
// waiting for (id, epoch) inside a single read-only snapshot, avoiding write
// transactions on idle tabs.
func (s *Store) CheckHold(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, epoch int64, now time.Time) (bool, bool, error) {
	var (
		sessionLive bool
		hasPending  bool
	)
	err := s.db.Read(ctx, func(_ context.Context, snap store.Snapshot) error {
		sessionLive = false
		hasPending = false
		rowOK, err := sessionRowMatchesSnap(snap, owner, id, epoch, now)
		if err != nil {
			return err
		}
		if rowOK {
			byKey, err := leaseMap(snap, s.db, []string{domain.LeaseKey(id)})
			if err != nil {
				return err
			}
			info, ok := byKey[domain.LeaseKey(id)]
			sessionLive = ok && info.Live && info.Ref.Gen == epoch
		}
		if !sessionLive {
			return nil
		}
		var one int64
		err = query.Of(snap).QueryRow(`
			SELECT 1 FROM clientexec_calls
			WHERE executor_id = ? AND epoch = ? AND state = ?
			LIMIT 1
		`, string(id), epoch, int64(domain.CallQueued)).Scan(&one)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		hasPending = true
		return nil
	})
	return sessionLive, hasPending, err
}

func sessionRowMatchesSnap(snap store.Snapshot, owner kernel.OwnerID, id domain.ExecutorID, epoch int64, now time.Time) (bool, error) {
	var (
		gotOwner        string
		gotEpoch, expMs int64
	)
	err := query.Of(snap).QueryRow(`
		SELECT owner_id, epoch, expires_at_ms
		FROM clientexec_sessions
		WHERE executor_id = ?
	`, string(id)).Scan(&gotOwner, &gotEpoch, &expMs)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return kernel.OwnerID(gotOwner) == owner && gotEpoch == epoch && expMs > now.UnixMilli(), nil
}
