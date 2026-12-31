package sql

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/kernel"
	relayapp "github.com/mochyai/mochy/internal/relay/app"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

const callSelectCols = `id, executor_id, owner_id, epoch, caller_key, caller_gen,
	method, url, bound_url, sealed_headers, req_body, deadline_ms,
	state, dispatched, cancel_requested, status_code, resp_headers_json,
	outcome, err_code, err_message, created_at_ms, ended_at_ms, version`

func (s *Store) EnqueueCall(ctx context.Context, call domain.StoredCall, holderRef kernel.LeaseRef, now time.Time) error {
	sealed := []byte(call.SealedHeaders)
	if sealed == nil {
		sealed = []byte{}
	}
	reqBody := call.ReqBody
	if reqBody == nil {
		reqBody = []byte{}
	}
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		alive, err := relayapp.CheckCallerTx(tx, s.db, call.Caller)
		if err != nil {
			return err
		}
		if !alive {
			return domain.ErrCallerLost
		}
		q := query.Of(tx)
		var (
			gotOwner        string
			gotEpoch, expMs int64
		)
		err = q.QueryRow(`
			SELECT owner_id, epoch, expires_at_ms
			FROM clientexec_sessions
			WHERE executor_id = ?
		`, string(call.ExecutorID)).Scan(&gotOwner, &gotEpoch, &expMs)
		if errors.Is(err, store.ErrNotFound) {
			return domain.ErrNoExecutor
		}
		if err != nil {
			return err
		}
		if kernel.OwnerID(gotOwner) != call.Owner || gotEpoch != holderRef.Gen || expMs <= now.UnixMilli() {
			return domain.ErrNoExecutor
		}
		infos, err := s.db.Leases().Get(tx, holderRef.Key)
		if err != nil {
			return err
		}
		if len(infos) != 1 || !infos[0].Live || infos[0].Ref.Gen != holderRef.Gen {
			return domain.ErrNoExecutor
		}

		if _, err := q.Exec(`
			INSERT INTO clientexec_calls
				(id, executor_id, owner_id, epoch, caller_key, caller_gen,
				 method, url, bound_url, sealed_headers, req_body, deadline_ms,
				 state, dispatched, cancel_requested, status_code, resp_headers_json,
				 outcome, err_code, err_message, created_at_ms, ended_at_ms, version)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, 0, '{}', ?, '', '', ?, NULL, 1)
		`, string(call.ID), string(call.ExecutorID), string(call.Owner), holderRef.Gen,
			call.Caller.Key, call.Caller.Gen, call.Method, call.URL, call.BoundURL,
			sealed, reqBody, call.Deadline.UnixMilli(),
			int64(domain.CallQueued), int64(domain.OutcomeNone), call.CreatedAt.UnixMilli()); err != nil {
			return err
		}
		if _, err := s.db.Logs().Create(tx, bodyTable, string(call.ID), holderRef.Key, nil); err != nil {
			return err
		}
		return s.db.Hints().Publish(tx, execTopic(call.ExecutorID), []byte(call.ID))
	}, store.Fenced(holderRef))
	if errors.Is(err, store.ErrLeaseLost) {
		return domain.ErrNoExecutor
	}
	return err
}

func (s *Store) ClaimPendingCalls(ctx context.Context, id domain.ExecutorID, holderRef kernel.LeaseRef, limit int, now time.Time) ([]domain.StoredCall, error) {
	if limit <= 0 {
		limit = 1
	}
	var claimed []domain.StoredCall
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		q := query.Of(tx)
		rows, err := q.Query(`
			SELECT `+callSelectCols+`
			FROM clientexec_calls
			WHERE executor_id = ? AND epoch = ? AND state = ?
			ORDER BY created_at_ms ASC
			LIMIT ?
		`, string(id), holderRef.Gen, int64(domain.CallQueued), int64(limit))
		if err != nil {
			return err
		}
		var candidates []domain.StoredCall
		for rows.Next() {
			c, err := scanCall(rows)
			if err != nil {
				_ = rows.Close() // closing cursor on scan error
				return err
			}
			candidates = append(candidates, c)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close() // closing cursor on iteration error
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}

		nowMs := now.UnixMilli()
		var batch []domain.StoredCall
		for _, c := range candidates {
			if c.CancelRequested {
				if err := s.settleQueuedCallTx(tx, c, domain.OutcomeCancelled, "canceled", "call canceled before dispatch", nowMs); err != nil {
					return err
				}
				continue
			}
			alive, err := relayapp.CheckCallerTx(tx, s.db, c.Caller)
			if err != nil {
				return err
			}
			if !alive {
				if err := s.settleQueuedCallTx(tx, c, domain.OutcomeCallerLost, "caller_lost", "caller lease lost", nowMs); err != nil {
					return err
				}
				continue
			}
			if !c.Deadline.After(now) {
				if err := s.settleQueuedCallTx(tx, c, domain.OutcomeTimedOut, "request_timeout", "call expired before dispatch", nowMs); err != nil {
					return err
				}
				continue
			}
			// Burn-on-dispatch: clear sealed_headers and req_body in the same Tx
			// that transitions Queued -> Dispatched.
			res, err := q.Exec(`
				UPDATE clientexec_calls
				SET state = ?, dispatched = 1, sealed_headers = NULL, req_body = NULL, version = version + 1
				WHERE id = ? AND state = ? AND version = ?
			`, int64(domain.CallDispatched), string(c.ID), int64(domain.CallQueued), c.Version)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n == 1 {
				if err := s.db.Hints().Publish(tx, callTopic(c.ID), []byte("dispatched")); err != nil {
					return err
				}
				c.State = domain.CallDispatched
				c.Dispatched = true
				c.Version++
				batch = append(batch, c)
			}
		}
		tx.OnCommit(func() { claimed = batch })
		return nil
	}, store.Fenced(holderRef))
	return claimed, err
}

func (s *Store) CancelRequestedCalls(ctx context.Context, ids []domain.CallID) ([]domain.CallID, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, int64(domain.CallEnded))
	placeholders := make([]string, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args = append(args, string(id))
	}
	sqlText := `SELECT id FROM clientexec_calls WHERE (cancel_requested <> 0 OR state = ?) AND id IN (` + strings.Join(placeholders, ",") + `)`
	var out []domain.CallID
	err := s.db.Read(ctx, func(_ context.Context, snap store.Snapshot) error {
		out = nil
		rows, err := query.Of(snap).Query(sqlText, args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }() // read-only cursor close
		for rows.Next() {
			var cid string
			if err := rows.Scan(&cid); err != nil {
				return err
			}
			out = append(out, domain.CallID(cid))
		}
		return rows.Err()
	})
	return out, err
}

// lockWritableCallTx locks the call row on PG, verifies it is still open and
// not canceled, and checks caller liveness. When the call is already terminal,
// canceled, or caller-lost, it settles if needed and returns ok=false.
func (s *Store) lockWritableCallTx(tx store.Tx, id domain.CallID, caller kernel.LeaseRef, now time.Time) (ver int64, callerLost bool, canceled bool, ok bool, err error) {
	var stateInt, cancelReq int64
	err = query.Of(tx).QueryRow(`
		SELECT state, cancel_requested, version
		FROM clientexec_calls
		WHERE id = ?`+query.Pick(s.db.Engine(), " FOR UPDATE", ""),
		string(id)).Scan(&stateInt, &cancelReq, &ver)
	if errors.Is(err, store.ErrNotFound) {
		return 0, false, true, false, nil
	}
	if err != nil {
		return 0, false, false, false, err
	}
	if domain.CallState(stateInt).Terminal() {
		return ver, false, true, false, nil
	}
	if cancelReq != 0 {
		if _, err := s.endOpenCallTx(tx, id, domain.OutcomeCancelled, "canceled", "call canceled", now.UnixMilli(), ver); err != nil {
			return 0, false, false, false, err
		}
		return ver, false, true, false, nil
	}
	alive, err := relayapp.CheckCallerTx(tx, s.db, caller)
	if err != nil {
		return 0, false, false, false, err
	}
	if !alive {
		if _, err := s.endOpenCallTx(tx, id, domain.OutcomeCallerLost, "caller_lost", "caller lease lost", now.UnixMilli(), ver); err != nil {
			return 0, false, false, false, err
		}
		return ver, true, false, false, nil
	}
	return ver, false, false, true, nil
}

func (s *Store) WriteResponseHead(ctx context.Context, id domain.CallID, holderRef kernel.LeaseRef, caller kernel.LeaseRef, status int, header http.Header, now time.Time) (bool, bool, error) {
	raw, err := json.Marshal(header)
	if err != nil {
		return false, false, err
	}
	var (
		callerLost bool
		canceled   bool
	)
	err = s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		ver, lost, canc, writable, err := s.lockWritableCallTx(tx, id, caller, now)
		if err != nil {
			return err
		}
		if !writable {
			tx.OnCommit(func() { callerLost, canceled = lost, canc })
			return nil
		}
		res, err := query.Of(tx).Exec(`
			UPDATE clientexec_calls
			SET state = ?, status_code = ?, resp_headers_json = ?, version = version + 1
			WHERE id = ? AND state = ? AND version = ?
		`, int64(domain.CallStreaming), int64(status), string(raw), string(id), int64(domain.CallDispatched), ver)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return errVersionConflict
		}
		return s.db.Hints().Publish(tx, callTopic(id), []byte("head"))
	}, store.Fenced(holderRef))
	return callerLost, canceled, err
}

func (s *Store) AppendChunks(ctx context.Context, id domain.CallID, holderRef kernel.LeaseRef, caller kernel.LeaseRef, expectedSeq kernel.Seq, chunks [][]byte, now time.Time) (kernel.Seq, bool, bool, error) {
	if len(chunks) == 0 {
		return expectedSeq, false, false, nil
	}
	evs := make([]store.Event, len(chunks))
	for i, data := range chunks {
		evs[i] = store.Event{Type: chunkType, Ver: chunkVer, Data: data}
	}
	var (
		nextSeq    = expectedSeq
		callerLost bool
		canceled   bool
	)
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		_, lost, canc, writable, err := s.lockWritableCallTx(tx, id, caller, now)
		if err != nil {
			return err
		}
		if !writable {
			tx.OnCommit(func() { callerLost, canceled = lost, canc })
			return nil
		}
		res := s.db.Logs().Append(tx, bodyTable, []store.AppendItem{{
			Key:         string(id),
			ExpectedSeq: expectedSeq,
			Events:      evs,
		}})[0]
		if res.Err != nil {
			return res.Err
		}
		if err := s.db.Hints().Publish(tx, callTopic(id), []byte("chunk")); err != nil {
			return err
		}
		head := res.Head
		tx.OnCommit(func() { nextSeq = head })
		return nil
	}, store.Fenced(holderRef))
	return nextSeq, callerLost, canceled, err
}

func (s *Store) FinishCall(ctx context.Context, id domain.CallID, holderRef kernel.LeaseRef, caller kernel.LeaseRef, expectedSeq kernel.Seq, finalChunks [][]byte, outcome domain.CallOutcome, errCode, errMsg string, now time.Time) (bool, bool, error) {
	var (
		callerLost bool
		canceled   bool
	)
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		q := query.Of(tx)
		var ver int64
		if outcome == domain.OutcomeOK || len(finalChunks) > 0 {
			gotVer, lost, canc, writable, err := s.lockWritableCallTx(tx, id, caller, now)
			if err != nil {
				return err
			}
			if !writable {
				tx.OnCommit(func() { callerLost, canceled = lost, canc })
				return nil
			}
			ver = gotVer
		} else {
			var stateInt int64
			err := q.QueryRow(`SELECT state, version FROM clientexec_calls WHERE id = ?`+query.Pick(s.db.Engine(), " FOR UPDATE", ""),
				string(id)).Scan(&stateInt, &ver)
			if errors.Is(err, store.ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if domain.CallState(stateInt).Terminal() {
				return nil
			}
		}
		if len(finalChunks) > 0 {
			evs := make([]store.Event, len(finalChunks))
			for i, data := range finalChunks {
				evs[i] = store.Event{Type: chunkType, Ver: chunkVer, Data: data}
			}
			res := s.db.Logs().Append(tx, bodyTable, []store.AppendItem{{
				Key:         string(id),
				ExpectedSeq: expectedSeq,
				Events:      evs,
			}})[0]
			if res.Err != nil {
				return res.Err
			}
		}
		res, err := q.Exec(`
			UPDATE clientexec_calls
			SET state = ?, outcome = ?, err_code = ?, err_message = ?,
			    sealed_headers = NULL, req_body = NULL, ended_at_ms = ?, version = version + 1
			WHERE id = ? AND state <> ? AND version = ?
		`, int64(domain.CallEnded), int64(outcome), errCode, errMsg, now.UnixMilli(),
			string(id), int64(domain.CallEnded), ver)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		return s.db.Hints().Publish(tx, callTopic(id), []byte("ended"))
	}, store.Fenced(holderRef))
	return callerLost, canceled, err
}
