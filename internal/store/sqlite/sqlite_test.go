package sqlite

import (
	"context"
	stdsql "database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/app"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest"
)

// testDSN gives the suite its liveness TTL; the Tx bound follows from it.
func testDSN(dir string) string {
	return "sqlite:" + dir + "?liveness_ttl=" + storetest.LivenessTTL.String()
}

func openT(t *testing.T, dsn string) store.DB {
	t.Helper()
	db, err := Open(t.Context(), dsn, []store.Migrations{storetest.Migrations()})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestContract(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	dirs := map[*testing.T]string{}
	storetest.Run(t, func(t *testing.T, ttl time.Duration) store.DB {
		mu.Lock()
		dir, ok := dirs[t]
		if !ok {
			dir = t.TempDir()
			dirs[t] = dir
		}
		mu.Unlock()
		dsn := "sqlite:" + dir
		if ttl != 0 {
			dsn += "?liveness_ttl=" + ttl.String()
		}
		return openT(t, dsn)
	})
}

func TestSecondOpenLocked(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db := openT(t, testDSN(dir))
	if _, err := Open(t.Context(), testDSN(dir), nil); !errors.Is(err, store.ErrLocked) {
		t.Fatalf("second Open in process: err = %v, want ErrLocked", err)
	}
	if err := openInChild(t, dir); err == nil || !errors.Is(err, errChildLocked) {
		t.Fatalf("second process: %v, want it to report ErrLocked", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	openT(t, testDSN(dir))
}

var errChildLocked = errors.New("child reported ErrLocked")

const childEnv = "MOCHY_SQLITE_LOCK_CHILD"

// openInChild runs TestLockChild in a new process against dir.
func openInChild(t *testing.T, dir string) error {
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockChild$", "-test.count=1")
	cmd.Env = append(os.Environ(), childEnv+"="+dir)
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 3 {
		return errChildLocked
	}
	if err != nil {
		return errors.New(err.Error() + ": " + string(out))
	}
	return errors.New("child opened the locked directory")
}

func TestLockChild(t *testing.T) {
	dir := os.Getenv(childEnv)
	if dir == "" {
		t.Skip("only runs as the child of TestSecondOpenLocked")
	}
	db, err := Open(context.Background(), testDSN(dir), nil)
	if errors.Is(err, store.ErrLocked) {
		os.Exit(3)
	}
	if err == nil {
		_ = db.Close()
	}
	os.Exit(4)
}

// TestBusyRetryable: a write lock held by another connection past
// busy_timeout surfaces as ErrRetryable.
func TestBusyRetryable(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// Use storetest.LivenessTTL (6s -> 1.5s MaxTxDuration, 4s redo budget) so
	// multiple 100ms busy_timeout retries exhaust the redo budget with plenty
	// of margin above MaxTxDuration without waiting 26.7s on the 40s default.
	db := openT(t, testDSN(dir)+"&busy_timeout=100ms")
	raw, err := stdsql.Open("sqlite", filepath.Join(dir, "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	conn, err := raw.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	defer conn.ExecContext(context.Background(), "ROLLBACK")
	err = db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec("INSERT INTO store_leases (key, holder, gen, expires_at, released) VALUES ('k', 'h', 1, 0, 0)")
		return err
	})
	if !errors.Is(err, store.ErrRetryable) {
		t.Fatalf("err = %v, want ErrRetryable", err)
	}
}

func TestIsolateCleanupRemovesFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db := openT(t, testDSN(dir))
	iso, cleanup, err := db.Isolate(t.Context(), "replay-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := iso.InTx(t.Context(), func(context.Context, store.Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	cleanup()
	for _, s := range []string{"", "-wal", "-shm"} {
		if _, err := os.Stat(filepath.Join(dir, "isolates", "replay-1.db"+s)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("replay-1.db%s left behind: %v", s, err)
		}
	}
	if _, _, err := db.Isolate(t.Context(), "Bad/ID"); !errors.Is(err, store.ErrInvalidName) {
		t.Errorf("invalid id: err = %v", err)
	}
}

func TestParseDSN(t *testing.T) {
	t.Parallel()
	tests := []struct {
		dsn, dir string
		maxTx    time.Duration
		bad      bool
	}{
		{"sqlite:/var/lib/mochy", "/var/lib/mochy", app.DefaultLivenessTTL / 4, false},
		{"sqlite:///var/lib/mochy/", "/var/lib/mochy", app.DefaultLivenessTTL / 4, false},
		{"sqlite:/d?liveness_ttl=6s", "/d", 1500 * time.Millisecond, false},
		{"file:rel/state?max_tx=3s", "rel/state", 3 * time.Second, false},
		{"sqlite:", "", 0, true},
		{"postgres://x", "", 0, true},
		{"sqlite:/d?max_tx=soon", "", 0, true},
		{"sqlite:/d?busy_timeout=x", "", 0, true},
	}
	for _, tt := range tests {
		dir, c, err := parseDSN(tt.dsn)
		if tt.bad {
			if err == nil {
				t.Errorf("%q: accepted", tt.dsn)
			}
			continue
		}
		if err != nil || dir != tt.dir || c.app.MaxTxDuration != tt.maxTx {
			t.Errorf("%q: dir %q max_tx %v err %v", tt.dsn, dir, c.app.MaxTxDuration, err)
		}
	}
}

// TestRedoContract runs the InTx redo cases with a COMMIT fault on the
// SQLite engine.
func TestRedoContract(t *testing.T) {
	t.Parallel()
	storetest.RunRedo(t, func(t *testing.T, f *storetest.CommitFault) store.DB {
		db, err := open(t.Context(), testDSN(t.TempDir()), []store.Migrations{storetest.Migrations()}, nil, f.Wrap)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	})
}

// TestForeignKeysEnforcedAndCascade verifies that SQLite connections enable
// PRAGMA foreign_keys = ON, rejecting dangling references and executing
// ON DELETE CASCADE.
func TestForeignKeysEnforcedAndCascade(t *testing.T) {
	t.Parallel()
	db := openT(t, testDSN(t.TempDir()))
	ctx := t.Context()

	err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		q := query.Of(tx)
		if _, err := q.Exec(`CREATE TABLE fk_parent (id TEXT PRIMARY KEY)`); err != nil {
			return err
		}
		if _, err := q.Exec(`CREATE TABLE fk_child (
			id TEXT PRIMARY KEY,
			parent_id TEXT NOT NULL REFERENCES fk_parent(id) ON DELETE CASCADE
		)`); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("create tables: %v", err)
	}

	// Dangling FK insert must be rejected as store.ErrRejected.
	err = db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`INSERT INTO fk_child (id, parent_id) VALUES ('c1', 'missing')`)
		return err
	})
	if !errors.Is(err, store.ErrRejected) {
		t.Fatalf("dangling FK insert: err = %v, want store.ErrRejected", err)
	}

	// Valid parent + child insert followed by parent delete must cascade to child.
	err = db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		q := query.Of(tx)
		if _, err := q.Exec(`INSERT INTO fk_parent (id) VALUES ('p1')`); err != nil {
			return err
		}
		if _, err := q.Exec(`INSERT INTO fk_child (id, parent_id) VALUES ('c1', 'p1')`); err != nil {
			return err
		}
		if _, err := q.Exec(`DELETE FROM fk_parent WHERE id = 'p1'`); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("insert and cascade delete: %v", err)
	}

	var fkEnabled int64
	if err := db.Read(ctx, func(_ context.Context, s store.Snapshot) error {
		return query.Of(s).QueryRow(`PRAGMA foreign_keys`).Scan(&fkEnabled)
	}); err != nil {
		t.Fatalf("PRAGMA foreign_keys on reader: %v", err)
	}
	if fkEnabled != 1 {
		t.Fatalf("reader PRAGMA foreign_keys = %d, want 1", fkEnabled)
	}

	var count int64
	if err := db.Read(ctx, func(_ context.Context, s store.Snapshot) error {
		return query.Of(s).QueryRow(`SELECT COUNT(*) FROM fk_child`).Scan(&count)
	}); err != nil {
		t.Fatalf("count children: %v", err)
	}
	if count != 0 {
		t.Fatalf("fk_child count after parent delete = %d, want 0 (ON DELETE CASCADE)", count)
	}
}

// TestFileDSNSpecialChars verifies fileDSN percent-encodes #, ? and % so
// SQLite paths containing those characters open the exact file with WAL and
// PRAGMAs intact.
func TestFileDSNSpecialChars(t *testing.T) {
	t.Parallel()
	dsn := fileDSN("/tmp/a#b?c%20d/store.db", 250, "_txlock=immediate", "journal_mode(WAL)")
	if !strings.HasPrefix(dsn, "file:/tmp/a%23b%3Fc%2520d/store.db?") {
		t.Fatalf("fileDSN = %q, want file: URI with %%, ? and # percent-encoded", dsn)
	}

	dir := filepath.Join(t.TempDir(), "state#1?2%203")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, "store.db")
	eng, err := openEngine(dbPath, 250*time.Millisecond)
	if err != nil {
		t.Fatalf("openEngine(%q): %v", dbPath, err)
	}
	t.Cleanup(func() { _ = eng.Close() })

	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("db file not created at exact path %q: %v", dbPath, err)
	}
	var mode string
	if err := eng.w.QueryRowContext(t.Context(), `PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if !strings.EqualFold(mode, "wal") {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}
	var fk, busy int64
	if err := eng.w.QueryRowContext(t.Context(), `PRAGMA foreign_keys`).Scan(&fk); err != nil {
		t.Fatalf("PRAGMA foreign_keys: %v", err)
	}
	if err := eng.w.QueryRowContext(t.Context(), `PRAGMA busy_timeout`).Scan(&busy); err != nil {
		t.Fatalf("PRAGMA busy_timeout: %v", err)
	}
	if fk != 1 || busy != 250 {
		t.Fatalf("foreign_keys=%d busy_timeout=%d, want 1, 250", fk, busy)
	}

	// Open via full store DSN with '#' in the state directory name.
	hashDir := filepath.Join(t.TempDir(), "mochy#state")
	db := openT(t, testDSN(hashDir))
	var rmode string
	if err := db.Read(t.Context(), func(_ context.Context, s store.Snapshot) error {
		return query.Of(s).QueryRow(`PRAGMA journal_mode`).Scan(&rmode)
	}); err != nil {
		t.Fatalf("Read PRAGMA journal_mode: %v", err)
	}
	if !strings.EqualFold(rmode, "wal") {
		t.Fatalf("Open(# dir) journal_mode = %q, want wal", rmode)
	}
}
