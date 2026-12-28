//go:build darwin || linux || windows

package localroot_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
)

// TestCrossWriterGuardSerializesAndPostSyncFenceAborts covers §4.2 item 1:
//   - Concurrent WritePermitted (hostexec) and WriteFencedAtomic (dirworld/LocalTree)
//     carrying the same old Guard serialize under Root.mu: exactly one wins and
//     the other fails CAS with ErrConflict.
//   - A cross-epoch reset between OpenPermit and WritePermitted is rejected.
//   - Post-fsync SetAfterSyncHook cancellation of caller ctx on WritePermitted
//     and slot-loss on WriteFencedAtomic both abort, clean temp sibling files,
//     and leave the existing target intact.
func TestCrossWriterGuardSerializesAndPostSyncFenceAborts(t *testing.T) {
	memDir := filepath.Join(t.TempDir(), "memories")
	gate := newFakeFenceGate()
	owner := kernel.OwnerID("u1")
	const scope = "default"
	const rel = "global/cards/race.md"
	gate.set(owner, scope, fakeFenceState{resetEpoch: 1, activeLibrarianRun: "lib-1"})

	r, err := localroot.Open(memDir, "", gate)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	baseFence := localroot.FenceCheck{Owner: owner, ScopeID: scope, ExpectedEpoch: 1}
	baseTok, err := r.Write(t.Context(), rel, []byte("base\n"), "", baseFence)
	if err != nil {
		t.Fatalf("seed write: %v", err)
	}

	// 1. Concurrent WritePermitted vs WriteFencedAtomic sharing old baseTok.
	p, err := r.OpenPermit(t.Context(), localroot.PermitWrite, rel, baseFence)
	if err != nil {
		t.Fatalf("OpenPermit: %v", err)
	}
	defer p.Close()
	r.BindCall("call-race", p.ID())

	checkBase := func(rt *os.Root, clean string) (bool, error) {
		cur, rerr := rt.ReadFile(clean)
		if rerr != nil {
			return false, rerr
		}
		if localroot.SHA256Hex(cur) != baseTok {
			return false, localroot.ErrConflict
		}
		return false, nil
	}
	start := make(chan struct{})
	var (
		wg        sync.WaitGroup
		errPermit error
		errFenced error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		errPermit = r.WritePermitted(t.Context(), "call-race", rel, []byte("from-hostexec\n"), checkBase)
	}()
	go func() {
		defer wg.Done()
		<-start
		f := localroot.FenceCheck{Owner: owner, ScopeID: scope, ExpectedEpoch: 1, RunID: "lib-1"}
		errFenced = r.WriteFencedAtomic(t.Context(), rel, []byte("from-dirworld\n"), f, checkBase)
	}()
	close(start)
	wg.Wait()

	wins := 0
	if errPermit == nil {
		wins++
	} else if !errors.Is(errPermit, localroot.ErrConflict) {
		t.Fatalf("WritePermitted unexpected err = %v", errPermit)
	}
	if errFenced == nil {
		wins++
	} else if !errors.Is(errFenced, localroot.ErrConflict) {
		t.Fatalf("WriteFencedAtomic unexpected err = %v", errFenced)
	}
	if wins != 1 {
		t.Fatalf("expected exactly 1 winner under shared guard, got wins=%d (permit=%v fenced=%v)", wins, errPermit, errFenced)
	}
	curBytes, curMeta, err := r.Read(rel)
	if err != nil {
		t.Fatalf("read winner: %v", err)
	}

	// 2. Pre-lock cross-epoch Reset between OpenPermit and WritePermitted.
	pStale, err := r.OpenPermit(t.Context(), localroot.PermitWrite, rel, baseFence)
	if err != nil {
		t.Fatalf("OpenPermit stale: %v", err)
	}
	defer pStale.Close()
	r.BindCall("call-stale-ep", pStale.ID())
	gate.set(owner, scope, fakeFenceState{resetEpoch: 2, activeLibrarianRun: "lib-2"})
	if err := r.WritePermitted(t.Context(), "call-stale-ep", rel, []byte("resurrect\n"), nil); !errors.Is(err, localroot.ErrConflict) {
		t.Fatalf("pre-lock cross-epoch WritePermitted err = %v, want ErrConflict", err)
	}

	// 3. Post-fsync ctx cancellation on WritePermitted cleans temp and keeps target.
	ctxCancel, cancel := context.WithCancel(t.Context())
	defer cancel()
	ep2Fence := localroot.FenceCheck{Owner: owner, ScopeID: scope, ExpectedEpoch: 2}
	pCancel, err := r.OpenPermit(ctxCancel, localroot.PermitWrite, rel, ep2Fence)
	if err != nil {
		t.Fatalf("OpenPermit cancel: %v", err)
	}
	defer pCancel.Close()
	r.BindCall("call-cancel-after-sync", pCancel.ID())
	r.SetAfterSyncHook(func(string) { cancel() })
	err = r.WritePermitted(ctxCancel, "call-cancel-after-sync", rel, []byte("aborted-permit\n"), nil)
	r.SetAfterSyncHook(nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("post-sync cancelled WritePermitted err = %v, want context.Canceled", err)
	}
	assertTempClean(t, filepath.Join(memDir, "global", "cards"))
	if after, _, _ := r.Read(rel); string(after) != string(curBytes) {
		t.Fatalf("target changed after cancelled WritePermitted: got %q, want %q", after, curBytes)
	}

	// 4. Post-fsync slot loss on WriteFencedAtomic cleans temp and keeps target.
	r.SetAfterSyncHook(func(string) {
		gate.set(owner, scope, fakeFenceState{resetEpoch: 2, activeLibrarianRun: "other-run"})
	})
	slotFence := localroot.FenceCheck{Owner: owner, ScopeID: scope, ExpectedEpoch: 2, RunID: "lib-2"}
	err = r.WriteFencedAtomic(t.Context(), rel, []byte("aborted-slot\n"), slotFence, func(_ *os.Root, _ string) (bool, error) {
		return false, nil
	})
	r.SetAfterSyncHook(nil)
	if !errors.Is(err, localroot.ErrConflict) {
		t.Fatalf("post-sync slot-lost WriteFencedAtomic err = %v, want ErrConflict", err)
	}
	assertTempClean(t, filepath.Join(memDir, "global", "cards"))
	if after, meta, _ := r.Read(rel); string(after) != string(curBytes) || meta.Token != curMeta.Token {
		t.Fatalf("target changed after slot-lost WriteFencedAtomic: got %q, want %q", after, curBytes)
	}
}

func assertTempClean(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") || strings.Contains(e.Name(), ".tmp") {
			t.Fatalf("leftover temporary file in %s: %s", dir, e.Name())
		}
	}
}
