package sql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/mochyai/mochy/internal/clientexec/app"
	"github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

func (s *Store) ConfirmCancel(ctx context.Context, id domain.CallID, now time.Time) (app.CancelResult, error) {
	var out app.CancelResult
	var err error
	for range 3 {
		err = s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			q := query.Of(tx)
			var (
				execID, errCode, errMsg                             string
				stateInt, dispatchedInt, cancelReq, outcomeInt, ver int64
			)
			err := q.QueryRow(`
				SELECT executor_id, state, dispatched, cancel_requested, outcome, err_code, err_message, version
				FROM clientexec_calls
				WHERE id = ?`+query.Pick(s.db.Engine(), " FOR UPDATE", ""),
				string(id)).Scan(&execID, &stateInt, &dispatchedInt, &cancelReq, &outcomeInt, &errCode, &errMsg, &ver)
			if err != nil {
				return err
			}
			state := domain.CallState(stateInt)
			if state.Terminal() {
				res := app.CancelResult{
					CanceledBeforeDispatch: false,
					Dispatched:             dispatchedInt != 0,
					Ended:                  true,
					Outcome:                domain.CallOutcome(outcomeInt),
					ErrCode:                errCode,
					ErrMessage:             errMsg,
					ExecutorID:             domain.ExecutorID(execID),
				}
				tx.OnCommit(func() { out = res })
				return nil
			}
			if state == domain.CallQueued {
				r, err := q.Exec(`
					UPDATE clientexec_calls
					SET state = ?, outcome = ?, dispatched = 0, cancel_requested = 1,
					    sealed_headers = NULL, req_body = NULL,
					    err_code = 'canceled', err_message = 'call canceled before dispatch',
					    ended_at_ms = ?, version = version + 1
					WHERE id = ? AND state = ? AND version = ?
				`, int64(domain.CallEnded), int64(domain.OutcomeCancelled), now.UnixMilli(),
					string(id), int64(domain.CallQueued), ver)
				if err != nil {
					return err
				}
				n, err := r.RowsAffected()
				if err != nil {
					return err
				}
				if n == 0 {
					return errVersionConflict
				}
				if err := s.db.Hints().Publish(tx, callTopic(id), []byte("canceled")); err != nil {
					return err
				}
				res := app.CancelResult{
					CanceledBeforeDispatch: true,
					Dispatched:             false,
					Ended:                  true,
					Outcome:                domain.OutcomeCancelled,
					ErrCode:                "canceled",
					ErrMessage:             "call canceled before dispatch",
					ExecutorID:             domain.ExecutorID(execID),
				}
				tx.OnCommit(func() { out = res })
				return nil
			}
			// Call is Dispatched or Streaming: mark cancel_requested and wake holder.
			if cancelReq == 0 {
				r, err := q.Exec(`
					UPDATE clientexec_calls
					SET cancel_requested = 1, version = version + 1
					WHERE id = ? AND state = ? AND version = ?
				`, string(id), stateInt, ver)
				if err != nil {
					return err
				}
				n, err := r.RowsAffected()
				if err != nil {
					return err
				}
				if n == 0 {
					return errVersionConflict
				}
				if err := s.db.Hints().Publish(tx, execTopic(domain.ExecutorID(execID)), []byte("cancel:"+string(id))); err != nil {
					return err
				}
			}
			res := app.CancelResult{
				CanceledBeforeDispatch: false,
				Dispatched:             true,
				Ended:                  false,
				ExecutorID:             domain.ExecutorID(execID),
			}
			tx.OnCommit(func() { out = res })
			return nil
		})
		if !errors.Is(err, errVersionConflict) {
			break
		}
	}
	return out, err
}

func (s *Store) ReadCallPage(ctx context.Context, id domain.CallID, afterSeq kernel.Seq, limit int) (domain.StoredCall, []domain.ResponseChunk, bool, error) {
	var (
		call       domain.StoredCall
		chunks     []domain.ResponseChunk
		holderLive bool
	)
	err := s.db.Read(ctx, func(_ context.Context, snap store.Snapshot) error {
		chunks = nil
		holderLive = true
		row := query.Of(snap).QueryRow(`SELECT `+callSelectCols+` FROM clientexec_calls WHERE id = ?`, string(id))
		c, err := scanCall(row)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return domain.ErrInvalidRequest
			}
			return err
		}
		call = c
		var upTo kernel.Seq
		if limit > 0 {
			upTo = afterSeq + kernel.Seq(limit)
		}
		for rec, rerr := range s.db.Logs().Range(snap, bodyTable, string(id), afterSeq, upTo) {
			if rerr != nil {
				return rerr
			}
			if rec.Type != chunkType || rec.Ver != chunkVer {
				return fmt.Errorf("clientexec: unexpected body event %s v%d", rec.Type, rec.Ver)
			}
			chunks = append(chunks, domain.ResponseChunk{
				Seq:  rec.Seq,
				Data: append([]byte(nil), rec.Data...),
			})
		}
		if !c.State.Terminal() {
			infos, err := s.db.Leases().Get(snap, domain.LeaseKey(c.ExecutorID))
			if err != nil {
				return err
			}
			holderLive = len(infos) == 1 && infos[0].Live && infos[0].Ref.Gen == c.Epoch
		}
		return nil
	})
	return call, chunks, holderLive, err
}

func (s *Store) SettleDeadHolderCall(ctx context.Context, id domain.CallID, now time.Time) (domain.StoredCall, error) {
	var out domain.StoredCall
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		q := query.Of(tx)
		c, err := scanCall(q.QueryRow(`SELECT `+callSelectCols+` FROM clientexec_calls WHERE id = ?`+query.Pick(s.db.Engine(), " FOR UPDATE", ""), string(id)))
		if err != nil {
			return err
		}
		if c.State.Terminal() {
			tx.OnCommit(func() { out = c })
			return nil
		}
		infos, err := s.db.Leases().Get(tx, domain.LeaseKey(c.ExecutorID))
		if err != nil {
			return err
		}
		if len(infos) == 1 && infos[0].Live && infos[0].Ref.Gen == c.Epoch {
			tx.OnCommit(func() { out = c })
			return nil
		}
		outcome := domain.OutcomeExecutorLost
		dispatchedInt := int64(1)
		if c.State == domain.CallQueued {
			outcome = domain.OutcomeAbandoned
			dispatchedInt = 0
		}
		nowMs := now.UnixMilli()
		settled, err := s.endWithDispatchedTx(tx, id, outcome, dispatchedInt, "executor_disconnected", "browser executor holder lost", "holder_lost", nowMs, c.Version)
		if err != nil {
			return err
		}
		if settled {
			c.State = domain.CallEnded
			c.Outcome = outcome
			c.Dispatched = dispatchedInt != 0
			c.ErrCode = "executor_disconnected"
			c.ErrMessage = "browser executor holder lost"
			c.EndedAt = now.UTC()
			c.Version++
		}
		tx.OnCommit(func() { out = c })
		return nil
	})
	return out, err
}

func (s *Store) SettleOverdueCall(ctx context.Context, id domain.CallID, now time.Time) (domain.StoredCall, error) {
	var out domain.StoredCall
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		q := query.Of(tx)
		c, err := scanCall(q.QueryRow(`SELECT `+callSelectCols+` FROM clientexec_calls WHERE id = ?`+query.Pick(s.db.Engine(), " FOR UPDATE", ""), string(id)))
		if err != nil {
			return err
		}
		if c.State.Terminal() || c.Deadline.After(now) {
			tx.OnCommit(func() { out = c })
			return nil
		}
		nowMs := now.UnixMilli()
		settled, err := s.endOpenCallTx(tx, id, domain.OutcomeTimedOut, "request_timeout", "browser relay deadline exceeded", nowMs, c.Version)
		if err != nil {
			return err
		}
		if settled {
			if c.Dispatched {
				if err := s.db.Hints().Publish(tx, execTopic(c.ExecutorID), []byte("cancel:"+string(id))); err != nil {
					return err
				}
			}
			c.State = domain.CallEnded
			c.Outcome = domain.OutcomeTimedOut
			c.ErrCode = "request_timeout"
			c.ErrMessage = "browser relay deadline exceeded"
			c.EndedAt = now.UTC()
			c.Version++
		}
		tx.OnCommit(func() { out = c })
		return nil
	})
	return out, err
}

func (s *Store) settleQueuedCallTx(tx store.Tx, c domain.StoredCall, outcome domain.CallOutcome, errCode, errMsg string, nowMs int64) error {
	_, err := s.endWithDispatchedTx(tx, c.ID, outcome, 0, errCode, errMsg, errCode, nowMs, c.Version)
	return err
}

func (s *Store) endOpenCallTx(tx store.Tx, id domain.CallID, outcome domain.CallOutcome, errCode, errMsg string, nowMs, ver int64) (bool, error) {
	res, err := query.Of(tx).Exec(`
		UPDATE clientexec_calls
		SET state = ?, outcome = ?, sealed_headers = NULL, req_body = NULL,
		    err_code = ?, err_message = ?, ended_at_ms = ?, version = version + 1
		WHERE id = ? AND state <> ? AND version = ?
	`, int64(domain.CallEnded), int64(outcome), errCode, errMsg, nowMs,
		string(id), int64(domain.CallEnded), ver)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 1 {
		if err := s.db.Hints().Publish(tx, callTopic(id), []byte(errCode)); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func (s *Store) endWithDispatchedTx(tx store.Tx, id domain.CallID, outcome domain.CallOutcome, dispatchedInt int64, errCode, errMsg, hint string, nowMs, ver int64) (bool, error) {
	res, err := query.Of(tx).Exec(`
		UPDATE clientexec_calls
		SET state = ?, outcome = ?, dispatched = ?, sealed_headers = NULL, req_body = NULL,
		    err_code = ?, err_message = ?, ended_at_ms = ?, version = version + 1
		WHERE id = ? AND state <> ? AND version = ?
	`, int64(domain.CallEnded), int64(outcome), dispatchedInt, errCode, errMsg, nowMs,
		string(id), int64(domain.CallEnded), ver)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 1 {
		if err := s.db.Hints().Publish(tx, callTopic(id), []byte(hint)); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func (s *Store) settleExecutorCallsTx(tx store.Tx, execID domain.ExecutorID, now time.Time) error {
	q := query.Of(tx)
	rows, err := q.Query(`
		SELECT id, state, version
		FROM clientexec_calls
		WHERE executor_id = ? AND state <> ?
		ORDER BY id`+query.Pick(s.db.Engine(), " FOR UPDATE", ""),
		string(execID), int64(domain.CallEnded))
	if err != nil {
		return err
	}
	type openRow struct {
		id    domain.CallID
		state domain.CallState
		ver   int64
	}
	var open []openRow
	for rows.Next() {
		var (
			cid           string
			stateInt, ver int64
		)
		if err := rows.Scan(&cid, &stateInt, &ver); err != nil {
			_ = rows.Close() // closing cursor on scan error
			return err
		}
		open = append(open, openRow{id: domain.CallID(cid), state: domain.CallState(stateInt), ver: ver})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close() // closing cursor on iteration error
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	nowMs := now.UnixMilli()
	for _, o := range open {
		outcome := domain.OutcomeExecutorLost
		dispatchedInt := int64(1)
		if o.state == domain.CallQueued {
			outcome = domain.OutcomeAbandoned
			dispatchedInt = 0
		}
		if _, err := s.endWithDispatchedTx(tx, o.id, outcome, dispatchedInt, "executor_disconnected", "browser executor disconnected", "executor_disconnected", nowMs, o.ver); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) settleOpenCallsTx(tx store.Tx, now time.Time, nowMs int64) error {
	q := query.Of(tx)
	rows, err := q.Query(`
		SELECT id, executor_id, epoch, state, dispatched, deadline_ms, version
		FROM clientexec_calls
		WHERE state <> ?
		ORDER BY deadline_ms ASC
		LIMIT 500
	`, int64(domain.CallEnded))
	if err != nil {
		return err
	}
	type openCall struct {
		id         domain.CallID
		execID     domain.ExecutorID
		epoch      int64
		state      domain.CallState
		dispatched bool
		deadlineMs int64
		ver        int64
	}
	var open []openCall
	for rows.Next() {
		var (
			cid, eid                                        string
			epoch, stateInt, dispatchedInt, deadlineMs, ver int64
		)
		if err := rows.Scan(&cid, &eid, &epoch, &stateInt, &dispatchedInt, &deadlineMs, &ver); err != nil {
			_ = rows.Close() // closing cursor on scan error
			return err
		}
		open = append(open, openCall{
			id:         domain.CallID(cid),
			execID:     domain.ExecutorID(eid),
			epoch:      epoch,
			state:      domain.CallState(stateInt),
			dispatched: dispatchedInt != 0,
			deadlineMs: deadlineMs,
			ver:        ver,
		})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close() // closing cursor on iteration error
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(open) == 0 {
		return nil
	}
	seenKeys := map[string]bool{}
	var keys []string
	for _, c := range open {
		k := domain.LeaseKey(c.execID)
		if !seenKeys[k] {
			seenKeys[k] = true
			keys = append(keys, k)
		}
	}
	byKey, err := leaseMap(tx, s.db, keys)
	if err != nil {
		return err
	}
	for _, c := range open {
		info, ok := byKey[domain.LeaseKey(c.execID)]
		live := ok && info.Live && info.Ref.Gen == c.epoch
		if !live {
			outcome := domain.OutcomeExecutorLost
			dispatchedInt := int64(1)
			if c.state == domain.CallQueued {
				outcome = domain.OutcomeAbandoned
				dispatchedInt = 0
			}
			if _, err := s.endWithDispatchedTx(tx, c.id, outcome, dispatchedInt, "executor_disconnected", "browser executor holder lost", "holder_lost", nowMs, c.ver); err != nil {
				return err
			}
			continue
		}
		if c.deadlineMs <= nowMs {
			settled, err := s.endOpenCallTx(tx, c.id, domain.OutcomeTimedOut, "request_timeout", "browser relay deadline exceeded", nowMs, c.ver)
			if err != nil {
				return err
			}
			if settled && c.dispatched {
				if err := s.db.Hints().Publish(tx, execTopic(c.execID), []byte("cancel:"+string(c.id))); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanCall(r scanner) (domain.StoredCall, error) {
	var (
		callID, execID, ownerID, callerKey, method, rawURL, boundURL string
		sealed, reqBody                                              []byte
		epoch, callerGen, deadlineMs                                 int64
		stateInt, dispatchedInt, cancelReq, statusCode, outcomeInt   int64
		respHeadersJSON, errCode, errMsg                             string
		createdMs, ver                                               int64
		endedMs                                                      *int64
	)
	if err := r.Scan(
		&callID, &execID, &ownerID, &epoch, &callerKey, &callerGen,
		&method, &rawURL, &boundURL, &sealed, &reqBody, &deadlineMs,
		&stateInt, &dispatchedInt, &cancelReq, &statusCode, &respHeadersJSON,
		&outcomeInt, &errCode, &errMsg, &createdMs, &endedMs, &ver,
	); err != nil {
		return domain.StoredCall{}, err
	}
	var hdr http.Header
	if respHeadersJSON != "" && respHeadersJSON != "{}" {
		if err := json.Unmarshal([]byte(respHeadersJSON), &hdr); err != nil {
			return domain.StoredCall{}, err
		}
	}
	var endedAt time.Time
	if endedMs != nil {
		endedAt = time.UnixMilli(*endedMs).UTC()
	}
	return domain.StoredCall{
		ID:              domain.CallID(callID),
		ExecutorID:      domain.ExecutorID(execID),
		Owner:           kernel.OwnerID(ownerID),
		Epoch:           epoch,
		Caller:          kernel.LeaseRef{Key: callerKey, Gen: callerGen},
		Method:          method,
		URL:             rawURL,
		BoundURL:        boundURL,
		SealedHeaders:   domain.SealedHeaders(append([]byte(nil), sealed...)),
		ReqBody:         append([]byte(nil), reqBody...),
		Deadline:        time.UnixMilli(deadlineMs).UTC(),
		State:           domain.CallState(stateInt),
		Dispatched:      dispatchedInt != 0,
		CancelRequested: cancelReq != 0,
		StatusCode:      int(statusCode),
		RespHeader:      hdr,
		Outcome:         domain.CallOutcome(outcomeInt),
		ErrCode:         errCode,
		ErrMessage:      errMsg,
		CreatedAt:       time.UnixMilli(createdMs).UTC(),
		EndedAt:         endedAt,
		Version:         ver,
	}, nil
}
