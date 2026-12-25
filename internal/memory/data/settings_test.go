package data_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestMigrationParity(t *testing.T) {
	t.Parallel()
	storetest.CheckMigrationParity(t, []store.Migrations{memorydata.Migrations()})
}

func TestSettings(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{memorydata.Migrations()}, func(t *testing.T, db store.DB) {
		for _, c := range []struct {
			name string
			fn   func(*testing.T, store.DB)
		}{
			{"MissingRowIsOff", testMissingRowIsOff},
			{"SaveRoundTripAndCAS", testSaveRoundTripAndCAS},
			{"ConcurrentSetsConverge", testConcurrentSetsConverge},
			{"HintOnChangeOnly", testHintOnChangeOnly},
			{"StoredWithoutReadiness", testStoredWithoutReadiness},
			{"ModelRoundTripAndCAS", testModelRoundTripAndCAS},
			{"ModelIsPerOwnerAndKeepsSwitch", testModelIsPerOwnerAndKeepsSwitch},
			{"UnchangedModelWritesNothing", testUnchangedModelWritesNothing},
			{"RowWrittenWithoutModelReadsBlank", testRowWrittenWithoutModelReadsBlank},
		} {
			t.Run(c.name, func(t *testing.T) { c.fn(t, db) })
		}
	})
}

func uniq() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func newOwner() kernel.OwnerID { return kernel.OwnerID("o-" + uniq()) }

func must(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

// get reads one owner's settings in a Tx of db.
func get(t *testing.T, db store.DB, o kernel.OwnerID) (domain.MemorySettings, uint64) {
	t.Helper()
	var (
		s domain.MemorySettings
		v uint64
	)
	must(t, "get", db.InTx(context.Background(), func(ctx context.Context, tx store.Tx) error {
		var err error
		s, v, err = memorydata.Binder(db)(tx).Settings.Get(ctx, o)
		return err
	}))
	return s, v
}

func save(db store.DB, s domain.MemorySettings, base uint64) error {
	return db.InTx(context.Background(), func(ctx context.Context, tx store.Tx) error {
		return memorydata.Binder(db)(tx).Settings.Save(ctx, s, base)
	})
}

func testMissingRowIsOff(t *testing.T, db store.DB) {
	o := newOwner()
	s, v := get(t, db, o)
	if v != 0 || s.Enabled() || s.Owner() != o {
		t.Fatalf("missing row: %+v v%d; want Off, v0", s, v)
	}
}

func testSaveRoundTripAndCAS(t *testing.T, db store.DB) {
	o := newOwner()
	on, _ := domain.NewSettings(o).SetEnabled(true)
	must(t, "create", save(db, on, 0))
	if err := save(db, on, 0); !errors.Is(err, app.ErrVersionConflict) {
		t.Fatalf("second create: err = %v; want ErrVersionConflict", err)
	}
	off, _ := on.SetEnabled(false)
	must(t, "save off", save(db, off, 1))
	if err := save(db, off, 1); !errors.Is(err, app.ErrVersionConflict) {
		t.Fatalf("stale save: err = %v; want ErrVersionConflict", err)
	}
	if got, v := get(t, db, o); v != 2 || got.Enabled() {
		t.Fatalf("round trip: %+v v%d; want off v2", got, v)
	}
}

// Old preferences_patch_test PreservesOtherFields, store half: concurrent
// sets never fail or get lost; each owner's switch keeps its own value.
func testConcurrentSetsConverge(t *testing.T, db store.DB) {
	svc := app.NewSettingsService(db, memorydata.Binder(db))
	alice, bob := newOwner(), newOwner()
	var wg sync.WaitGroup
	for i := range 6 {
		o := alice
		if i%2 == 1 {
			o = bob
		}
		wg.Go(func() {
			on := o == alice
			if _, err := svc.Set(context.Background(), kernel.Principal{Owner: o}, &on, nil); err != nil {
				t.Errorf("concurrent set %s: %v", o, err)
			}
		})
	}
	wg.Wait()
	for o, want := range map[kernel.OwnerID]bool{alice: true, bob: false} {
		got, err := svc.Get(context.Background(), kernel.Principal{Owner: o})
		must(t, "get", err)
		if got.Enabled() != want {
			t.Fatalf("%s enabled = %v; want %v", o, got.Enabled(), want)
		}
	}
	if _, v := get(t, db, alice); v != 1 {
		t.Fatalf("alice version = %d; want 1 (one real change)", v)
	}
}

func testModelRoundTripAndCAS(t *testing.T, db store.DB) {
	o := newOwner()
	if s, _ := get(t, db, o); s.Model() != "" {
		t.Fatalf("missing row model = %q; want blank", s.Model())
	}
	named, _ := domain.NewSettings(o).SetModel("  gpt-mem  ")
	must(t, "create", save(db, named, 0))
	if got, v := get(t, db, o); v != 1 || got.Model() != "gpt-mem" || got.Enabled() {
		t.Fatalf("created: %+v v%d; want model gpt-mem, off, v1", got, v)
	}
	renamed, _ := named.SetModel("claude-mem")
	must(t, "rename", save(db, renamed, 1))
	if err := save(db, renamed, 1); !errors.Is(err, app.ErrVersionConflict) {
		t.Fatalf("stale save: err = %v; want ErrVersionConflict", err)
	}
	cleared, _ := renamed.SetModel("")
	must(t, "clear", save(db, cleared, 2))
	if got, v := get(t, db, o); v != 3 || got.Model() != "" {
		t.Fatalf("cleared: %+v v%d; want blank model v3", got, v)
	}
}

func testModelIsPerOwnerAndKeepsSwitch(t *testing.T, db store.DB) {
	svc := app.NewSettingsService(db, memorydata.Binder(db))
	alice, bob := kernel.Principal{Owner: newOwner()}, kernel.Principal{Owner: newOwner()}
	on := true
	_, err := svc.Set(context.Background(), alice, &on, nil)
	must(t, "enable alice", err)
	st, err := svc.Set(context.Background(), alice, nil, new(string("mem-a")))
	must(t, "model alice", err)
	if !st.Enabled() || st.Model() != "mem-a" {
		t.Fatalf("alice after SetModel: enabled=%v model=%q; want true, mem-a", st.Enabled(), st.Model())
	}
	_, err = svc.Set(context.Background(), bob, nil, new(string("mem-b")))
	must(t, "model bob", err)
	for p, want := range map[kernel.Principal]string{alice: "mem-a", bob: "mem-b"} {
		got, err := svc.Get(context.Background(), p)
		must(t, "get", err)
		if got.Model() != want {
			t.Fatalf("%s model = %q; want %q", p.Owner, got.Model(), want)
		}
	}
	if got, _ := svc.Get(context.Background(), bob); got.Enabled() {
		t.Fatal("bob enabled by setting a model; want the switch untouched")
	}
}

func testUnchangedModelWritesNothing(t *testing.T, db store.DB) {
	svc := app.NewSettingsService(db, memorydata.Binder(db))
	p := kernel.Principal{Owner: newOwner()}
	if _, err := svc.Set(context.Background(), p, nil, new(string(""))); err != nil {
		t.Fatal(err)
	}
	if _, v := get(t, db, p.Owner); v != 0 {
		t.Fatalf("blank model on missing row wrote version %d; want no row", v)
	}
	_, err := svc.Set(context.Background(), p, nil, new(string("mem")))
	must(t, "set", err)
	_, err = svc.Set(context.Background(), p, nil, new(string(" mem ")))
	must(t, "same name", err)
	if _, v := get(t, db, p.Owner); v != 1 {
		t.Fatalf("version = %d; want 1 (one real change)", v)
	}
}

// The previous release inserts rows without the model column; they read as
// no model and still take a model afterwards.
func testRowWrittenWithoutModelReadsBlank(t *testing.T, db store.DB) {
	o := newOwner()
	must(t, "legacy insert", db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`INSERT INTO memory_settings (owner, enabled, epoch, reset_at, reset_head, version) VALUES (?, ?, 0, NULL, 0, 1)`, string(o), true)
		return err
	}))
	got, v := get(t, db, o)
	if v != 1 || !got.Enabled() || got.Model() != "" {
		t.Fatalf("legacy row: enabled=%v model=%q v%d; want true, blank, v1", got.Enabled(), got.Model(), v)
	}
	named, _ := got.SetModel("mem")
	must(t, "set model", save(db, named, v))
	if got, _ := get(t, db, o); got.Model() != "mem" || !got.Enabled() {
		t.Fatalf("after set: enabled=%v model=%q; want true, mem", got.Enabled(), got.Model())
	}
}
