//go:build darwin || linux || windows

package dirworld_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/environment/app/dirworld"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/execenvtest"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
)

func TestDirWorldContract(t *testing.T) {
	execenvtest.RunConfinedFS(t, func(t *testing.T, rootDir string) execenv.World {
		mr, err := localroot.Open(rootDir, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { mr.Close() })
		return dirworld.Bind(mr, "u1", "default", "run-1", 0, false)
	})
}

type stubGate struct {
	mu     sync.Mutex
	epoch  int64
	active kernel.RunID
}

func (g *stubGate) Check(_ context.Context, req localroot.FenceCheck) error {
	g.mu.Lock()
	ep, active := g.epoch, g.active
	g.mu.Unlock()
	if ep != req.ExpectedEpoch {
		return fmt.Errorf("%w: epoch mismatch", localroot.ErrConflict)
	}
	if req.RunID != "" && active != req.RunID {
		return fmt.Errorf("%w: slot lost", localroot.ErrConflict)
	}
	return nil
}

func TestDirWorldConfinedAndSlotFenced(t *testing.T) {
	owner := kernel.OwnerID("u1")
	runID := kernel.RunID("run-lib")
	gate := &stubGate{epoch: 1, active: runID}
	mr, err := localroot.Open(t.TempDir(), "", gate)
	if err != nil {
		t.Fatal(err)
	}
	defer mr.Close()

	w := dirworld.Bind(mr, owner, "default", runID, 1, false)
	if caps := w.Capabilities(); !caps.FS || caps.Process {
		t.Fatalf("Capabilities = %+v", caps)
	}
	if w.Ref() != (execenv.Ref{}) {
		t.Fatalf("Ref = %+v, want zero", w.Ref())
	}
	if b, err := w.Browser(t.Context()); b != nil || err != nil {
		t.Fatalf("Browser = (%v, %v), want (nil, nil)", b, err)
	}
	ext, err := w.FS().Extensions(t.Context())
	if err != nil {
		t.Fatalf("Extensions: %v", err)
	}
	if ext != (execenv.FSExtensions{}) {
		t.Fatalf("Extensions = %+v, want all nil", ext)
	}

	if _, err := w.FS().Resolve(t.Context(), "../outside.md"); !errors.Is(err, execenv.ErrOutsideRoot) {
		t.Fatalf("escape Resolve err = %v, want ErrOutsideRoot", err)
	}

	tgt, err := w.FS().Resolve(t.Context(), "global/cards/a.md")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	ver, err := w.FS().Write(t.Context(), tgt, []byte("hello"), execenv.CreateIfAbsent())
	if err != nil || ver == "" {
		t.Fatalf("Write: ver=%q err=%v", ver, err)
	}

	gate.mu.Lock()
	gate.active = "other-run"
	gate.mu.Unlock()
	if _, err := w.FS().Write(t.Context(), tgt, []byte("stale"), execenv.IfVersion(ver)); !errors.Is(err, execenv.ErrVersionConflict) {
		t.Fatalf("post-slot-loss Write err = %v, want ErrVersionConflict", err)
	}
}
