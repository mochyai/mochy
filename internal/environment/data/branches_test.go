package data_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/app"
	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestMigrationParity(t *testing.T) {
	t.Parallel()
	storetest.CheckMigrationParity(t, []store.Migrations{environmentdata.Migrations()})
}

func TestRepository(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{environmentdata.Migrations()}, func(t *testing.T, db store.DB) {
		for _, c := range []struct {
			name string
			fn   func(*testing.T, store.DB)
		}{
			{"SaveAndGet", testSaveAndGet},
			{"VersionCAS", testVersionCAS},
			{"InheritFocus", testInheritFocus},
			{"ApplyApprovalOnce", testApplyApprovalOnce},
			{"ApplyApprovalConflictKeepsRefFree", testApplyApprovalConflict},
			{"BindRollsBack", testBindRollsBack},
			{"NestedTx", testNestedTx},
			{"ApprovalMountsOnce", testApprovalMountsOnce},
			{"SandboxFocus", testSandboxFocus},
			{"CrossSession", testCrossSession},
			{"OwnerDefaults", testOwnerDefaults},
			{"BranchBoundaryAndFocusWorld", testBranchBoundaryAndFocusWorld},
		} {
			t.Run(c.name, func(t *testing.T) { c.fn(t, db) })
		}
	})
}

var t0 = time.Date(2026, 10, 30, 9, 0, 0, 123456000, time.UTC)

const owner kernel.OwnerID = "owner-1"

func must(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: err = %v, want %v", what, err, want)
	}
}

// mounted is a fresh branch row with machine m mounted and focused.
func mounted(b kernel.BranchID, tree kernel.TreeID, m kernel.MachineID) *domain.BranchEnv {
	e := domain.NewBranchEnv(b, owner, tree)
	if _, err := e.AttachApproved(domain.MachineInfo{Machine: m, Owner: owner}, t0); err != nil {
		panic(err)
	}
	if err := e.FocusMachine(m); err != nil {
		panic(err)
	}
	return e
}

func testSaveAndGet(t *testing.T, db store.DB) {
	ctx := context.Background()
	r := environmentdata.New(db).Branches
	_, _, err := r.Get(ctx, "b-missing")
	wantErr(t, "get missing", err, store.ErrNotFound)

	for _, e := range []*domain.BranchEnv{
		domain.NewBranchEnv("b-empty", owner, "t-1"),
		mounted("b-mounted", "t-1", "m-1"),
	} {
		v, err := r.Save(ctx, e, 0)
		must(t, "insert", err)
		got, gv, err := r.Get(ctx, e.Branch())
		must(t, "get", err)
		if v != 1 || gv != 1 {
			t.Fatalf("%s: versions %d/%d, want 1/1", e.Branch(), v, gv)
		}
		if !reflect.DeepEqual(got.Snapshot(), e.Snapshot()) {
			t.Fatalf("%s: got %+v, want %+v", e.Branch(), got.Snapshot(), e.Snapshot())
		}
	}
}

func testVersionCAS(t *testing.T, db store.DB) {
	ctx := context.Background()
	r := environmentdata.New(db).Branches
	e := mounted("b-cas", "t-1", "m-1")
	_, err := r.Save(ctx, e, 0)
	must(t, "insert", err)
	_, err = r.Save(ctx, domain.NewBranchEnv("b-cas", "owner-2", "t-2"), 0)
	wantErr(t, "second insert", err, store.ErrVersionConflict)

	e.ClearFocus()
	v, err := r.Save(ctx, e, 1)
	must(t, "update", err)
	if v != 2 {
		t.Fatalf("version = %d, want 2", v)
	}
	_, err = r.Save(ctx, e, 1)
	wantErr(t, "stale update", err, store.ErrVersionConflict)

	got, _, err := r.Get(ctx, "b-cas")
	must(t, "get", err)
	if got.Owner() != owner || got.Tree() != "t-1" || !got.Focus().None() || !got.Mounted("m-1") {
		t.Fatalf("after update: %+v", got.Snapshot())
	}
}

func testInheritFocus(t *testing.T, db store.DB) {
	ctx := context.Background()
	r := environmentdata.New(db).Branches
	inherit := func(parent, child kernel.BranchID) error {
		return db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return environmentdata.InheritFocus(ctx, tx, owner, "t-inh", parent, child)
		})
	}
	must(t, "root", inherit("", "b-root"))
	root, _, err := r.Get(ctx, "b-root")
	must(t, "get root", err)
	if root.Tree() != "t-inh" || !root.Focus().None() || len(root.Mounts()) != 0 {
		t.Fatalf("root: %+v", root.Snapshot())
	}

	_, err = r.Save(ctx, mounted("b-parent", "t-inh", "m-1"), 0)
	must(t, "parent", err)
	must(t, "child", inherit("b-parent", "b-child"))
	child, _, err := r.Get(ctx, "b-child")
	must(t, "get child", err)
	if child.Focus().Machine != "m-1" || !child.Mounted("m-1") || child.Owner() != owner {
		t.Fatalf("child: %+v", child.Snapshot())
	}

	// Admission runs again on a branch that already has its row.
	must(t, "again", inherit("b-root", "b-child"))
	again, v, err := r.Get(ctx, "b-child")
	must(t, "get again", err)
	if v != 1 || again.Focus().Machine != "m-1" {
		t.Fatalf("existing child rewritten: v=%d %+v", v, again.Snapshot())
	}
	wantErr(t, "missing parent", inherit("b-nope", "b-orphan"), store.ErrNotFound)
}

func testApplyApprovalOnce(t *testing.T, db store.DB) {
	ctx := context.Background()
	r := environmentdata.New(db).Branches
	ref := domain.ApprovalRef{Run: "run-once", ToolCallID: "call-1"}
	_, err := r.Save(ctx, domain.NewBranchEnv("b-once", owner, "t-1"), 0)
	must(t, "insert", err)
	v, err := r.ApplyApproval(ctx, mounted("b-once", "t-1", "m-1"), 1, ref)
	must(t, "apply", err)
	if v != 2 {
		t.Fatalf("version = %d, want 2", v)
	}
	_, err = r.ApplyApproval(ctx, mounted("b-once", "t-1", "m-2"), 2, ref)
	wantErr(t, "apply again", err, app.ErrAlreadyApplied)
	got, gv, err := r.Get(ctx, "b-once")
	must(t, "get", err)
	if gv != 2 || got.Mounted("m-2") || !got.Mounted("m-1") {
		t.Fatalf("after repeat: v=%d %+v", gv, got.Snapshot())
	}
}

func testApplyApprovalConflict(t *testing.T, db store.DB) {
	ctx := context.Background()
	r := environmentdata.New(db).Branches
	ref := domain.ApprovalRef{Run: "run-cas", ToolCallID: "call-1"}
	_, err := r.Save(ctx, domain.NewBranchEnv("b-apcas", owner, "t-1"), 0)
	must(t, "insert", err)
	_, err = r.ApplyApproval(ctx, mounted("b-apcas", "t-1", "m-1"), 7, ref)
	wantErr(t, "stale apply", err, store.ErrVersionConflict)
	_, err = r.ApplyApproval(ctx, mounted("b-apcas", "t-1", "m-1"), 1, ref)
	must(t, "redo after conflict", err)
}

func testBindRollsBack(t *testing.T, db store.DB) {
	ctx := context.Background()
	abort := errors.New("abort")
	err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		r := environmentdata.Binder(db)(tx).Branches
		if _, err := r.Save(ctx, domain.NewBranchEnv("b-rb", owner, "t-1"), 0); err != nil {
			return err
		}
		if _, _, err := r.Get(ctx, "b-rb"); err != nil {
			return err
		}
		return abort
	})
	wantErr(t, "tx", err, abort)
	_, _, err = environmentdata.New(db).Branches.Get(ctx, "b-rb")
	wantErr(t, "after rollback", err, store.ErrNotFound)
}

func testNestedTx(t *testing.T, db store.DB) {
	err := db.InTx(context.Background(), func(ctx context.Context, _ store.Tx) error {
		_, _, err := environmentdata.New(db).Branches.Get(ctx, "b-x")
		return err
	})
	wantErr(t, "New inside a tx", err, store.ErrNestedTx)
}

// A sandbox focus round-trips, an update rewrites it, and a child branch
// inherits it.
func testSandboxFocus(t *testing.T, db store.DB) {
	ctx := context.Background()
	r := environmentdata.New(db).Branches
	e := mounted("b-sandbox", "t-sb", "m-1")
	e.FocusSandbox(domain.SandboxFocus{Key: "branch/b-sandbox", Handle: "c1"})
	_, err := r.Save(ctx, e, 0)
	must(t, "insert", err)
	got, v, err := r.Get(ctx, "b-sandbox")
	must(t, "get", err)
	if !reflect.DeepEqual(got.Snapshot(), e.Snapshot()) || !got.Mounted("m-1") {
		t.Fatalf("got %+v, want %+v", got.Snapshot(), e.Snapshot())
	}
	got.FocusSandbox(domain.SandboxFocus{Key: "branch/b-sandbox", Handle: "c2"})
	_, err = r.Save(ctx, got, v)
	must(t, "update", err)
	must(t, "inherit", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		return environmentdata.InheritFocus(ctx, tx, owner, "t-sb", "b-sandbox", "b-sandbox-child")
	}))
	child, _, err := r.Get(ctx, "b-sandbox-child")
	must(t, "get child", err)
	if f := child.Focus(); f.Sandbox.Handle != "c2" || f.Machine != "" {
		t.Fatalf("child focus = %+v, want the parent's sandbox", f)
	}
}

// A tree is granted once and stays granted; another tree is not.
func testCrossSession(t *testing.T, db store.DB) {
	ctx := context.Background()
	r := environmentdata.New(db).Trees
	for _, step := range []struct {
		grant bool
		want  bool
	}{{false, false}, {true, true}, {true, true}} {
		if step.grant {
			must(t, "grant", r.GrantCrossSession(ctx, "t-x"))
		}
		got, err := r.CrossSession(ctx, "t-x")
		must(t, "read", err)
		if got != step.want {
			t.Fatalf("CrossSession = %v, want %v", got, step.want)
		}
	}
	if got, err := r.CrossSession(ctx, "t-other"); err != nil || got {
		t.Fatalf("another tree: %v, %v", got, err)
	}
}

// An owner's default reads unset until chosen, then the latest choice; ""
// is a choice of none. Owners do not share it, and it rolls back with the
// transaction that wrote it.
func testOwnerDefaults(t *testing.T, db store.DB) {
	ctx := context.Background()
	r := environmentdata.New(db).Defaults
	want := func(name string, o kernel.OwnerID, m kernel.MachineID, set bool) {
		t.Helper()
		got, ok, err := r.Default(ctx, o)
		if err != nil || got != m || ok != set {
			t.Fatalf("%s: %q, %v, %v; want %q, %v", name, got, ok, err, m, set)
		}
	}
	const a, b kernel.OwnerID = "o-def-a", "o-def-b"
	want("never chosen", a, "", false)
	at := time.Unix(1_700_000_000, 0).UTC()
	for _, step := range []struct {
		name string
		m    kernel.MachineID
	}{{"first choice", "m1"}, {"changed", "m2"}, {"none", ""}} {
		if err := r.SetDefault(ctx, a, step.m, at); err != nil {
			t.Fatal(err)
		}
		want(step.name, a, step.m, true)
	}
	want("other owner", b, "", false)
	errRollback := errors.New("rollback")
	err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		if err := environmentdata.Binder(db)(tx).Defaults.SetDefault(ctx, b, "m3", at); err != nil {
			return err
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatal(err)
	}
	want("rolled back", b, "", false)
}

func testBranchBoundaryAndFocusWorld(t *testing.T, db store.DB) {
	ctx := context.Background()
	r := environmentdata.New(db).Branches

	iso, err := domain.NewBranchEnvWithBoundary("b-iso", owner, "t-iso", domain.IsolatedBoundary("bound-uuid-1"))
	must(t, "new isolated", err)
	iso.FocusWorld("w-iso-1", domain.SandboxFocus{Key: "isolated/bound-uuid-1", Handle: "c1"})
	v, err := r.Save(ctx, iso, 0)
	must(t, "insert isolated", err)

	got, gv, err := r.Get(ctx, "b-iso")
	must(t, "get isolated", err)
	if v != 1 || gv != 1 || got.Boundary() != domain.IsolatedBoundary("bound-uuid-1") || got.FocusWorldID() != "w-iso-1" {
		t.Fatalf("isolated round-trip = v=%d/%d %+v", v, gv, got.Snapshot())
	}

	// Inherit copies immutable boundary and focus_world_id.
	must(t, "inherit isolated", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		return environmentdata.InheritFocus(ctx, tx, owner, "t-iso", "b-iso", "b-iso-child")
	}))
	child, _, err := r.Get(ctx, "b-iso-child")
	must(t, "get isolated child", err)
	if child.Boundary() != domain.IsolatedBoundary("bound-uuid-1") || child.FocusWorldID() != "w-iso-1" {
		t.Fatalf("isolated child = %+v", child.Snapshot())
	}

	// Explicit isolated boundaries cannot be downgraded to personal via SetEnvLocked(false).
	isoLocked, _, err := r.Get(ctx, "b-iso")
	must(t, "get before unlock attempt", err)
	if isoLocked.SetEnvLocked(false) || !isoLocked.EnvLocked() || isoLocked.Boundary() != domain.IsolatedBoundary("bound-uuid-1") {
		t.Fatalf("explicit isolated boundary downgraded: locked=%v boundary=%+v", isoLocked.EnvLocked(), isoLocked.Boundary())
	}

	// Live lock toggle on a personal branch updates trust, boundary_id, env_locked, and focus_world_id under version CAS.
	live := domain.NewBranchEnv("b-live", owner, "t-live")
	live.FocusWorld("w-iso-2", domain.SandboxFocus{Key: "branch/b-live", Handle: "c2"})
	lv, err := r.Save(ctx, live, 0)
	must(t, "insert live", err)
	live.SetEnvLocked(true)
	lv, err = r.Save(ctx, live, lv)
	must(t, "save locked", err)
	afterLock, _, err := r.Get(ctx, "b-live")
	must(t, "get after lock", err)
	if !afterLock.EnvLocked() || afterLock.Boundary() != domain.IsolatedBoundary("lock-t-live") || !afterLock.WorldMounted("w-iso-2") {
		t.Fatalf("after lock: locked=%v boundary=%+v mountedWorlds=%v", afterLock.EnvLocked(), afterLock.Boundary(), afterLock.MountedWorlds())
	}
	afterLock.SetEnvLocked(false)
	_, err = r.Save(ctx, afterLock, lv)
	must(t, "save unlocked", err)
	afterUnlock, _, err := r.Get(ctx, "b-live")
	must(t, "get after unlock", err)
	if afterUnlock.EnvLocked() || afterUnlock.Boundary() != domain.PersonalBoundary() || afterUnlock.FocusWorldID() != "w-iso-2" {
		t.Fatalf("after unlock: locked=%v boundary=%+v focusWorldID=%q", afterUnlock.EnvLocked(), afterUnlock.Boundary(), afterUnlock.FocusWorldID())
	}

	// BackfillBranchFocusWorldID sets focus_world_id only when empty.
	legacy := domain.NewBranchEnv("b-legacy", owner, "t-leg")
	legacy.FocusSandbox(domain.SandboxFocus{Key: "branch/b-legacy", Handle: "c-old"})
	_, err = r.Save(ctx, legacy, 0)
	must(t, "insert legacy", err)
	var updated int64
	must(t, "backfill", db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		n, err := environmentdata.BackfillBranchFocusWorldID(tx, "branch/b-legacy", "w-legacy-1")
		if err != nil {
			return err
		}
		tx.OnCommit(func() { updated = n })
		return nil
	}))
	if updated != 1 {
		t.Fatalf("backfill affected %d, want 1", updated)
	}
	legGot, _, err := r.Get(ctx, "b-legacy")
	must(t, "get legacy", err)
	if legGot.FocusWorldID() != "w-legacy-1" {
		t.Fatalf("legacy focus_world_id = %q, want w-legacy-1", legGot.FocusWorldID())
	}
}
