package pg

import (
	"context"
	stdsql "database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/app"
	storedata "github.com/mochyai/mochy/internal/store/data"
	"github.com/mochyai/mochy/internal/store/hintbus"
)

// config is parsed from the DSN query; the store's keys are removed before
// pgx sees the rest.
type config struct {
	app       app.Config
	hintFlush time.Duration
	pool      pool
	// newBus builds each instance's bus; nil is the PG bus.
	newBus hintbus.New
	// wrap, set only by this package's tests, wraps the engine (fault
	// injection at COMMIT).
	wrap func(app.Engine) app.Engine
}

// pool is the connection pool. The defaults are the old server's
// (internal/conf Database.WithDefaults): connections are recycled after
// lifetime and reaped after idleTime idle, so the idle limit equals the
// open limit instead of closing what the next burst reopens.
type pool struct {
	maxOpen, maxIdle   int
	lifetime, idleTime time.Duration
}

var defaults = config{
	app:       app.Config{LivenessTTL: app.DefaultLivenessTTL},
	hintFlush: 20 * time.Millisecond,
	pool:      pool{maxOpen: 25, lifetime: 300 * time.Second, idleTime: 120 * time.Second},
}

// parseDSN reads max_tx, liveness_ttl, hint_flush, max_conn_lifetime and
// max_conn_idle_time (Go durations), max_conns and max_idle_conns (an
// unset idle limit follows max_conns), and returns the pgx config of the
// rest. Negative pool values keep database/sql's meaning, as the old
// server passed them on: no open limit, no idle kept, no expiry.
func parseDSN(dsn string) (*pgx.ConnConfig, config, error) {
	c := defaults
	u, err := url.Parse(dsn)
	if err != nil {
		return nil, c, fmt.Errorf("store/pg: dsn: %w", err)
	}
	q := u.Query()
	for key, dst := range map[string]*time.Duration{
		"max_tx": &c.app.MaxTxDuration, "liveness_ttl": &c.app.LivenessTTL, "hint_flush": &c.hintFlush,
		"max_conn_lifetime": &c.pool.lifetime, "max_conn_idle_time": &c.pool.idleTime,
	} {
		if v := q.Get(key); v != "" {
			if *dst, err = time.ParseDuration(v); err != nil {
				return nil, c, fmt.Errorf("store/pg: dsn %s: %w", key, err)
			}
		}
		q.Del(key)
	}
	c.app = c.app.WithDefaults()
	for key, dst := range map[string]*int{"max_conns": &c.pool.maxOpen, "max_idle_conns": &c.pool.maxIdle} {
		if v := q.Get(key); v != "" {
			if *dst, err = strconv.Atoi(v); err != nil {
				return nil, c, fmt.Errorf("store/pg: dsn %s: %w", key, err)
			}
		}
		q.Del(key)
	}
	// 0 is unset, as the old conf read it.
	if c.pool.maxOpen == 0 {
		c.pool.maxOpen = defaults.pool.maxOpen
	}
	if c.pool.maxIdle == 0 {
		c.pool.maxIdle = c.pool.maxOpen
	}
	u.RawQuery = q.Encode()
	pc, err := pgx.ParseConfig(u.String())
	if err != nil {
		return nil, c, fmt.Errorf("store/pg: dsn: %w", err)
	}
	// The client's MaxTxDuration deadline cannot fire in a frozen process;
	// the server then ends the idle Tx and frees its row locks. Positive
	// sub-millisecond durations round up to 1ms because 0 disables the timeout.
	idleMS := c.app.MaxTxDuration.Milliseconds()
	if c.app.MaxTxDuration > 0 && idleMS == 0 {
		idleMS = 1
	}
	pc.RuntimeParams["idle_in_transaction_session_timeout"] = strconv.FormatInt(idleMS, 10)
	return pc, c, nil
}

// engine writes at READ COMMITTED and reads at REPEATABLE READ READ ONLY.
type engine struct{ db *stdsql.DB }

var dialect = storedata.Dialect{Engine: store.EnginePG, Classify: classify, ClassifyCommit: classifyCommit}

// A shutdown reported by LISTEN or another connection can leave a fatal
// error queued even on recently used sockets. Ask pgx to check each one
// before reuse. Only a failed ping makes pgx return driver.ErrBadConn,
// before BEGIN, so no business operation is replayed.
func watchShutdown(pc *pgx.ConnConfig) func(map[string]any, time.Duration) bool {
	var generation atomic.Uint64
	onError := pc.OnPgError
	pc.OnPgError = func(c *pgconn.PgConn, err *pgconn.PgError) bool {
		keep := onError(c, err)
		if !keep && (err.Code == "57P01" || err.Code == "57P02") {
			generation.Add(1)
		}
		return keep
	}
	return func(data map[string]any, idle time.Duration) bool {
		const key = "mochy.shutdown"
		if n := generation.Load(); n != 0 && data[key] != n {
			data[key] = n
			return true
		}
		return idle > time.Second // pgx stdlib's normal ResetSession rule
	}
}

// The listener uses the returned config to share shutdown signals with
// this pool. Isolated schemas start with independent copies of base.
func openPool(base *pgx.ConnConfig, p pool) (*stdsql.DB, *pgx.ConnConfig) {
	pc := base.Copy()
	ping := watchShutdown(pc)
	db := stdlib.OpenDB(*pc, stdlib.OptionShouldPing(func(_ context.Context, p stdlib.ShouldPingParams) bool {
		return ping(p.Conn.PgConn().CustomData(), p.IdleDuration)
	}))
	db.SetMaxOpenConns(p.maxOpen)
	db.SetMaxIdleConns(p.maxIdle)
	db.SetConnMaxLifetime(p.lifetime)
	db.SetConnMaxIdleTime(p.idleTime)
	return db, pc
}

func (e engine) Begin(ctx context.Context) (app.EngineTx, error) {
	return storedata.BeginTx(ctx, e.db, &stdsql.TxOptions{Isolation: stdsql.LevelReadCommitted}, dialect)
}

func (e engine) BeginRead(ctx context.Context) (app.EngineTx, error) {
	return storedata.BeginTx(ctx, e.db, &stdsql.TxOptions{Isolation: stdsql.LevelRepeatableRead, ReadOnly: true}, dialect)
}

func (e engine) Engine() store.Engine { return store.EnginePG }

func (e engine) Close() error { return e.db.Close() }

// retryable SQLSTATEs where the server aborted the transaction before commit:
// deadlock, serialization failure, lock not available (lock_timeout) and
// query cancelled (statement_timeout).
var retryable = map[string]bool{"40P01": true, "40001": true, "55P03": true, "57014": true}

// connLostSQLState reports connection exceptions (excluding 08P01 protocol
// violation and 08007 resolution unknown) and backend shutdown codes. Before
// COMMIT the open transaction rolls back on the server; during COMMIT the WAL
// record may already stand, so classifyCommit keeps them as ErrCommitUnknown.
func connLostSQLState(code string) bool {
	switch code {
	case "08000", "08001", "08003", "08004", "08006", "57P01", "57P02", "57P03":
		return true
	}
	return false
}

// rejected reports data exception (22) and integrity constraint violation
// (23): the server refused the row, and the same row is refused again.
func rejected(code string) bool {
	return strings.HasPrefix(code, "22") || strings.HasPrefix(code, "23")
}

func classify(err error) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		if retryable[pe.Code] || connLostSQLState(pe.Code) {
			return fmt.Errorf("%w: %w", store.ErrRetryable, err)
		}
		if rejected(pe.Code) {
			return fmt.Errorf("%w: %w", store.ErrRejected, err)
		}
		return err
	}
	var ne net.Error
	var ce *pgconn.ConnectError
	if errors.Is(err, driver.ErrBadConn) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) || errors.Is(err, pgconn.ErrConnClosed) || errors.As(err, &ne) || errors.As(err, &ce) {
		return fmt.Errorf("%w: %w", store.ErrRetryable, err)
	}
	return err
}

// classifyCommit: a server transaction error means the server rolled back;
// a lost connection, backend shutdown or cancelled ctx leaves the outcome
// unknown.
func classifyCommit(err error) error {
	if err == nil {
		return nil
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code != "08007" && !connLostSQLState(pe.Code) {
		switch {
		case retryable[pe.Code]:
			return fmt.Errorf("%w: %w", store.ErrRetryable, err)
		case rejected(pe.Code):
			return fmt.Errorf("%w: %w", store.ErrRejected, err)
		}
		return err
	}
	return fmt.Errorf("%w: %w", store.ErrCommitUnknown, err)
}
