package domain

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

var t0 = time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)

func mine(m kernel.MachineID) MachineInfo { return MachineInfo{Machine: m, Owner: "o1"} }

// mounted returns a branch of o1 with m1 mounted and focused.
func mounted() *BranchEnv {
	e := NewBranchEnv("b1", "o1", "t1")
	if err := e.ApplyApproval(mine("m1"), t0); err != nil {
		panic(err)
	}
	return e
}

func TestNewBranchEnvHasNoFocus(t *testing.T) {
	e := NewBranchEnv("b1", "o1", "t1")
	if _, err := e.Target(); !errors.Is(err, ErrNoFocus) {
		t.Fatalf("Target = %v, want ErrNoFocus", err)
	}
	if len(e.Mounts()) != 0 {
		t.Fatalf("mounts = %v", e.Mounts())
	}
}

// A branch mounts one machine: mounting another replaces it and leaves the
// focus where it was, so a focus on the replaced one reports it unmounted.
func TestAttachApproved(t *testing.T) {
	tests := []struct {
		name        string
		info        MachineInfo
		wantChanged bool
		wantErr     error
		wantMounts  []kernel.MachineID
	}{
		{"another machine is appended", MachineInfo{Machine: "m2", Owner: "o1"}, true, nil, []kernel.MachineID{"m1", "m2"}},
		{"already mounted", MachineInfo{Machine: "m1", Owner: "o1"}, false, nil, []kernel.MachineID{"m1"}},
		{"foreign owner", MachineInfo{Machine: "m2", Owner: "o2"}, false, ErrForeignOwner, []kernel.MachineID{"m1"}},
		{"revoked", MachineInfo{Machine: "m2", Owner: "o1", Revoked: true}, false, ErrMachineRevoked, []kernel.MachineID{"m1"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := mounted()
			changed, err := e.AttachApproved(tc.info, t0)
			if changed != tc.wantChanged || !errors.Is(err, tc.wantErr) {
				t.Fatalf("AttachApproved = %v, %v; want %v, %v", changed, err, tc.wantChanged, tc.wantErr)
			}
			ms := e.Mounts()
			if len(ms) != len(tc.wantMounts) {
				t.Fatalf("mounts = %v, want %v", ms, tc.wantMounts)
			}
			for i, want := range tc.wantMounts {
				if ms[i].Machine != want {
					t.Fatalf("mounts[%d] = %s, want %s", i, ms[i].Machine, want)
				}
			}
			if e.Focus().Machine != "m1" {
				t.Fatalf("focus = %v, want m1 kept", e.Focus())
			}
		})
	}
}

// An agent-path approval appends the machine (0..N mounts) and focuses it.
func TestApplyApprovalReplacesAndFocuses(t *testing.T) {
	e := NewBranchEnv("b1", "o1", "t1")
	if err := e.ApplyApproval(mine("m1"), t0); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.Target(); got != "m1" {
		t.Fatalf("target = %q, want m1", got)
	}
	if err := e.ApplyApproval(mine("m2"), t0); err != nil {
		t.Fatal(err)
	}
	if got, err := e.Target(); got != "m2" || err != nil || !e.Mounted("m1") || !e.Mounted("m2") {
		t.Fatalf("target = %q, %v, mounts %v; want focus m2 with both m1 and m2 mounted", got, err, e.Mounts())
	}
	if err := e.ApplyApproval(MachineInfo{Machine: "m3", Owner: "o1", Revoked: true}, t0); !errors.Is(err, ErrMachineRevoked) {
		t.Fatalf("revoked ApplyApproval = %v", err)
	}
}

// Unmounting keeps the focus, so the next operation says the machine was
// unmounted; a revoked machine's focus falls back to None.
func TestRemovingFocusedMount(t *testing.T) {
	e := mounted()
	if err := e.Detach("m1"); err != nil {
		t.Fatal(err)
	}
	var unmounted *ErrMachineUnmounted
	if _, err := e.Target(); !errors.As(err, &unmounted) || unmounted.Machine != "m1" || e.Mounted("m1") {
		t.Fatalf("Target after detach = %v, mounts %v; want m1 unmounted", err, e.Mounts())
	}
	if e.Focus().Machine != "m1" {
		t.Fatalf("focus = %v, want m1 kept", e.Focus())
	}
	r := mounted()
	if !r.RevokeMachine("m1") {
		t.Fatal("RevokeMachine reported no change")
	}
	if !r.Focus().None() || r.Mounted("m1") {
		t.Fatalf("after revoke focus = %v, mounts = %v", r.Focus(), r.Mounts())
	}
}

func TestUnmountedMachineIsRejected(t *testing.T) {
	e := mounted()
	if err := e.Detach("m9"); !errors.Is(err, ErrMountNotActive) {
		t.Fatalf("Detach = %v", err)
	}
	if err := e.FocusMachine("m9"); !errors.Is(err, ErrMountNotActive) {
		t.Fatalf("FocusMachine = %v", err)
	}
	if e.RevokeMachine("m9") {
		t.Fatal("RevokeMachine of an unmounted machine reported a change")
	}
	if e.Focus().Machine != "m1" {
		t.Fatalf("focus = %v, want m1", e.Focus())
	}
}

func TestFocusMachineAndClear(t *testing.T) {
	e := NewBranchEnv("b1", "o1", "t1")
	if _, err := e.AttachApproved(mine("m2"), t0); err != nil {
		t.Fatal(err)
	}
	if err := e.FocusMachine("m2"); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.Target(); got != "m2" {
		t.Fatalf("target = %q, want m2", got)
	}
	e.ClearFocus()
	if _, err := e.Target(); !errors.Is(err, ErrNoFocus) {
		t.Fatalf("Target after clear = %v", err)
	}
	if !e.Mounted("m2") {
		t.Fatal("ClearFocus removed a mount")
	}
}

func TestInheritCopiesFocusAndMounts(t *testing.T) {
	parent := mounted()
	child := Inherit(parent, "b2")
	want := parent.Snapshot()
	want.Branch = "b2"
	if got := child.Snapshot(); !reflect.DeepEqual(got, want) {
		t.Fatalf("child = %+v, want %+v", got, want)
	}
	if err := child.Detach("m1"); err != nil {
		t.Fatal(err)
	}
	if !parent.Mounted("m1") {
		t.Fatal("child detach changed the parent")
	}
}

func TestSnapshotRoundTrip(t *testing.T) {
	e := mounted()
	s := e.Snapshot()
	if got := RestoreBranchEnv(s).Snapshot(); !reflect.DeepEqual(got, s) {
		t.Fatalf("restored = %+v, want %+v", got, s)
	}
	s.Mounts[0].Machine = "changed"
	if !e.Mounted("m1") {
		t.Fatal("snapshot aliases the aggregate's mounts")
	}
}

func TestIsolatedBranchRefusesPhysicalMachines(t *testing.T) {
	if _, err := NewBranchEnvWithBoundary("b-bad", "o1", "t1", Boundary{Trust: TrustIsolated}); !errors.Is(err, ErrInvalidBoundary) {
		t.Fatalf("isolated without ID err = %v, want ErrInvalidBoundary", err)
	}
	e, err := NewBranchEnvWithBoundary("b-iso", "o1", "t1", IsolatedBoundary("bound-1"))
	if err != nil {
		t.Fatal(err)
	}
	if !e.IsIsolated() || e.Boundary() != IsolatedBoundary("bound-1") {
		t.Fatalf("boundary = %+v", e.Boundary())
	}
	// Agent auto-approval and focusing unmounted machines are refused while locked.
	if err := e.ApplyApproval(mine("m1"), t0); !errors.Is(err, ErrIsolatedBoundaryRefused) {
		t.Fatalf("ApplyApproval = %v, want ErrIsolatedBoundaryRefused", err)
	}
	if err := e.FocusMachine("m1"); !errors.Is(err, ErrIsolatedBoundaryRefused) {
		t.Fatalf("FocusMachine = %v, want ErrIsolatedBoundaryRefused", err)
	}
	if len(e.Mounts()) != 0 || !e.Focus().None() {
		t.Fatalf("mutated isolated branch: mounts=%v focus=%+v", e.Mounts(), e.Focus())
	}
	// Explicit user manual mount (AttachApproved) is allowed while locked, and
	// makes that mounted machine focusable without unlocking the branch.
	if changed, err := e.AttachApproved(mine("m1"), t0); !changed || err != nil {
		t.Fatalf("AttachApproved on locked branch = %v, %v; want true, nil", changed, err)
	}
	if err := e.FocusMachine("m1"); err != nil {
		t.Fatalf("FocusMachine on mounted machine while locked = %v", err)
	}
	if got, err := e.Target(); err != nil || got != "m1" {
		t.Fatalf("Target on mounted machine while locked = %q, %v", got, err)
	}
	if err := e.Detach("m1", true); err != nil {
		t.Fatalf("Detach m1 = %v", err)
	}

	e.FocusWorld("w-iso-1", SandboxFocus{Key: "isolated/bound-1", Handle: "c1"})
	if e.FocusWorldID() != "w-iso-1" || e.Focus().Sandbox.Handle != "c1" {
		t.Fatalf("FocusWorld = %q %+v", e.FocusWorldID(), e.Focus())
	}
	child := Inherit(e, "b-iso-child")
	if child.Boundary() != IsolatedBoundary("bound-1") || child.FocusWorldID() != "w-iso-1" {
		t.Fatalf("child did not inherit boundary/world: %+v", child.Snapshot())
	}

	// A restored locked snapshot whose focused machine is NOT mounted fails closed with ErrMachineUnmounted.
	corrupt := RestoreBranchEnv(BranchEnvSnapshot{
		Branch: "b-corrupt", Owner: "o1", Tree: "t1",
		Boundary: IsolatedBoundary("bound-1"),
		Focus:    Focus{Machine: "m1"},
	})
	var unmounted *ErrMachineUnmounted
	if _, err := corrupt.Target(); !errors.As(err, &unmounted) || unmounted.Machine != "m1" {
		t.Fatalf("locked Target() with unmounted machine = %v, want *ErrMachineUnmounted(m1)", err)
	}
}

func TestSetEnvLockedPreservesPersistedIsolatedBoundary(t *testing.T) {
	// An explicit isolated boundary must not be downgraded to personal by SetEnvLocked(false).
	iso, err := NewBranchEnvWithBoundary("b-iso", "o1", "t1", IsolatedBoundary("bound-1"))
	if err != nil {
		t.Fatal(err)
	}
	if iso.SetEnvLocked(false) {
		t.Fatal("SetEnvLocked(false) changed an explicit isolated boundary")
	}
	if !iso.EnvLocked() || iso.Boundary() != IsolatedBoundary("bound-1") {
		t.Fatalf("after unlock attempt: locked=%v boundary=%+v, want isolated bound-1", iso.EnvLocked(), iso.Boundary())
	}

	// Restoring a persisted isolated snapshot keeps the same protection.
	restored := RestoreBranchEnv(iso.Snapshot())
	if restored.SetEnvLocked(false) || !restored.EnvLocked() || restored.Boundary() != IsolatedBoundary("bound-1") {
		t.Fatalf("restored isolated boundary downgraded: locked=%v boundary=%+v", restored.EnvLocked(), restored.Boundary())
	}

	// A personal branch locked via live toggle creates a synthetic lock boundary and can unlock back to personal.
	pers := NewBranchEnv("b-pers", "o1", "t2")
	if !pers.SetEnvLocked(true) || !pers.EnvLocked() || pers.Boundary() != IsolatedBoundary("lock-t2") {
		t.Fatalf("live lock on personal branch = locked=%v boundary=%+v", pers.EnvLocked(), pers.Boundary())
	}
	if !pers.SetEnvLocked(false) || pers.EnvLocked() || pers.Boundary() != PersonalBoundary() {
		t.Fatalf("live unlock on synthetic lock boundary = locked=%v boundary=%+v", pers.EnvLocked(), pers.Boundary())
	}
}

func TestRecordUnmountedSuppressesAutoDefaultUntilRemounted(t *testing.T) {
	e := NewBranchEnv("b-init", "o1", "t1")
	if !e.AllowsAutoDefault("m1") {
		t.Fatal("fresh branch should allow auto default")
	}
	if !e.RecordUnmounted("m1") {
		t.Fatal("RecordUnmounted(m1) = false, want true")
	}
	if e.RecordUnmounted("m1") {
		t.Fatal("second RecordUnmounted(m1) = true, want false")
	}
	if e.AllowsAutoDefault("m1") {
		t.Fatal("explicitly unmounted machine must not allow auto default")
	}
	if changed, err := e.AttachApproved(mine("m1"), t0); !changed || err != nil {
		t.Fatalf("AttachApproved(m1) = %v, %v", changed, err)
	}
	if e.WasUnmounted("m1") || !e.AllowsAutoDefault("m1") {
		t.Fatal("AttachApproved must clear WasUnmounted record")
	}
}
