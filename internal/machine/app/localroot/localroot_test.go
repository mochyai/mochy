//go:build darwin || linux || windows

package localroot_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
)

type fakeFenceState struct {
	resetEpoch         int64
	resetBusy          bool
	activeLibrarianRun kernel.RunID
	activeGardenerRun  kernel.RunID
}

type fakeFenceGate struct {
	mu     sync.Mutex
	states map[string]fakeFenceState
}

func newFakeFenceGate() *fakeFenceGate {
	return &fakeFenceGate{states: map[string]fakeFenceState{}}
}

func (g *fakeFenceGate) key(owner kernel.OwnerID, scopeID string) string {
	return string(owner) + "\x00" + scopeID
}

func (g *fakeFenceGate) set(owner kernel.OwnerID, scopeID string, st fakeFenceState) {
	g.mu.Lock()
	g.states[g.key(owner, scopeID)] = st
	g.mu.Unlock()
}

func (g *fakeFenceGate) Check(_ context.Context, req localroot.FenceCheck) error {
	g.mu.Lock()
	st := g.states[g.key(req.Owner, req.ScopeID)]
	g.mu.Unlock()
	if st.resetBusy && !req.AllowActiveSweep {
		return localroot.ErrResetBusy
	}
	if req.AllowActiveSweep && (!st.resetBusy || st.resetEpoch != req.ExpectedEpoch) {
		return fmt.Errorf("%w: sweep inactive or epoch changed", localroot.ErrConflict)
	}
	if st.resetEpoch != req.ExpectedEpoch {
		return fmt.Errorf("%w: reset epoch changed (%d != %d)", localroot.ErrConflict, st.resetEpoch, req.ExpectedEpoch)
	}
	if req.RunID != "" {
		if req.Gardener {
			if st.activeGardenerRun != req.RunID {
				return fmt.Errorf("%w: gardener slot lost", localroot.ErrConflict)
			}
		} else if st.activeLibrarianRun != req.RunID {
			return fmt.Errorf("%w: librarian slot lost", localroot.ErrConflict)
		}
	}
	return nil
}

func TestEmptyDirInvariantAndLazyCreate(t *testing.T) {
	base := t.TempDir()
	memDir := filepath.Join(base, "memories")
	lockDir := filepath.Join(base, "locks")
	r, err := localroot.Open(memDir, lockDir, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer r.Close()

	// Read-only operations and reset listing must never create memDir or lockDir.
	list, err := r.List()
	if err != nil || len(list) != 0 {
		t.Fatalf("List = (%v, %v), want empty nil", list, err)
	}
	if _, _, err := r.Read("global/summary.md"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Read missing err = %v, want ErrNotExist", err)
	}
	if err := r.WithExclusive(func(h localroot.ExclusiveHandle) error {
		items, lerr := h.List()
		if lerr != nil || len(items) != 0 {
			return errors.New("expected empty snapshot")
		}
		return nil
	}); err != nil {
		t.Fatalf("WithExclusive empty list: %v", err)
	}
	if _, err := os.Stat(memDir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("memDir unexpectedly created before first write: %v", err)
	}
	if _, err := os.Stat(lockDir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("lockDir unexpectedly created before first write: %v", err)
	}

	// First write creates memDir and canonical external lockfile (never inside memDir).
	fence := localroot.FenceCheck{Owner: kernel.OwnerID("u1"), ScopeID: "default", ExpectedEpoch: 0}
	tok, err := r.Write(t.Context(), "global/cards/a.md", []byte("# A\n"), "", fence)
	if err != nil || tok == "" {
		t.Fatalf("Write: tok=%q err=%v", tok, err)
	}
	if _, err := os.Stat(r.LockPath()); err != nil {
		t.Fatalf("lockfile missing after first write: %v", err)
	}

	// A second Root sharing the same lockDir (even via a symlink alias) fails with ErrLockedElsewhere.
	aliasParent := filepath.Join(base, "alias")
	if err := os.Symlink(memDir, aliasParent); err == nil {
		r2, err := localroot.Open(aliasParent, lockDir, nil)
		if err != nil {
			t.Fatalf("Open r2 via symlink: %v", err)
		}
		defer r2.Close()
		if _, err := r2.Write(t.Context(), "global/cards/b.md", []byte("# B\n"), "", fence); !errors.Is(err, localroot.ErrLockedElsewhere) {
			t.Fatalf("symlink Root Write err = %v, want ErrLockedElsewhere", err)
		}
	} else {
		r2, err := localroot.Open(memDir, lockDir, nil)
		if err != nil {
			t.Fatalf("Open r2: %v", err)
		}
		defer r2.Close()
		if _, err := r2.Write(t.Context(), "global/cards/b.md", []byte("# B\n"), "", fence); !errors.Is(err, localroot.ErrLockedElsewhere) {
			t.Fatalf("second Root Write err = %v, want ErrLockedElsewhere", err)
		}
	}
}

func TestLockDirInsideRootRejected(t *testing.T) {
	memDir := filepath.Join(t.TempDir(), "memories")
	if _, err := localroot.Open(memDir, filepath.Join(memDir, "locks"), nil); err == nil {
		t.Fatal("expected error when lockDir sits inside memDir")
	}
}

func TestPermitCancellationAndCallABIsolation(t *testing.T) {
	memDir := filepath.Join(t.TempDir(), "memories")
	gate := newFakeFenceGate()
	owner := kernel.OwnerID("u1")
	gate.set(owner, "default", fakeFenceState{resetEpoch: 1})

	r, err := localroot.Open(memDir, "", gate)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	fence := localroot.FenceCheck{Owner: owner, ScopeID: "default", ExpectedEpoch: 1}
	ctxA, cancelA := context.WithCancel(t.Context())
	pA, err := r.OpenPermit(ctxA, localroot.PermitWrite, "global/cards/a.md", fence)
	if err != nil {
		t.Fatalf("OpenPermit A: %v", err)
	}
	r.BindCall("call-a", pA.ID())
	cancelA()
	pA.Close()

	pB, err := r.OpenPermit(t.Context(), localroot.PermitWrite, "global/cards/a.md", fence)
	if err != nil {
		t.Fatalf("OpenPermit B: %v", err)
	}
	defer pB.Close()
	r.BindCall("call-b", pB.ID())

	err = r.WritePermitted(t.Context(), "call-a", "global/cards/a.md", []byte("stale"), nil)
	if !errors.Is(err, localroot.ErrPermitDenied) {
		t.Fatalf("Call A err=%v, want ErrPermitDenied", err)
	}
	err = r.WritePermitted(t.Context(), "call-b", "global/cards/a.md", []byte("ok"), nil)
	if err != nil {
		t.Fatalf("Call B failed: err=%v", err)
	}
	got, _, rerr := r.Read("global/cards/a.md")
	if rerr != nil || string(got) != "ok" {
		t.Fatalf("Call B read = (%q, %v), want ok", got, rerr)
	}
	err = r.WritePermitted(t.Context(), "call-b", "global/cards/a.md", []byte("replay"), nil)
	if !errors.Is(err, localroot.ErrPermitDenied) {
		t.Fatalf("replayed Call B err=%v, want ErrPermitDenied", err)
	}
}

func TestDeleteResetVictimPreservesReplacedAndSyncsMissing(t *testing.T) {
	memDir := filepath.Join(t.TempDir(), "memories")
	gate := newFakeFenceGate()
	owner := kernel.OwnerID("u1")
	gate.set(owner, "default", fakeFenceState{resetEpoch: 0})
	r, err := localroot.Open(memDir, "", gate)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	fence := localroot.FenceCheck{Owner: owner, ScopeID: "default", ExpectedEpoch: 0}
	if _, err := r.Write(t.Context(), "global/cards/same.md", []byte("identical"), "", fence); err != nil {
		t.Fatal(err)
	}
	meta, err := r.Stat("global/cards/same.md")
	if err != nil {
		t.Fatal(err)
	}
	if meta.NodeID == "" || meta.FileID == "" {
		t.Fatalf("expected non-empty NodeID/FileID, got %+v", meta)
	}
	if err := r.Delete(t.Context(), "global/cards/same.md", meta.Token, fence); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Write(t.Context(), "global/cards/same.md", []byte("identical"), "", fence); err != nil {
		t.Fatal(err)
	}

	gate.set(owner, "default", fakeFenceState{resetEpoch: 1, resetBusy: true})
	sweepFence := localroot.FenceCheck{Owner: owner, ScopeID: "default", ExpectedEpoch: 1, AllowActiveSweep: true}

	var deleted bool
	if err := r.WithExclusive(func(h localroot.ExclusiveHandle) error {
		var derr error
		deleted, derr = h.DeleteResetVictim(t.Context(), sweepFence, "global/cards/same.md", meta.FileID, meta.Token)
		return derr
	}); err != nil {
		t.Fatalf("DeleteResetVictim: %v", err)
	}
	if deleted {
		t.Fatal("DeleteResetVictim deleted recreated file with identical content but different FileID")
	}

	meta2, err := r.Stat("global/cards/same.md")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.WithExclusive(func(h localroot.ExclusiveHandle) error {
		var derr error
		deleted, derr = h.DeleteResetVictim(t.Context(), sweepFence, "global/cards/same.md", meta2.FileID, meta2.Token)
		return derr
	}); err != nil {
		t.Fatalf("DeleteResetVictim exact: %v", err)
	}
	if !deleted {
		t.Fatal("expected exact victim deletion to return deleted=true")
	}
	// Retry when file is already ErrNotExist must still succeed and flush deepest existing ancestor.
	if err := r.WithExclusive(func(h localroot.ExclusiveHandle) error {
		var derr error
		deleted, derr = h.DeleteResetVictim(t.Context(), sweepFence, "global/cards/same.md", meta2.FileID, meta2.Token)
		return derr
	}); err != nil || deleted {
		t.Fatalf("DeleteResetVictim missing retry = (%v, %v), want (false, nil)", deleted, err)
	}
}

func TestMatchesHostPathBidirectional(t *testing.T) {
	base := t.TempDir()
	memDir := filepath.Join(base, ".agents", "memories")
	r, err := localroot.Open(memDir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	rel, inside, overlaps := r.MatchesHostPath(filepath.Join(memDir, "global", "cards", "x.md"))
	if !overlaps || !inside || rel != "global/cards/x.md" {
		t.Fatalf("inside = (%q, %v, %v)", rel, inside, overlaps)
	}
	_, inside, overlaps = r.MatchesHostPath(filepath.Join(base, ".agents"))
	if !overlaps || inside {
		t.Fatalf("ancestor = (%v, %v), want (false, true)", inside, overlaps)
	}
	_, inside, overlaps = r.MatchesHostPath(filepath.Join(base, "notes"))
	if overlaps || inside {
		t.Fatalf("sibling = (%v, %v), want (false, false)", inside, overlaps)
	}
}

func TestLockAfterListCacheAndExternalDirRemoval(t *testing.T) {
	base := t.TempDir()
	memDir := filepath.Join(base, "memories")
	lockDir := filepath.Join(base, "locks")
	if err := os.MkdirAll(memDir, 0o700); err != nil {
		t.Fatal(err)
	}
	r1, err := localroot.Open(memDir, lockDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r1.Close()

	if err := r1.WithExclusive(func(h localroot.ExclusiveHandle) error {
		_, lerr := h.List()
		return lerr
	}); err != nil {
		t.Fatalf("WithExclusive List: %v", err)
	}

	fence := localroot.FenceCheck{Owner: kernel.OwnerID("u1"), ScopeID: "default", ExpectedEpoch: 0}
	if _, err := r1.Write(t.Context(), "global/cards/first.md", []byte("one"), "", fence); err != nil {
		t.Fatalf("r1 Write: %v", err)
	}
	r2, err := localroot.Open(memDir, lockDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close()
	if _, err := r2.Write(t.Context(), "global/cards/second.md", []byte("two"), "", fence); !errors.Is(err, localroot.ErrLockedElsewhere) {
		t.Fatalf("r2 Write err = %v, want ErrLockedElsewhere", err)
	}

	if err := os.RemoveAll(memDir); err != nil {
		t.Fatal(err)
	}
	if _, err := r1.Write(t.Context(), "global/cards/reborn.md", []byte("reborn"), "", fence); err != nil {
		t.Fatalf("r1 Write after RemoveAll: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(memDir, "global", "cards", "reborn.md"))
	if err != nil || string(got) != "reborn" {
		t.Fatalf("reborn file = (%q, %v), want (\"reborn\", nil)", got, err)
	}
}

func TestEnsureDirCreatesIdempotentAndRecreates(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	memDir := filepath.Join(base, "memories")
	lockDir := filepath.Join(base, "locks")
	r, err := localroot.Open(memDir, lockDir, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer r.Close()

	if _, err := os.Stat(memDir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("memDir unexpectedly exists before EnsureDir: %v", err)
	}
	if err := r.EnsureDir(); err != nil {
		t.Fatalf("EnsureDir first: %v", err)
	}
	if st, err := os.Stat(memDir); err != nil || !st.IsDir() {
		t.Fatalf("memDir after EnsureDir = (%v, %v), want dir", st, err)
	}
	if err := r.EnsureDir(); err != nil {
		t.Fatalf("EnsureDir idempotent: %v", err)
	}
	if err := os.RemoveAll(memDir); err != nil {
		t.Fatalf("RemoveAll memDir: %v", err)
	}
	if err := r.EnsureDir(); err != nil {
		t.Fatalf("EnsureDir recreate: %v", err)
	}
	if st, err := os.Stat(memDir); err != nil || !st.IsDir() {
		t.Fatalf("memDir after recreate = (%v, %v), want dir", st, err)
	}
}
