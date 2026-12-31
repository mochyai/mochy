package sql

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

func (s *Store) PurgeExpired(ctx context.Context, now, callCutoff time.Time) error {
	nowMs := now.UnixMilli()
	cutoffMs := callCutoff.UnixMilli()

	// 1. Delete expired or dead-holder sessions, settle their open calls,
	// and forget their UUID v4 lease keys using the global lock order.
	if err := s.purgeExpiredSessions(ctx, now, nowMs); err != nil {
		return err
	}

	return s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		q := query.Of(tx)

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
		return nil
	})
}

func (s *Store) purgeExpiredSessions(ctx context.Context, now time.Time, nowMs int64) error {
	type staleSession struct {
		id    domain.ExecutorID
		epoch int64
		live  bool
	}
	var stale []staleSession
	if err := s.db.Read(ctx, func(_ context.Context, snap store.Snapshot) error {
		stale = nil
		rows, err := query.Of(snap).Query(`SELECT executor_id, epoch, expires_at_ms FROM clientexec_sessions`)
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
		byKey, err := leaseMap(snap, s.db, keys)
		if err != nil {
			return err
		}
		for _, r := range all {
			info, ok := byKey[domain.LeaseKey(r.id)]
			live := ok && info.Live && info.Ref.Gen == r.epoch
			if live && r.expMs > nowMs {
				continue
			}
			stale = append(stale, staleSession{id: r.id, epoch: r.epoch, live: live})
		}
		return nil
	}); err != nil {
		return err
	}
	for _, r := range stale {
		if err := s.cleanupExpiredSession(ctx, r.id, r.epoch, r.live, now); err != nil {
			return err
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
