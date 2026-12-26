package data_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

func testToolSnapshotsAndReadMessages(t *testing.T, f *fixture) {
	ctx := t.Context()
	snapRead := wire.ToolSnapshot{
		Hash:          f.id + "-h-read",
		Name:          "Read",
		Desc:          "Read a file",
		ParamsJSON:    json.RawMessage(`{"additionalProperties":false,"properties":{"path":{"type":"string"}},"required":["path"],"type":"object"}`),
		CompatVersion: 1,
	}
	snapPing := wire.ToolSnapshot{
		Hash:          f.id + "-h-ping",
		Name:          "Ping",
		Desc:          "No args",
		CompatVersion: 2,
	}
	snapRollback := wire.ToolSnapshot{
		Hash:          f.id + "-h-rollback",
		Name:          "Aborted",
		Desc:          "Never committed",
		CompatVersion: 1,
	}

	// 1. Rolled-back Tx must neither persist to DB nor pollute the Store cache.
	errRollback := errors.New("intentional rollback")
	err := f.atomic().Do(ctx, func(r app.Repos) error {
		if err := app.PutSnapshots(ctx, r, []wire.ToolSnapshot{snapRollback}, t0); err != nil {
			return err
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("rollback tx err = %v, want %v", err, errRollback)
	}
	if err := f.st.View(ctx, func(ctx context.Context, r app.Reads) error {
		got, err := r.Snapshots().Get(ctx, []string{snapRollback.Hash})
		if err != nil {
			return err
		}
		if len(got) != 0 {
			t.Fatalf("rolled-back snapshot leaked: %+v", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Committed Put persists across Store instances, preserving nil vs JSON ParamsJSON.
	f.do(t, func(r app.Repos) error {
		return app.PutSnapshots(ctx, r, []wire.ToolSnapshot{snapRead, snapPing}, t0)
	})

	otherStore := conversationdata.New(f.db, wire.NewRegistry())
	if err := otherStore.View(ctx, func(ctx context.Context, r app.Reads) error {
		got, err := r.Snapshots().Get(ctx, []string{snapRead.Hash, snapPing.Hash, "missing"})
		if err != nil {
			return err
		}
		want := map[string]wire.ToolSnapshot{
			snapRead.Hash: snapRead,
			snapPing.Hash: snapPing,
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("cross-store Get = %#v, want %#v", got, want)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 3. ReadMessages loads snapshots from ALL ContextEpoch & ContextDelta nodes
	// on the branch path within the same read snapshot, and BranchRows folds InstructionsHash.
	tree, root := f.tree("snap"), f.branch("snap-root")
	f.openRoot(t, tree, root)
	l := f.acquire(t, root)
	newInstr := "updated instructions"
	entries := []wire.Entry{
		user(f.node("u1"), "hello"),
		wire.Node{
			ID:     f.node("e1"),
			Role:   wire.RoleInjection,
			Origin: wire.Origin{Run: "r1"},
			Parts:  wire.Parts{wire.Text{Text: "env"}},
			ContextEpoch: &wire.ContextEpoch{
				Tools:            []wire.ToolRef{{Name: snapRead.Name, Hash: snapRead.Hash}},
				Instructions:     "initial instructions",
				InstructionsHash: "ih-initial",
				Reason:           wire.EpochReasonInitial,
			},
		},
		assistant(f.node("a1"), "hi"),
		wire.Node{
			ID:     f.node("d1"),
			Role:   wire.RoleInjection,
			Origin: wire.Origin{Run: "r2"},
			ContextDelta: &wire.ContextDelta{
				AddTools:         []wire.ToolRef{{Name: snapPing.Name, Hash: snapPing.Hash}},
				SetInstructions:  &newInstr,
				InstructionsHash: "ih-updated",
			},
		},
	}
	if _, err := f.append(root, 1, &l, entries...); err != nil {
		t.Fatal(err)
	}
	f.release(t, l)

	otherSvc := app.NewService(otherStore.Bind, otherStore)
	h, err := otherSvc.ReadMessages(ctx, root)
	if err != nil {
		t.Fatalf("ReadMessages: %v", err)
	}
	wantSnaps := map[string]wire.ToolSnapshot{
		snapRead.Hash: snapRead,
		snapPing.Hash: snapPing,
	}
	if !reflect.DeepEqual(h.Snapshots, wantSnaps) {
		t.Fatalf("ReadMessages Snapshots = %#v, want %#v", h.Snapshots, wantSnaps)
	}

	rows, err := otherSvc.BranchRows(ctx, "owner", root)
	if err != nil {
		t.Fatalf("BranchRows: %v", err)
	}
	if rows.InstructionsHash != "ih-updated" {
		t.Fatalf("BranchRows.InstructionsHash = %q, want %q", rows.InstructionsHash, "ih-updated")
	}
	if len(rows.Rows) != 2 {
		t.Fatalf("visible rows = %d, want 2 (RoleInjection nodes hidden)", len(rows.Rows))
	}

	// 4. Native Import with ToolSnapshots + ContextEpoch commits atomically.
	snapImp := wire.ToolSnapshot{Hash: f.id + "-h-imp", Name: "Grep", Desc: "search", CompatVersion: 1}
	encode := func(e wire.Entry) wire.RawEntry {
		raw, err := wire.Encode(e)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	impOwner := kernel.OwnerID("owner-" + f.id)
	imp := app.NewImport(f.deps(logicalclock.New(t0)), f.db.Process(), 10)
	results, err := imp.Do(ctx, kernel.Principal{Owner: impOwner}, "sync", 1, func(context.Context, int) (app.ImportItem, error) {
		return app.ImportItem{
			Key: f.id + "-sync-1",
			ImportContent: domain.ImportContent{
				Title: "Synced Branch",
				Raw: []wire.RawEntry{
					encode(user("orig-u1", "from cloud A")),
					encode(wire.Node{
						ID:   "orig-e1",
						Role: wire.RoleInjection,
						ContextEpoch: &wire.ContextEpoch{
							Tools:            []wire.ToolRef{{Name: snapImp.Name, Hash: snapImp.Hash}},
							Instructions:     "synced prompt",
							InstructionsHash: "ih-synced",
							Reason:           wire.EpochReasonInitial,
						},
					}),
				},
				ToolSnapshots: []wire.ToolSnapshot{snapImp},
			},
		}, nil
	})
	if err != nil {
		t.Fatalf("Import.Do: %v", err)
	}
	if len(results) != 1 || results[0].Err != nil {
		t.Fatalf("Import results = %+v", results)
	}
	impHist, err := otherSvc.ReadMessages(ctx, results[0].Branch)
	if err != nil {
		t.Fatalf("ReadMessages(imported): %v", err)
	}
	if got, ok := impHist.Snapshots[snapImp.Hash]; !ok || !reflect.DeepEqual(got, snapImp) {
		t.Fatalf("imported snapshot = %#v (ok=%v), want %#v", got, ok, snapImp)
	}
	impRows, err := otherSvc.BranchRows(ctx, impOwner, results[0].Branch)
	if err != nil {
		t.Fatalf("BranchRows(imported): %v", err)
	}
	if impRows.InstructionsHash != "ih-synced" {
		t.Fatalf("imported InstructionsHash = %q, want %q", impRows.InstructionsHash, "ih-synced")
	}
}

// TestSnapshotCacheZeroSQL proves with storetest.Meter on both SQLite and PG:
//   - After Put commits, Get and duplicate Put on the same Store issue 0 extra SQL statements.
//   - A fresh Store reads from DB on its first Get and issues 0 SQL statements on its second Get.
func TestSnapshotCacheZeroSQL(t *testing.T) {
	t.Parallel()
	var meter storetest.Meter
	matrix.Run(t, []store.Migrations{conversationdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		st1 := conversationdata.New(db, wire.NewRegistry())
		st2 := conversationdata.New(db, wire.NewRegistry())

		snaps := []wire.ToolSnapshot{
			{Hash: "cache-h1", Name: "Read", Desc: "read", ParamsJSON: json.RawMessage(`{"type":"object"}`), CompatVersion: 1},
			{Hash: "cache-h2", Name: "Grep", Desc: "grep", CompatVersion: 1},
		}
		hashes := []string{"cache-h1", "cache-h2"}

		// Measure an empty Read and an empty InTx to cancel engine BEGIN/COMMIT/ROLLBACK overhead.
		emptyRead := func() storetest.MeterCounts {
			before := meter.Counts()
			if err := db.Read(meter.Watch(ctx), func(context.Context, store.Snapshot) error { return nil }); err != nil {
				t.Fatal(err)
			}
			return meter.Counts().Sub(before)
		}
		emptyTx := func() storetest.MeterCounts {
			before := meter.Counts()
			if err := db.InTx(meter.Watch(ctx), func(context.Context, store.Tx) error { return nil }); err != nil {
				t.Fatal(err)
			}
			return meter.Counts().Sub(before)
		}
		baseRead := emptyRead()
		baseTx := emptyTx()

		// 1. First Put on st1 writes 2 INSERT statements and populates st1's cache on commit.
		before := meter.Counts()
		if err := db.InTx(meter.Watch(ctx), func(ctx context.Context, tx store.Tx) error {
			return app.PutSnapshots(ctx, st1.Bind(tx, nil), snaps, t0)
		}); err != nil {
			t.Fatal(err)
		}
		putFirst := meter.Counts().Sub(before)
		if putFirst.Statements != baseTx.Statements+2 {
			t.Fatalf("first Put statements = %d, want %d (base %d + 2 inserts)", putFirst.Statements, baseTx.Statements+2, baseTx.Statements)
		}

		// 2. Duplicate Put on st1 hits cache -> 0 INSERT statements.
		before = meter.Counts()
		if err := db.InTx(meter.Watch(ctx), func(ctx context.Context, tx store.Tx) error {
			return app.PutSnapshots(ctx, st1.Bind(tx, nil), snaps, t0)
		}); err != nil {
			t.Fatal(err)
		}
		putSecond := meter.Counts().Sub(before)
		if putSecond.Statements != baseTx.Statements {
			t.Fatalf("cached Put statements = %d, want %d (0 extra SQL)", putSecond.Statements, baseTx.Statements)
		}

		// 3. Get on st1 hits cache -> 0 SELECT statements, 0 rows scanned.
		before = meter.Counts()
		if err := st1.View(meter.Watch(ctx), func(ctx context.Context, r app.Reads) error {
			got, err := r.Snapshots().Get(ctx, hashes)
			if err != nil {
				return err
			}
			if len(got) != 2 {
				t.Fatalf("st1 cached Get len = %d, want 2", len(got))
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		st1Get := meter.Counts().Sub(before)
		if st1Get.Statements != baseRead.Statements || st1Get.Rows != 0 {
			t.Fatalf("st1 cached Get cost %+v, want %d statements and 0 rows", st1Get, baseRead.Statements)
		}

		// 4. First Get on fresh st2 misses cache -> 1 SELECT statement, 2 rows.
		before = meter.Counts()
		if err := st2.View(meter.Watch(ctx), func(ctx context.Context, r app.Reads) error {
			got, err := r.Snapshots().Get(ctx, hashes)
			if err != nil {
				return err
			}
			if len(got) != 2 {
				t.Fatalf("st2 first Get len = %d, want 2", len(got))
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		st2First := meter.Counts().Sub(before)
		if st2First.Statements != baseRead.Statements+1 || st2First.Rows != 2 {
			t.Fatalf("st2 first Get cost %+v, want %d statements and 2 rows", st2First, baseRead.Statements+1)
		}

		// 5. Second Get on st2 hits cache -> 0 SELECT statements, 0 rows.
		before = meter.Counts()
		if err := st2.View(meter.Watch(ctx), func(ctx context.Context, r app.Reads) error {
			got, err := r.Snapshots().Get(ctx, hashes)
			if err != nil {
				return err
			}
			if len(got) != 2 {
				t.Fatalf("st2 second Get len = %d, want 2", len(got))
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		st2Second := meter.Counts().Sub(before)
		if st2Second.Statements != baseRead.Statements || st2Second.Rows != 0 {
			t.Fatalf("st2 second Get cost %+v, want %d statements and 0 rows", st2Second, baseRead.Statements)
		}

		// 6. Conflicting Put (ON CONFLICT DO NOTHING) on a fresh Store does not
		// cache caller-supplied data that was not inserted; Get returns DB's row.
		st3 := conversationdata.New(db, wire.NewRegistry())
		conflict := wire.ToolSnapshot{
			Hash:          snaps[0].Hash,
			Name:          "ForgedName",
			Desc:          "forged",
			ParamsJSON:    json.RawMessage(`{"type":"string"}`),
			CompatVersion: 99,
		}
		if err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return app.PutSnapshots(ctx, st3.Bind(tx, nil), []wire.ToolSnapshot{conflict}, t0)
		}); err != nil {
			t.Fatal(err)
		}
		if err := st3.View(ctx, func(ctx context.Context, r app.Reads) error {
			got, err := r.Snapshots().Get(ctx, []string{snaps[0].Hash})
			if err != nil {
				return err
			}
			if !reflect.DeepEqual(got[snaps[0].Hash], snaps[0]) {
				t.Fatalf("Get after conflicting Put = %#v, want DB row %#v", got[snaps[0].Hash], snaps[0])
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}, matrix.Wrap(meter.Wrap))
}

// TestPutSnapshotsRacePG stresses concurrent PutSnapshots of the same hashes in
// different input orders across 16 independent Store instances (testing
// ON CONFLICT (hash) DO NOTHING idempotency and sorted lock ordering against
// deadlocks on PostgreSQL, as well as SQLite serialization).
func TestPutSnapshotsRacePG(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{conversationdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		const workers = 16
		shared := []wire.ToolSnapshot{
			{Hash: "race-h-c", Name: "ToolC", Desc: "c", ParamsJSON: json.RawMessage(`{"type":"object"}`), CompatVersion: 1},
			{Hash: "race-h-a", Name: "ToolA", Desc: "a", ParamsJSON: json.RawMessage(`{"type":"object"}`), CompatVersion: 1},
			{Hash: "race-h-b", Name: "ToolB", Desc: "b", CompatVersion: 2},
		}

		start := make(chan struct{})
		errs := make([]error, workers)
		var wg sync.WaitGroup
		for i := range workers {
			wg.Go(func() {
				st := conversationdata.New(db, wire.NewRegistry())
				// Permute input order across workers to prove Put sorts before inserting.
				batch := []wire.ToolSnapshot{
					shared[i%len(shared)],
					shared[(i+1)%len(shared)],
					shared[(i+2)%len(shared)],
					{Hash: fmt.Sprintf("race-uniq-%02d", i), Name: "Uniq", Desc: "u", CompatVersion: 1},
				}
				<-start
				errs[i] = db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
					return app.PutSnapshots(ctx, st.Bind(tx, nil), batch, t0)
				})
			})
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Errorf("worker %d PutSnapshots failed: %v", i, err)
			}
		}

		// Fresh Store reads back all shared + worker-unique snapshots cleanly.
		verify := conversationdata.New(db, wire.NewRegistry())
		wantHashes := make([]string, 0, len(shared)+workers)
		for _, s := range shared {
			wantHashes = append(wantHashes, s.Hash)
		}
		for i := range workers {
			wantHashes = append(wantHashes, fmt.Sprintf("race-uniq-%02d", i))
		}
		if err := verify.View(ctx, func(ctx context.Context, r app.Reads) error {
			got, err := r.Snapshots().Get(ctx, wantHashes)
			if err != nil {
				return err
			}
			if len(got) != len(wantHashes) {
				t.Fatalf("read back %d snapshots, want %d", len(got), len(wantHashes))
			}
			for _, s := range shared {
				if !reflect.DeepEqual(got[s.Hash], s) {
					t.Errorf("snapshot %s = %#v, want %#v", s.Hash, got[s.Hash], s)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
}
