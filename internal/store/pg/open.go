// Package pg is the PostgreSQL store provider for the cloud and selfhost
// forms. Repositories run through database/sql on pgx; LISTEN uses a pgx
// connection of its own. An instance is the schema the connection's
// search_path resolves to, and an isolated instance is a schema named by
// its IsolationID.
package pg

import (
	"context"
	stdsql "database/sql"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"net/url"
	"sync"

	"github.com/jackc/pgx/v5"

	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/app"
	storedata "github.com/mochyai/mochy/internal/store/data"
	"github.com/mochyai/mochy/internal/store/hintbus"
)

// Open migrates the schema the DSN's search_path resolves to, under the
// migration advisory lock: the store's own migrations, then migs. Hints go
// through the PG bus: NOTIFY on a channel of the instance.
func Open(ctx context.Context, dsn string, migs []store.Migrations) (store.DB, error) {
	return open(ctx, dsn, migs, nil, nil)
}

// OpenWith is Open whose instances, isolated ones included, each take
// their bus from newBus, nil being the provider's own; the instance's ID
// is its database and schema.
func OpenWith(newBus hintbus.New) func(ctx context.Context, dsn string, migs []store.Migrations) (store.DB, error) {
	return OpenWrapped(newBus, nil)
}

// OpenWrapped is OpenWith whose instances' engines wrap wraps, when set;
// only tests set it, to inject faults at COMMIT (storetest.CommitFault).
func OpenWrapped(newBus hintbus.New, wrap func(app.Engine) app.Engine) func(ctx context.Context, dsn string, migs []store.Migrations) (store.DB, error) {
	return func(ctx context.Context, dsn string, migs []store.Migrations) (store.DB, error) {
		return open(ctx, dsn, migs, newBus, wrap)
	}
}

func open(ctx context.Context, dsn string, migs []store.Migrations, newBus hintbus.New, wrap func(app.Engine) app.Engine) (store.DB, error) {
	pc, cfg, err := parseDSN(dsn)
	if err != nil {
		return nil, err
	}
	cfg.newBus, cfg.wrap = newBus, wrap
	db, err := openInstance(ctx, pc, cfg, migs, nil)
	if err != nil {
		return nil, err // not a nil *DB in a non-nil store.DB
	}
	return db, nil
}

// On is dsn naming database name on the same server, every other setting
// kept: its dbname parameter, which outranks the path (the old conf
// Database.On). dsn is a postgres:// or postgresql:// URL.
func On(dsn, name string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return "", errors.New("store/pg: On needs a postgres:// URL DSN")
	}
	q := u.Query()
	q.Set("dbname", name)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// DB is one PG instance: the DSN's schema, or an isolated schema.
type DB struct {
	*app.DB
	pc       *pgx.ConnConfig
	cfg      config
	migs     []store.Migrations
	pool     *stdsql.DB
	schema   string
	parent   *DB // set on an isolated instance only
	once     sync.Once
	closeErr error
}

func openInstance(ctx context.Context, base *pgx.ConnConfig, cfg config, migs []store.Migrations, parent *DB) (*DB, error) {
	pool, pc := openPool(base, cfg.pool)
	in, err := instanceOf(ctx, pool)
	if err != nil {
		return nil, errors.Join(err, pool.Close())
	}
	b, err := newBus(ctx, cfg, hintbus.Instance{ID: in.db + "/" + in.schema, Builtin: func(ctx context.Context) (hintbus.Bus, error) {
		b, err := startBus(ctx, pool, pc, hintChannel(in.schema), cfg.hintFlush)
		if err != nil {
			return nil, fmt.Errorf("store/pg: hint listener: %w", err)
		}
		return b, nil
	}})
	if err != nil {
		return nil, errors.Join(err, pool.Close())
	}
	r := storedata.NewRepos(store.EnginePG)
	all := append([]store.Migrations{storedata.Migrations()}, migs...)
	var eng app.Engine = engine{pool}
	if cfg.wrap != nil {
		eng = cfg.wrap(eng)
	}
	inner, err := app.Bootstrap(ctx, app.Ports{
		Engine: eng, Hints: b, Lock: migrationLock{pc, lockKey(in.schema)},
		Ledger: r.Ledger, Leases: r.Leases, Processes: r.Processes, Logs: r.Logs,
	}, all, cfg.app)
	if err != nil {
		return nil, errors.Join(err, b.Close(), pool.Close())
	}
	return &DB{DB: inner, pc: base, cfg: cfg, migs: migs, pool: pool, schema: in.schema, parent: parent}, nil
}

// newBus is the instance's bus: cfg.newBus's, else the PG bus.
func newBus(ctx context.Context, cfg config, in hintbus.Instance) (hintbus.Bus, error) {
	if cfg.newBus == nil {
		return in.Builtin(ctx)
	}
	return cfg.newBus(ctx, in)
}

type instance struct{ db, schema string }

// instanceOf names the instance the pool's search_path resolves to.
func instanceOf(ctx context.Context, pool *stdsql.DB) (instance, error) {
	var db string
	var schema *string
	if err := pool.QueryRowContext(ctx, "SELECT current_database(), current_schema()").Scan(&db, &schema); err != nil {
		return instance{}, classify(err)
	}
	if schema == nil {
		return instance{}, errors.New("store/pg: search_path names no existing schema")
	}
	return instance{db: db, schema: *schema}, nil
}

// PoolStats snapshots the PostgreSQL connection pool statistics.
func (d *DB) PoolStats() []obs.PoolStat {
	if d == nil || d.pool == nil {
		return nil
	}
	st := d.pool.Stats()
	return []obs.PoolStat{{
		Name:         "pg",
		InUse:        st.InUse,
		Idle:         st.Idle,
		WaitCount:    st.WaitCount,
		WaitDuration: st.WaitDuration,
	}}
}

// Close is safe to call more than once.
func (d *DB) Close() error {
	d.once.Do(func() { d.closeErr = d.DB.Close() })
	return d.closeErr
}

// hintChannel scopes NOTIFY to the instance's schema; the hash keeps the
// name within PG's 63-byte identifier limit.
func hintChannel(schema string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(schema)) // fnv64a.Write never fails
	return fmt.Sprintf("mochy_hint_%016x", h.Sum64())
}

// lockKey is the advisory-lock key of the instance's migrations.
func lockKey(schema string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("mochy-migrate:" + schema)) // fnv64a.Write never fails
	return int64(h.Sum64())
}

// migrationLock is a session advisory lock held on a connection of its
// own, outside the pool, while Bootstrap migrates on the pool: a pool of
// one connection migrates too.
type migrationLock struct {
	pc  *pgx.ConnConfig
	key int64
}

func (l migrationLock) Lock(ctx context.Context) (func(), error) {
	conn, err := pgx.ConnectConfig(ctx, l.pc)
	if err != nil {
		return nil, classify(err)
	}
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", l.key); err != nil {
		_ = conn.Close(context.Background())
		return nil, classify(err)
	}
	return func() {
		var unlocked bool
		if err := conn.QueryRow(context.Background(), "SELECT pg_advisory_unlock($1)", l.key).Scan(&unlocked); err != nil {
			slog.Warn("store/pg: migration advisory unlock failed", "key", l.key, "err", err)
		} else if !unlocked {
			slog.Warn("store/pg: migration advisory lock was not held on unlock", "key", l.key)
		}
		_ = conn.Close(context.Background())
	}, nil
}
