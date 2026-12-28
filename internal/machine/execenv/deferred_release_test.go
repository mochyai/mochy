//go:build darwin || linux || windows

package execenv_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
)

func TestKillOfflineDefersRelease(t *testing.T) {
	matrix.Run(t, []store.Migrations{machinesql.Migrations()}, func(t *testing.T, db store.DB) {
		s := newSubject(t, db)
		key, spec := s.NewWorld("deferred-release")
		ref, err := s.Driver.Provisioner.Ensure(t.Context(), key, spec)
		if err != nil {
			t.Fatal(err)
		}
		w, err := s.Driver.Provisioner.Open(t.Context(), ref)
		if err != nil {
			t.Fatal(err)
		}
		const process = execenv.StartKey("pending-release")
		if err := w.Process().Start(t.Context(), process, execenv.Cmd{Script: "echo ready; exec sleep 60"}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Process().Read(t.Context(), process, 0, 4096); err != nil {
			t.Fatal(err)
		}
		s.MakeUnreachable(ref)
		restore := sync.OnceFunc(func() { s.Restore(ref) })
		t.Cleanup(restore)
		for _, stop := range []func() error{
			func() error { return w.Process().Kill(t.Context(), process, time.Millisecond) },
			func() error { return w.Process().Release(t.Context(), process) },
			func() error { return w.Process().Release(t.Context(), process) },
		} {
			if err := stop(); !errors.Is(err, execenv.ErrDeferred) || !errors.Is(err, execenv.ErrUnavailable) {
				t.Fatalf("offline release: %v", err)
			}
		}
		count := func(state domain.CallState) int {
			t.Helper()
			var n int
			if err := db.Read(t.Context(), func(_ context.Context, snap store.Snapshot) error {
				return query.Of(snap).QueryRow("SELECT count(*) FROM machine_calls WHERE op_kind = ? AND state = ?", "process.release", int64(state)).Scan(&n)
			}); err != nil {
				t.Fatal(err)
			}
			return n
		}
		if n := count(domain.CallQueuedState); n != 1 {
			t.Fatalf("%d deferred release rows", n)
		}
		restore()
		testkit.Eventually(t, "deferred release completed", testkit.Patience, func() bool { return count(domain.CallEndedState) == 1 })
		if _, err := w.Process().Read(t.Context(), process, 0, 1); !errors.Is(err, execenv.ErrNotFound) {
			t.Fatalf("released record still readable: %v", err)
		}
	})
}
