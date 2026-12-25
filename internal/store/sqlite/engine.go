package sqlite

import (
	"context"
	stdsql "database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/app"
	storedata "github.com/mochyai/mochy/internal/store/data"
)

// engine is the one write connection (BEGIN IMMEDIATE) and a WAL reader
// pool of one database file.
type engine struct {
	w, r *stdsql.DB
}

var dialect = storedata.Dialect{Engine: store.EngineSQLite, Classify: classify, ClassifyCommit: classifyCommit}

func openEngine(path string, busy time.Duration) (*engine, error) {
	ms := busy.Milliseconds()
	if busy > 0 && ms == 0 {
		ms = 1
	} else if ms < 0 {
		ms = 0
	}
	w, err := stdsql.Open("sqlite", fileDSN(path, ms, "_txlock=immediate",
		"journal_mode(WAL)", "synchronous(NORMAL)", "foreign_keys(ON)"))
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	// The first connection switches the file to WAL before readers attach.
	if err := w.Ping(); err != nil {
		_ = w.Close()
		return nil, classify(err)
	}
	r, err := stdsql.Open("sqlite", fileDSN(path, ms, "", "query_only(true)", "foreign_keys(ON)"))
	if err != nil {
		_ = w.Close()
		return nil, err
	}
	r.SetMaxOpenConns(8)
	return &engine{w: w, r: r}, nil
}

var sqliteURIReplacer = strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23")

func fileDSN(path string, busyMS int64, extra string, pragmas ...string) string {
	q := url.Values{}
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyMS))
	for _, p := range pragmas {
		q.Add("_pragma", p)
	}
	// Use a file: URI with %, ? and # percent-encoded so literal path
	// characters never truncate the URI or drop PRAGMAs/_txlock.
	s := "file:" + sqliteURIReplacer.Replace(filepath.ToSlash(path)) + "?" + q.Encode()
	if extra != "" {
		s += "&" + extra
	}
	return s
}

func (e *engine) Begin(ctx context.Context) (app.EngineTx, error) {
	return storedata.BeginTx(ctx, e.w, nil, dialect)
}

func (e *engine) BeginRead(ctx context.Context) (app.EngineTx, error) {
	return storedata.BeginTx(ctx, e.r, &stdsql.TxOptions{ReadOnly: true}, dialect)
}

func (e *engine) Engine() store.Engine { return store.EngineSQLite }

func (e *engine) poolStats() []obs.PoolStat {
	if e == nil {
		return nil
	}
	out := make([]obs.PoolStat, 0, 2)
	if e.w != nil {
		st := e.w.Stats()
		out = append(out, obs.PoolStat{
			Name:         "sqlite_write",
			InUse:        st.InUse,
			Idle:         st.Idle,
			WaitCount:    st.WaitCount,
			WaitDuration: st.WaitDuration,
		})
	}
	if e.r != nil {
		st := e.r.Stats()
		out = append(out, obs.PoolStat{
			Name:         "sqlite_read",
			InUse:        st.InUse,
			Idle:         st.Idle,
			WaitCount:    st.WaitCount,
			WaitDuration: st.WaitDuration,
		})
	}
	return out
}

func (e *engine) Close() error { return errors.Join(e.r.Close(), e.w.Close()) }

// classify maps BUSY and LOCKED (a held write lock past busy_timeout) and
// an interrupt by the Tx deadline to ErrRetryable, a refused row
// (CONSTRAINT, TOOBIG) to ErrRejected.
func classify(err error) error {
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() & 0xff {
		case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED, sqlite3.SQLITE_INTERRUPT:
			return fmt.Errorf("%w: %w", store.ErrRetryable, err)
		case sqlite3.SQLITE_CONSTRAINT, sqlite3.SQLITE_TOOBIG:
			return fmt.Errorf("%w: %w", store.ErrRejected, err)
		}
	}
	return err
}

// classifyCommit: the database is a local file, so a failed COMMIT has
// rolled back unless the disk failed under it.
func classifyCommit(err error) error {
	var se *sqlite.Error
	if errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_IOERR {
		return fmt.Errorf("%w: %w", store.ErrCommitUnknown, err)
	}
	return classify(err)
}
