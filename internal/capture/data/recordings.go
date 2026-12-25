package data

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"log/slog"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/capture/app"
	"github.com/mochyai/mochy/internal/capture/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// Recordings implements app.RecordingStore: one gzip bundle per recording in
// its own blob store, one capture_recordings row in the store.
type Recordings struct {
	db   store.DB
	blob Blobs
}

// Blobs is the part of blob.Store the recordings use.
type Blobs interface {
	Put(ctx context.Context, key string, r io.Reader, opts blob.PutOpts) (blob.Info, error)
	Get(ctx context.Context, key string, opts blob.GetOpts) (io.ReadCloser, blob.Info, error)
	List(ctx context.Context, prefix string) iter.Seq2[blob.ListEntry, error]
	Delete(ctx context.Context, key string) error
}

var _ Blobs = blob.Store(nil)

var _ app.RecordingStore = (*Recordings)(nil)

// NewRecordings returns the recording store. b may be nil, in which case no
// bundle can be written or read back.
func NewRecordings(db store.DB, b Blobs) *Recordings { return &Recordings{db: db, blob: b} }

var errNoBlobs = errors.New("capture: recording blob storage is unavailable")

// blobPrefix is followed by the UTC day the recording started, which is
// what the retention sweep deletes by.
const blobPrefix = "v2/"

const blobDay = "2006-01-02"

// blobKey derives from the id and the bundle, so a rewrite of the same
// bundle lands on its own key and a changed one on a new key: blobs are
// create-only.
func blobKey(c domain.Capture, sum blob.SHA256) string {
	h := sha256.Sum256(append([]byte(c.ID+"\x00"), sum[:]...))
	return blobPrefix + c.StartedAt.UTC().Format(blobDay) + "/" + hex.EncodeToString(h[:16]) + ".json.gz"
}

const recordingCols = `id, source, owner, thread_id, run_id, started_at, duration_ms, title, preview, model,
	has_error, incomplete, event_count, bytes, name, notes, regression`

// Put writes the bundle, then the row in one statement; the bundle a
// rewrite replaced is deleted after the row moved off it. A crash between
// the two writes leaves a bundle without a row, which the sweep of its day
// deletes.
func (s *Recordings) Put(ctx context.Context, c domain.Capture, events []domain.Event) error {
	if s.blob == nil {
		return errNoBlobs
	}
	domain.SortEvents(events)
	raw, err := json.Marshal(domain.Bundle{SchemaVersion: domain.SchemaVersion, Events: events})
	if err != nil {
		return err
	}
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	if _, err = w.Write(raw); err != nil {
		return err
	}
	if err = w.Close(); err != nil {
		return err
	}
	sum := sha256.Sum256(gz.Bytes())
	key := blobKey(c, sum)
	_, err = s.blob.Put(ctx, key, bytes.NewReader(gz.Bytes()), blob.PutOpts{ContentType: "application/gzip", Size: int64(gz.Len()), SHA256: sum})
	if err != nil && !errors.Is(err, blob.ErrExists) {
		return fmt.Errorf("capture: put bundle %s: %w", c.ID, err)
	}
	incomplete := c.Incomplete
	if incomplete == nil {
		incomplete = []string{}
	}
	reasons, err := json.Marshal(incomplete)
	if err != nil {
		return err
	}
	var replaced string
	err = s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		q := query.Of(tx)
		var old string
		if err := q.QueryRow(`SELECT blob_key FROM capture_recordings WHERE id = ?`, c.ID).Scan(&old); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		_, err := q.Exec(`INSERT INTO capture_recordings (id, source, owner, thread_id, run_id, started_at, duration_ms,
	title, preview, model, has_error, incomplete, event_count, bytes, blob_key)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET source = excluded.source, owner = excluded.owner, thread_id = excluded.thread_id,
	run_id = excluded.run_id, started_at = excluded.started_at, duration_ms = excluded.duration_ms, title = excluded.title,
	preview = excluded.preview, model = excluded.model, has_error = excluded.has_error, incomplete = excluded.incomplete,
	event_count = excluded.event_count, bytes = excluded.bytes, blob_key = excluded.blob_key`,
			c.ID, c.Source, c.UserID, c.ThreadID, c.RunID, c.StartedAt, c.DurationMS, c.Title, c.Preview, c.Model,
			c.HasError, string(reasons), int64(len(events)), int64(gz.Len()), key)
		if err != nil {
			return err
		}
		tx.OnCommit(func() { replaced = old })
		return nil
	})
	if err != nil {
		return fmt.Errorf("capture: put recording %s: %w", c.ID, err)
	}
	if replaced != "" && replaced != key {
		// The row no longer names it; a bundle left behind goes with its day.
		if err := s.blob.Delete(ctx, replaced); err != nil {
			slog.WarnContext(ctx, "capture: delete replaced bundle", "recording", c.ID, "key", replaced, "err", err)
		}
	}
	return nil
}

func (s *Recordings) List(ctx context.Context, q domain.CaptureQuery) ([]domain.Capture, *domain.CaptureCursor, error) {
	var where []string
	var args []any
	for _, f := range []struct{ column, value string }{
		{"id", q.ID}, {"source", q.Source}, {"run_id", q.RunID}, {"thread_id", q.ThreadID}, {"owner", q.UserID}, {"model", q.Model},
	} {
		if f.value != "" {
			where = append(where, f.column+" = ?")
			args = append(args, f.value)
		}
	}
	if q.Regression != nil {
		where = append(where, "regression = ?")
		args = append(args, *q.Regression)
	}
	if q.ErrorsOnly {
		where = append(where, "has_error = ?")
		args = append(args, true)
	}
	if !q.From.IsZero() {
		where = append(where, "started_at >= ?")
		args = append(args, q.From)
	}
	if !q.To.IsZero() {
		where = append(where, "started_at <= ?")
		args = append(args, q.To)
	}
	if q.After != nil {
		where = append(where, "(started_at < ? OR (started_at = ? AND id > ?))")
		args = append(args, q.After.StartedAt, q.After.StartedAt, q.After.ID)
	}
	limit := q.PageSize()
	sql := `SELECT ` + recordingCols + ` FROM capture_recordings`
	if len(where) > 0 {
		sql += ` WHERE ` + strings.Join(where, " AND ")
	}
	sql += ` ORDER BY started_at DESC, id LIMIT ?`
	args = append(args, int64(limit+1))
	out := []domain.Capture{}
	err := s.db.Read(ctx, func(_ context.Context, snap store.Snapshot) error {
		rows, err := query.Of(snap).Query(sql, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanCapture(rows)
			if err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, nil, fmt.Errorf("capture: list recordings: %w", err)
	}
	if len(out) <= limit {
		return out, nil, nil
	}
	out = out[:limit]
	last := out[limit-1]
	return out, &domain.CaptureCursor{StartedAt: last.StartedAt, ID: last.ID}, nil
}

func scanCapture(rows query.Rows) (domain.Capture, error) {
	var c domain.Capture
	var reasons string
	var events int64
	if err := rows.Scan(&c.ID, &c.Source, &c.UserID, &c.ThreadID, &c.RunID, &c.StartedAt, &c.DurationMS, &c.Title, &c.Preview,
		&c.Model, &c.HasError, &reasons, &events, &c.Bytes, &c.Name, &c.Notes, &c.Regression); err != nil {
		return c, err
	}
	c.EventCount = int(events)
	if err := json.Unmarshal([]byte(reasons), &c.Incomplete); err != nil {
		return c, fmt.Errorf("recording %s incomplete %q: %w", c.ID, reasons, err)
	}
	if c.Incomplete == nil {
		c.Incomplete = []string{}
	}
	return c, nil
}

func (s *Recordings) Bundle(ctx context.Context, id string) (io.ReadCloser, error) {
	var key string
	err := s.db.Read(ctx, func(_ context.Context, snap store.Snapshot) error {
		return query.Of(snap).QueryRow(`SELECT blob_key FROM capture_recordings WHERE id = ?`, id).Scan(&key)
	})
	if errors.Is(err, store.ErrNotFound) {
		return nil, domain.ErrCaptureNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("capture: bundle %s: %w", id, err)
	}
	if s.blob == nil {
		return nil, errNoBlobs
	}
	body, _, err := s.blob.Get(ctx, key, blob.Whole)
	if errors.Is(err, blob.ErrNotFound) {
		return nil, domain.ErrCaptureNotFound
	}
	return body, err
}

func (s *Recordings) Annotate(ctx context.Context, id, name, notes string, regression bool) error {
	return s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		res, err := query.Of(tx).Exec(`UPDATE capture_recordings SET name = ?, notes = ?, regression = ? WHERE id = ?`,
			name, notes, regression, id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return domain.ErrCaptureNotFound
		}
		return nil
	})
}

// sweepMaxScan and sweepMaxDeletes bound one retention Sweep pass so a large
// bucket cannot cause unbounded memory growth or indefinite scans; any
// remaining expired objects are collected on subsequent scheduled sweeps.
var (
	sweepMaxScan    = 10000
	sweepMaxDeletes = 1000
)

// Sweep deletes the expired rows, then a bounded batch of bundles from whole
// UTC days before cutoff's, which also collects a bundle whose row was never
// written or was replaced.
func (s *Recordings) Sweep(ctx context.Context, cutoff time.Time) error {
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`DELETE FROM capture_recordings WHERE started_at < ?`, cutoff)
		return err
	})
	if err != nil {
		return fmt.Errorf("capture: sweep rows: %w", err)
	}
	if s.blob == nil {
		return nil
	}
	keep := cutoff.UTC().Format(blobDay)
	var (
		expired []string
		scanned int
	)
	for e, err := range s.blob.List(ctx, blobPrefix) {
		if err != nil {
			return fmt.Errorf("capture: list bundles: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		scanned++
		if day, _, ok := strings.Cut(strings.TrimPrefix(e.Key, blobPrefix), "/"); ok && day < keep {
			expired = append(expired, e.Key)
			if sweepMaxDeletes > 0 && len(expired) >= sweepMaxDeletes {
				break
			}
		}
		if sweepMaxScan > 0 && scanned >= sweepMaxScan {
			break
		}
	}
	for _, key := range expired {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.blob.Delete(ctx, key); err != nil {
			return fmt.Errorf("capture: delete expired bundle %s: %w", key, err)
		}
	}
	return nil
}
