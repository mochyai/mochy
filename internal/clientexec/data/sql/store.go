// Package sql persists browser executor sessions and cross-replica relay calls
// on the dual-engine store seam (SQLite and PostgreSQL).
package sql

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"strings"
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
	var ok bool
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
			if live {
				// Release the lease BEFORE settling calls so PG serializes
				// behind any in-flight Fenced(holderRef) EnqueueCall.
				if rerr := s.db.Leases().Release(tx, infos[0].Ref); rerr != nil && !errors.Is(rerr, store.ErrLeaseLost) {
					return rerr
				}
			}
			if _, err := q.Exec(`DELETE FROM clientexec_sessions WHERE executor_id = ?`, string(id)); err != nil {
				return err
			}
			if err := s.settleExecutorCallsTx(tx, id, now); err != nil {
				return err
			}
			if len(infos) == 1 && !infos[0].Live {
				if ferr := s.db.Leases().Forget(tx, key); ferr != nil && !errors.Is(ferr, store.ErrLeaseHeld) {
					return ferr
				}
			} else if live {
				if err := s.db.Hints().Publish(tx, execTopic(id), []byte("expired")); err != nil {
					return err
				}
			}
			return nil
		}
		if _, err := q.Exec(`UPDATE clientexec_sessions SET expires_at_ms = ? WHERE executor_id = ?`,
			expiresAt.UnixMilli(), string(id)); err != nil {
			return err
		}
		tx.OnCommit(func() { ok = true })
		return nil
	})
	return ok, err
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

func (s *Store) PurgeExpired(ctx context.Context, now, callCutoff time.Time) error {
	nowMs := now.UnixMilli()
	cutoffMs := callCutoff.UnixMilli()
	return s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		q := query.Of(tx)

		// 1. Delete expired or dead-holder sessions, settle their open calls,
		// and forget their UUID v4 lease keys.
		if err := s.purgeSessionsTx(tx, now, nowMs); err != nil {
			return err
		}

		// 2. Settle overdue or dead-holder open calls.
		if err := s.settleOpenCallsTx(tx, now, nowMs); err != nil {
			return err
		}

		// 3. Delete ONLY terminal (CallEnded) calls + body log rows past retention.
		rows, err := q.Query(`
			SELECT id, executor_id
			FROM clientexec_calls
			WHERE state = ? AND ended_at_ms IS NOT NULL AND ended_at_ms <= ?
			ORDER BY ended_at_ms ASC, id ASC
			LIMIT 500
		`, int64(domain.CallEnded), cutoffMs)
		if err != nil {
			return err
		}
		var (
			purgeIDs   []string
			purgeExecs []domain.ExecutorID
		)
		for rows.Next() {
			var cid, eid string
			if err := rows.Scan(&cid, &eid); err != nil {
				_ = rows.Close() // closing cursor on scan error
				return err
			}
			purgeIDs = append(purgeIDs, cid)
			purgeExecs = append(purgeExecs, domain.ExecutorID(eid))
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close() // closing cursor on iteration error
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if len(purgeIDs) > 0 {
			args := make([]any, len(purgeIDs))
			for i, id := range purgeIDs {
				args[i] = id
			}
			in := "(?" + strings.Repeat(", ?", len(args)-1) + ")"
			for _, del := range []string{
				`DELETE FROM ` + bodyTable + ` WHERE key IN `,
				`DELETE FROM ` + bodyTable + `_heads WHERE key IN `,
				`DELETE FROM clientexec_calls WHERE id IN `,
			} {
				if _, err := q.Exec(del+in, args...); err != nil {
					return err
				}
			}
			seenExec := map[domain.ExecutorID]bool{}
			for _, eid := range purgeExecs {
				if seenExec[eid] {
					continue
				}
				seenExec[eid] = true
				if ferr := s.db.Leases().Forget(tx, domain.LeaseKey(eid)); ferr != nil && !errors.Is(ferr, store.ErrLeaseHeld) {
					return ferr
				}
			}
		}

		// 4. Keep cleaning legacy 0001 tables for rollback compatibility.
		if _, err := q.Exec(`DELETE FROM client_executor_leases WHERE expires_at_ms <= ?`, nowMs); err != nil {
			return err
		}
		if _, err := q.Exec(`
			DELETE FROM client_executor_chunks
			WHERE call_id IN (SELECT call_id FROM client_executor_calls WHERE updated_at_ms < ?)
		`, cutoffMs); err != nil {
			return err
		}
		_, err = q.Exec(`DELETE FROM client_executor_calls WHERE updated_at_ms < ?`, cutoffMs)
		return err
	})
}

func (s *Store) purgeSessionsTx(tx store.Tx, now time.Time, nowMs int64) error {
	q := query.Of(tx)
	rows, err := q.Query(`SELECT executor_id, epoch, expires_at_ms FROM clientexec_sessions`)
	if err != nil {
		return err
	}
	type sessRow struct {
		id    domain.ExecutorID
		epoch int64
		expMs int64
	}
	var all []sessRow
	for rows.Next() {
		var r sessRow
		var eid string
		if err := rows.Scan(&eid, &r.epoch, &r.expMs); err != nil {
			_ = rows.Close() // closing cursor on scan error
			return err
		}
		r.id = domain.ExecutorID(eid)
		all = append(all, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close() // closing cursor on iteration error
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(all) == 0 {
		return nil
	}
	keys := make([]string, len(all))
	for i, r := range all {
		keys[i] = domain.LeaseKey(r.id)
	}
	byKey, err := leaseMap(tx, s.db, keys)
	if err != nil {
		return err
	}
	for _, r := range all {
		key := domain.LeaseKey(r.id)
		info, ok := byKey[key]
		live := ok && info.Live && info.Ref.Gen == r.epoch
		if live && r.expMs > nowMs {
			continue
		}
		if live {
			// Release the lease BEFORE settling calls so PG serializes behind
			// any in-flight Fenced(holderRef) EnqueueCall.
			if rerr := s.db.Leases().Release(tx, info.Ref); rerr != nil && !errors.Is(rerr, store.ErrLeaseLost) {
				return rerr
			}
		}
		if _, err := q.Exec(`DELETE FROM clientexec_sessions WHERE executor_id = ?`, string(r.id)); err != nil {
			return err
		}
		if err := s.settleExecutorCallsTx(tx, r.id, now); err != nil {
			return err
		}
		if live {
			if err := s.db.Hints().Publish(tx, execTopic(r.id), []byte("expired")); err != nil {
				return err
			}
		}
		if ferr := s.db.Leases().Forget(tx, key); ferr != nil && !errors.Is(ferr, store.ErrLeaseHeld) {
			return ferr
		}
	}
	return nil
}

func (s *Store) WatchExec(ctx context.Context, id domain.ExecutorID) (<-chan struct{}, func()) {
	return s.watch(ctx, execTopic(id))
}

func (s *Store) WatchCall(ctx context.Context, id domain.CallID) (<-chan struct{}, func()) {
	return s.watch(ctx, callTopic(id))
}

func (s *Store) WatchLiveness(ctx context.Context) (<-chan struct{}, func()) {
	return s.watch(ctx, store.LivenessTopic)
}

func (s *Store) watch(ctx context.Context, topic string) (<-chan struct{}, func()) {
	subCtx, cancel := context.WithCancel(ctx)
	hints := s.db.Hints().Subscribe(subCtx, topic)
	wake := make(chan struct{}, 1)
	go func() {
		for range hints {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	}()
	return wake, cancel
}
