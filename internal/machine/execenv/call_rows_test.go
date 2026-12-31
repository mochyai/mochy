//go:build darwin || linux || windows

package execenv_test

import (
	"context"
	"fmt"
	"runtime"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/machine/app"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// Background commands started and ended back to back leave one machine_calls
// row per provider operation and no more: a row count that grew faster than
// the operations, or that retention could not clear, would fill the table of
// a machine that runs commands all day. Each cycle is Start, Read to the
// exit, Kill and Release; the rows the cycles left are all deleted by Sweep
// once they are past retention.
func TestBackToBackCommandsLeaveBoundedCallRows(t *testing.T) {
	const cycles = 40
	matrix.Run(t, []store.Migrations{machinesql.Migrations()}, func(t *testing.T, db store.DB) {
		// The subtest ends, and its cleanups run, before the engine closes.
		t.Run("cycles", func(t *testing.T) { backToBackCycles(t, db, cycles) })
	})
}

func backToBackCycles(t *testing.T, db store.DB, cycles int) {
	subject := newSubject(t, db)
	p := subject.Driver.Provisioner
	key, spec := subject.NewWorld("call-rows")
	ctx := t.Context()
	ref, err := p.Ensure(ctx, key, spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.Destroy(context.Background(), ref); err != nil {
			t.Error(err)
		}
	})
	w, err := p.Open(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}

	rows := func() int {
		t.Helper()
		var n int
		if err := db.Read(ctx, func(_ context.Context, s store.Snapshot) error {
			return query.Of(s).QueryRow("SELECT count(*) FROM machine_calls").Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := rows()
	operations := 0
	for i := range cycles {
		key := execenv.StartKey(fmt.Sprintf("cycle-%03d", i))
		if err := w.Process().Start(ctx, key, shellCmd("echo "+string(key))); err != nil {
			t.Fatal(err)
		}
		operations++
		for off := int64(0); ; {
			chunk, err := w.Process().Read(ctx, key, off, 4096)
			if err != nil {
				t.Fatal(err)
			}
			operations++
			off = chunk.Next
			if chunk.Exit != nil {
				break
			}
		}
		if err := w.Process().Kill(ctx, key, time.Second); err != nil {
			t.Fatal(err)
		}
		if err := w.Process().Release(ctx, key); err != nil {
			t.Fatal(err)
		}
		operations += 2
	}
	if left := rows() - before; left != operations {
		t.Fatalf("%d cycles of %d operations left %d call rows, want one per operation", cycles, operations, left)
	}

	// A process far enough ahead that every call is past retention sweeps
	// them all, in batches.
	clock := logicalclock.New(time.Now().Add(3 * domain.CallRetention))
	st := machinesql.New(db)
	sweeper, err := app.New(app.Config{Tx: db, Bind: st.Bind, Reader: st, Wakeups: st, Sealer: testSealBox(t), Holds: db.Process(),
		Clock: clock, Supported: domain.Supported{Min: domain.ProtocolVersion{Major: 1}, Max: domain.ProtocolVersion{Major: 1, Minor: 9}}})
	if err != nil {
		t.Fatal(err)
	}
	for left := rows(); left > 0; {
		if err := sweeper.Sweep(ctx); err != nil {
			t.Fatal(err)
		}
		next := rows()
		if next >= left {
			t.Fatalf("a sweep past retention kept %d of %d call rows", next, left)
		}
		left = next
	}
}

// shellCmd is script for the world's shell, in the form the contract uses.
func shellCmd(script string) execenv.Cmd {
	if runtime.GOOS == "windows" {
		return execenv.Cmd{Argv: []string{"sh", "-s"}, Stdin: []byte(script)}
	}
	return execenv.Cmd{Argv: []string{"sh", "-c", script}}
}
