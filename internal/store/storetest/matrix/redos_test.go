package matrix

import (
	"context"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/testkit"
)

// TestRedosCountsRealConflicts provokes each engine's real retryable
// conflict through InTx and finds it counted under its cause, while
// both writers still land: on PG two Txs locking two rows in opposite
// order deadlock and the victim is redone; on SQLite a second process's
// write Tx finds the file's write lock held past busy_timeout.
func TestRedosCountsRealConflicts(t *testing.T) {
	t.Parallel()
	t.Run("pg deadlock", func(t *testing.T) {
		t.Parallel()
		var r storetest.Redos
		open := optionsOf([]Option{Wrap(r.Wrap)}).open(store.EnginePG)
		db := openFresh(t, Storage(t, store.EnginePG, suite), open, suite)
		mustPut(t, t.Context(), db, "a", 1)
		mustPut(t, t.Context(), db, "b", 1)
		var locked sync.WaitGroup
		locked.Add(2)
		errs := make(chan error, 2)
		for _, order := range [][2]string{{"a", "b"}, {"b", "a"}} {
			go func() {
				runs := 0
				errs <- db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
					runs++
					if err := bump(tx, order[0]); err != nil {
						return err
					}
					if runs == 1 {
						// both hold their first row before either asks for
						// its second, so they deadlock
						locked.Done()
						locked.Wait()
					}
					return bump(tx, order[1])
				})
			}()
		}
		for range 2 {
			if err := <-errs; err != nil {
				t.Fatalf("InTx: %v", err)
			}
		}
		if c := r.Counts(); c.Deadlock != 1 || c.Total() != 1 {
			t.Fatalf("counts %+v, want one deadlock", c)
		}
		wantVersion(t, db, "a", 3)
		wantVersion(t, db, "b", 3)
	})
	t.Run("sqlite busy", func(t *testing.T) {
		t.Parallel()
		var r storetest.Redos
		open := optionsOf([]Option{Wrap(r.Wrap)}).open(store.EngineSQLite)
		parent := openFresh(t, Storage(t, store.EngineSQLite, suite)+"?busy_timeout=20ms", open, suite)
		// two instances on one file are two processes, each with a writer
		first, second := isolateSame(t, parent), isolateSame(t, parent)
		held, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
		releaseWriter := sync.OnceFunc(func() { close(release) })
		defer releaseWriter()
		go func() {
			done <- first.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
				close(held)
				<-release
				return insert(tx, "first")
			})
		}()
		<-held
		wrote := make(chan error, 1)
		go func() {
			_, err := putIn(t.Context(), second, "second", "v")
			wrote <- err
		}()
		testkit.Eventually(t, "SQLite busy redo", testkit.Patience, func() bool { return r.Counts().Busy > 0 })
		releaseWriter()
		if err := <-done; err != nil {
			t.Fatalf("first: %v", err)
		}
		if err := <-wrote; err != nil {
			t.Fatalf("second, redone after busy: %v", err)
		}
		if c := r.Counts(); c.Deadlock != 0 || c.Serialization != 0 {
			t.Fatalf("counts %+v, want busy only", c)
		}
		for _, k := range []string{"first", "second"} {
			if n := rowsOf(t, first, k); n != 1 {
				t.Fatalf("%d rows of %s, want 1", n, k)
			}
		}
	})
}

// isolateSame attaches one more instance to parent's isolated instance
// "same". On SQLite each is a handle of its own on one file, as another
// process's would be; the parent closes them.
func isolateSame(t *testing.T, parent store.DB) store.DB {
	t.Helper()
	iso, _, err := parent.Isolate(t.Context(), "same")
	if err != nil {
		t.Fatalf("isolate: %v", err)
	}
	return iso
}

func bump(tx store.Tx, k string) error {
	_, err := query.Of(tx).Exec("UPDATE st_kv SET version = version + 1 WHERE k = ?", k)
	return err
}

func insert(tx store.Tx, k string) error {
	_, err := query.Of(tx).Exec("INSERT INTO st_kv (k, v, version) VALUES (?, 'v', 1)", k)
	return err
}

func wantVersion(t *testing.T, db store.DB, k string, want int) {
	t.Helper()
	var got int
	err := db.Read(t.Context(), func(_ context.Context, q store.Snapshot) error {
		return query.Of(q).QueryRow("SELECT version FROM st_kv WHERE k = ?", k).Scan(&got)
	})
	if err != nil || got != want {
		t.Fatalf("version of %s = %d, %v; want %d", k, got, err, want)
	}
}
