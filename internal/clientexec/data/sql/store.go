// Package sql persists browser executor leases and cross-replica relay calls on
// the dual-engine store seam (SQLite and PostgreSQL).
package sql

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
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

const cleanupTimeout = 5 * time.Second

// cleanupCtx bounds post-disconnect/post-cancel durable writes when the caller's
// request context has already been canceled.
func cleanupCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx.Err() == nil {
		return ctx, func() {}
	}
	return context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
}

func (s *Store) RegisterLease(ctx context.Context, lease domain.Lease) error {
	return s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		q := query.Of(tx)
		_, err := q.Exec(`
			INSERT INTO client_executor_leases
				(executor_id, owner_id, instance_id, holder_id, expires_at_ms, created_at_ms)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (executor_id) DO UPDATE SET
				owner_id = excluded.owner_id,
				instance_id = excluded.instance_id,
				holder_id = excluded.holder_id,
				expires_at_ms = excluded.expires_at_ms
		`, string(lease.ExecutorID), string(lease.Owner), string(lease.InstanceID),
			lease.Holder, lease.ExpiresAt.UnixMilli(), lease.CreatedAt.UnixMilli())
		return err
	})
}

func (s *Store) RenewLease(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, instance domain.InstanceID, now, expiresAt time.Time) (bool, error) {
	var ok bool
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		q := query.Of(tx)
		res, err := q.Exec(`
			UPDATE client_executor_leases
			SET expires_at_ms = ?
			WHERE executor_id = ? AND owner_id = ? AND instance_id = ? AND expires_at_ms > ?
		`, expiresAt.UnixMilli(), string(id), string(owner), string(instance), now.UnixMilli())
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		renewed := n > 0
		tx.OnCommit(func() { ok = renewed })
		return nil
	})
	return ok, err
}

func (s *Store) RevokeLease(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, instance domain.InstanceID) (bool, error) {
	ctx, cancel := cleanupCtx(ctx)
	defer cancel()
	var ok bool
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		q := query.Of(tx)
		var (
			res query.Result
			err error
		)
		if instance != "" {
			res, err = q.Exec(`
				DELETE FROM client_executor_leases
				WHERE executor_id = ? AND owner_id = ? AND instance_id = ?
			`, string(id), string(owner), string(instance))
		} else {
			res, err = q.Exec(`
				DELETE FROM client_executor_leases
				WHERE executor_id = ? AND owner_id = ?
			`, string(id), string(owner))
		}
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		removed := n > 0
		if removed {
			if err := s.db.Hints().Publish(tx, execTopic(id), []byte("revoked")); err != nil {
				return err
			}
		}
		tx.OnCommit(func() { ok = removed })
		return nil
	})
	return ok, err
}

func (s *Store) ActiveLeases(ctx context.Context, owner kernel.OwnerID, now time.Time) ([]domain.Lease, error) {
	var out []domain.Lease
	err := s.db.Read(ctx, func(_ context.Context, snap store.Snapshot) error {
		out = nil
		rows, err := query.Of(snap).Query(`
			SELECT executor_id, owner_id, instance_id, holder_id, expires_at_ms, created_at_ms
			FROM client_executor_leases
			WHERE owner_id = ? AND expires_at_ms > ?
			ORDER BY expires_at_ms DESC, created_at_ms DESC
		`, string(owner), now.UnixMilli())
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }() // read-only cursor close
		for rows.Next() {
			var (
				execID, ownerID, instID, holder string
				expMs, createdMs                int64
			)
			if err := rows.Scan(&execID, &ownerID, &instID, &holder, &expMs, &createdMs); err != nil {
				return err
			}
			out = append(out, domain.Lease{
				ExecutorID: domain.ExecutorID(execID),
				Owner:      kernel.OwnerID(ownerID),
				InstanceID: domain.InstanceID(instID),
				Holder:     holder,
				ExpiresAt:  time.UnixMilli(expMs).UTC(),
				CreatedAt:  time.UnixMilli(createdMs).UTC(),
			})
		}
		return rows.Err()
	})
	return out, err
}

func (s *Store) EnqueueCall(ctx context.Context, call domain.StoredCall) error {
	body := call.Body
	if body == nil {
		body = []byte{}
	}
	sealed := []byte(call.SealedHeaders)
	if sealed == nil {
		sealed = []byte{}
	}
	return s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`
			INSERT INTO client_executor_calls
				(call_id, executor_id, owner_id, method, url, allowed_base_url,
				 sealed_headers, body, timeout_ms, state, status_code, resp_headers_json,
				 err_code, err_message, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, '{}', '', '', ?, ?)
		`, string(call.ID), string(call.ExecutorID), string(call.Owner), call.Method, call.URL,
			call.AllowedBaseURL, sealed, body, call.TimeoutMs, string(domain.CallPending),
			call.CreatedAt.UnixMilli(), call.UpdatedAt.UnixMilli())
		if err != nil {
			return err
		}
		return s.db.Hints().Publish(tx, execTopic(call.ExecutorID), []byte(call.ID))
	})
}

func (s *Store) ClaimPendingCalls(ctx context.Context, id domain.ExecutorID, limit int, now time.Time) ([]domain.StoredCall, error) {
	if limit <= 0 {
		limit = 1
	}
	var claimed []domain.StoredCall
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		q := query.Of(tx)
		rows, err := q.Query(`
			SELECT call_id, executor_id, owner_id, method, url, allowed_base_url,
			       sealed_headers, body, timeout_ms, state, status_code, resp_headers_json,
			       err_code, err_message, created_at_ms, updated_at_ms
			FROM client_executor_calls
			WHERE executor_id = ? AND state = ?
			ORDER BY created_at_ms ASC
			LIMIT ?
		`, string(id), string(domain.CallPending), int64(limit))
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
		var batch []domain.StoredCall
		for _, c := range candidates {
			res, err := q.Exec(`
				UPDATE client_executor_calls
				SET state = ?, updated_at_ms = ?
				WHERE call_id = ? AND state = ?
			`, string(domain.CallDispatched), now.UnixMilli(), string(c.ID), string(domain.CallPending))
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n == 1 {
				c.State = domain.CallDispatched
				c.UpdatedAt = now
				batch = append(batch, c)
			}
		}
		tx.OnCommit(func() { claimed = batch })
		return nil
	})
	return claimed, err
}

func (s *Store) CanceledCalls(ctx context.Context, ids []domain.CallID) ([]domain.CallID, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, string(domain.CallCanceled))
	placeholders := make([]string, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args = append(args, string(id))
	}
	sqlText := `SELECT call_id FROM client_executor_calls WHERE state = ? AND call_id IN (` + strings.Join(placeholders, ",") + `)`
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

func (s *Store) WriteResponseHead(ctx context.Context, id domain.CallID, status int, header http.Header, now time.Time) error {
	raw, err := json.Marshal(header)
	if err != nil {
		return err
	}
	return s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`
			UPDATE client_executor_calls
			SET state = ?, status_code = ?, resp_headers_json = ?, updated_at_ms = ?
			WHERE call_id = ? AND state IN (?, ?)
		`, string(domain.CallStreaming), int64(status), string(raw), now.UnixMilli(),
			string(id), string(domain.CallPending), string(domain.CallDispatched))
		if err != nil {
			return err
		}
		return s.db.Hints().Publish(tx, callTopic(id), []byte("head"))
	})
}

func (s *Store) AppendChunk(ctx context.Context, id domain.CallID, seq int64, data []byte) error {
	return s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`
			INSERT INTO client_executor_chunks (call_id, seq, data)
			VALUES (?, ?, ?)
			ON CONFLICT (call_id, seq) DO NOTHING
		`, string(id), seq, data)
		if err != nil {
			return err
		}
		return s.db.Hints().Publish(tx, callTopic(id), []byte("chunk"))
	})
}

func (s *Store) FinishCall(ctx context.Context, id domain.CallID, execID domain.ExecutorID, state domain.CallState, errCode, errMsg string, now time.Time) error {
	if state == domain.CallCanceled {
		var cancel context.CancelFunc
		ctx, cancel = cleanupCtx(ctx)
		defer cancel()
	}
	return s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		res, err := query.Of(tx).Exec(`
			UPDATE client_executor_calls
			SET state = ?, err_code = ?, err_message = ?, updated_at_ms = ?
			WHERE call_id = ? AND state NOT IN (?, ?, ?)
		`, string(state), errCode, errMsg, now.UnixMilli(),
			string(id), string(domain.CallDone), string(domain.CallFailed), string(domain.CallCanceled))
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
		if err := s.db.Hints().Publish(tx, callTopic(id), []byte(state)); err != nil {
			return err
		}
		if state == domain.CallCanceled && execID != "" {
			return s.db.Hints().Publish(tx, execTopic(execID), []byte("cancel:"+string(id)))
		}
		return nil
	})
}

func (s *Store) ReadCall(ctx context.Context, id domain.CallID, afterSeq int64) (domain.StoredCall, []domain.ResponseChunk, error) {
	var (
		call   domain.StoredCall
		chunks []domain.ResponseChunk
	)
	err := s.db.Read(ctx, func(_ context.Context, snap store.Snapshot) error {
		chunks = nil
		q := query.Of(snap)
		row := q.QueryRow(`
			SELECT call_id, executor_id, owner_id, method, url, allowed_base_url,
			       sealed_headers, body, timeout_ms, state, status_code, resp_headers_json,
			       err_code, err_message, created_at_ms, updated_at_ms
			FROM client_executor_calls
			WHERE call_id = ?
		`, string(id))
		c, err := scanCall(row)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return domain.ErrInvalidRequest
			}
			return err
		}
		call = c
		rows, err := q.Query(`
			SELECT seq, data
			FROM client_executor_chunks
			WHERE call_id = ? AND seq > ?
			ORDER BY seq ASC
		`, string(id), afterSeq)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }() // read-only cursor close
		for rows.Next() {
			var (
				seq  int64
				data []byte
			)
			if err := rows.Scan(&seq, &data); err != nil {
				return err
			}
			chunks = append(chunks, domain.ResponseChunk{Seq: seq, Data: append([]byte(nil), data...)})
		}
		return rows.Err()
	})
	return call, chunks, err
}

func (s *Store) PurgeExpired(ctx context.Context, now, callCutoff time.Time) error {
	return s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		q := query.Of(tx)
		if _, err := q.Exec(`DELETE FROM client_executor_leases WHERE expires_at_ms <= ?`, now.UnixMilli()); err != nil {
			return err
		}
		if _, err := q.Exec(`
			DELETE FROM client_executor_chunks
			WHERE call_id IN (SELECT call_id FROM client_executor_calls WHERE updated_at_ms < ?)
		`, callCutoff.UnixMilli()); err != nil {
			return err
		}
		_, err := q.Exec(`DELETE FROM client_executor_calls WHERE updated_at_ms < ?`, callCutoff.UnixMilli())
		return err
	})
}

func (s *Store) WatchExec(ctx context.Context, id domain.ExecutorID) (<-chan struct{}, func()) {
	return s.watch(ctx, execTopic(id))
}

func (s *Store) WatchCall(ctx context.Context, id domain.CallID) (<-chan struct{}, func()) {
	return s.watch(ctx, callTopic(id))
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

type scanner interface {
	Scan(dest ...any) error
}

func scanCall(r scanner) (domain.StoredCall, error) {
	var (
		callID, execID, ownerID, method, rawURL, baseURL string
		sealed, body                                     []byte
		timeoutMs, statusCode, createdMs, updatedMs      int64
		state, respHeadersJSON, errCode, errMsg          string
	)
	if err := r.Scan(
		&callID, &execID, &ownerID, &method, &rawURL, &baseURL,
		&sealed, &body, &timeoutMs, &state, &statusCode, &respHeadersJSON,
		&errCode, &errMsg, &createdMs, &updatedMs,
	); err != nil {
		return domain.StoredCall{}, err
	}
	var hdr http.Header
	if respHeadersJSON != "" && respHeadersJSON != "{}" {
		if err := json.Unmarshal([]byte(respHeadersJSON), &hdr); err != nil {
			return domain.StoredCall{}, err
		}
	}
	return domain.StoredCall{
		ID:             domain.CallID(callID),
		ExecutorID:     domain.ExecutorID(execID),
		Owner:          kernel.OwnerID(ownerID),
		Method:         method,
		URL:            rawURL,
		AllowedBaseURL: baseURL,
		SealedHeaders:  domain.SealedHeaders(append([]byte(nil), sealed...)),
		Body:           append([]byte(nil), body...),
		TimeoutMs:      timeoutMs,
		State:          domain.CallState(state),
		StatusCode:     int(statusCode),
		RespHeader:     hdr,
		ErrCode:        errCode,
		ErrMessage:     errMsg,
		CreatedAt:      time.UnixMilli(createdMs).UTC(),
		UpdatedAt:      time.UnixMilli(updatedMs).UTC(),
	}, nil
}
