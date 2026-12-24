package app_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/app"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/tool"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// streams is one process's execution Service on a real store, with the
// store under it for direct reads.
type streams struct {
	db    store.DB
	exec  *app.Service
	store *executiondata.Store
}

// onStores runs fn on SQLite and, with TEST_DATABASE_DSN, PG.
func onStores(t *testing.T, fn func(t *testing.T, s streams)) {
	ms := []store.Migrations{workdata.Migrations(), executiondata.Migrations()}
	matrix.Run(t, ms, func(t *testing.T, db store.DB) {
		spec := workdomain.KindSpec{MaxAttempts: 3, Timeout: time.Minute, Retention: time.Hour,
			Backoff: workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute}}
		ws := workdata.New(db, workdata.Options{
			Kinds: func(workdomain.KindName) (workdomain.KindSpec, error) { return spec, nil }})
		es, err := executiondata.New(db, executiondata.BatchOptions{})
		if err != nil {
			t.Fatal(err)
		}
		svc, err := app.New(app.Deps{Tx: db, Bind: es.Bind, Leases: db.Leases(), Holds: db.Process(),
			Batcher: es.Batcher(), Tail: es, Hints: db.Hints(), Work: workapp.NewQueue(ws, wallclock.Clock{}), Clock: wallclock.Clock{}})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		var batch sync.WaitGroup
		batchErr := make(chan error, 1)
		batch.Go(func() { batchErr <- es.Batcher().Run(ctx) })
		t.Cleanup(func() {
			cancel()
			batch.Wait()
			if err := <-batchErr; err != nil {
				t.Errorf("batcher: %v", err)
			}
		})
		fn(t, streams{db: db, exec: svc, store: es})
	})
}

// start starts a foreground exec of owner "o" on branch "b" under root.
func (s streams) start(t *testing.T, id kernel.ExecID, kind domain.Kind, root kernel.RunID) kernel.LeaseRef {
	t.Helper()
	_, lease, err := s.exec.Start(t.Context(), app.StartCmd{ID: id, Kind: kind, Delivery: domain.Foreground,
		Owner: "o", Branch: "b", RootRun: root})
	if err != nil {
		t.Fatal(err)
	}
	return *lease
}

// progress reads the tool_progress values durable in exec's stream.
func (s streams) progress(t *testing.T, exec kernel.ExecID) []tool.Progress {
	t.Helper()
	var cs []domain.Chunk
	err := s.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		var err error
		cs, err = s.store.Bind(tx).Stream().ReadRange(ctx, exec, 1, 100)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var out []tool.Progress
	for _, c := range cs {
		var ev runevent.Event
		if c.Kind != domain.ChunkData || json.Unmarshal(c.Payload, &ev) != nil || ev.Name != app.ProgressEvent {
			continue
		}
		var p tool.Progress
		if json.Unmarshal(ev.Value, &p) == nil {
			out = append(out, p)
		}
	}
	return out
}
