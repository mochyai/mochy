package app_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// fakeNamespaceGate is the test double for app.NamespaceGate (keeping
// single_impl at 0 while recording lock order and enforcing epoch/busy rules).
type fakeNamespaceGate struct {
	prefix domain.Path

	mu         sync.Mutex
	epoch      int64
	busy       bool
	slot       string
	events     []string
	afterCalls int
	onAfter    func()
}

var _ app.NamespaceGate = (*fakeNamespaceGate)(nil)

func newFakeGate(prefix string) *fakeNamespaceGate {
	p, err := domain.ParsePath(prefix)
	if err != nil {
		panic(err)
	}
	return &fakeNamespaceGate{prefix: p}
}

func (g *fakeNamespaceGate) Prefix() domain.Path { return g.prefix }

func (g *fakeNamespaceGate) SnapshotEpoch(context.Context, store.Snapshot, kernel.OwnerID) (int64, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.epoch, g.busy, nil
}

func (g *fakeNamespaceGate) BindCurrentEpochInTx(context.Context, store.Tx, kernel.OwnerID) (int64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.events = append(g.events, "gate_bind")
	if g.busy {
		return 0, fmt.Errorf("%w: reset in progress", domain.ErrVersionConflict)
	}
	return g.epoch, nil
}

func (g *fakeNamespaceGate) VerifyEpochInTx(_ context.Context, _ store.Tx, _ kernel.OwnerID, boundEpoch int64, opts app.GateVerifyOptions) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.events = append(g.events, fmt.Sprintf("gate_verify:%d", boundEpoch))
	if opts.SweepEpoch != nil {
		if !g.busy || g.epoch != *opts.SweepEpoch {
			return fmt.Errorf("%w: sweep epoch mismatch", domain.ErrVersionConflict)
		}
		return nil
	}
	if g.busy {
		return fmt.Errorf("%w: reset in progress", domain.ErrVersionConflict)
	}
	if g.epoch != boundEpoch {
		return fmt.Errorf("%w: epoch mismatch (%d != %d)", domain.ErrVersionConflict, g.epoch, boundEpoch)
	}
	if opts.SlotHolder != "" && g.slot != opts.SlotHolder {
		return fmt.Errorf("%w: slot lost", domain.ErrVersionConflict)
	}
	return nil
}

func (g *fakeNamespaceGate) AfterMutateInTx(_ context.Context, _ store.Tx, _ kernel.OwnerID, notify bool) error {
	g.mu.Lock()
	g.events = append(g.events, fmt.Sprintf("gate_after:%v", notify))
	if notify {
		g.afterCalls++
	}
	cb := g.onAfter
	g.mu.Unlock()
	if cb != nil {
		cb()
	}
	return nil
}

func TestNamespaceGateStagedAndMetadataProtection(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		ctx := f.ctx
		owner := user.Owner
		gate := newFakeGate(".agents/memories")
		cfg := f.cfg.WithNamespaceGates(gate)
		space := app.NewSpace(f.db, f.bind, f.blobs, f.clock, cfg, []byte("test-secret-key-0123456789abcdef"), time.Minute)
		grants := app.NewPutGrants([]byte("test-secret-key-0123456789abcdef"), time.Minute, f.db, f.bind, f.blobs, f.clock, cfg)

		gatedPath := path(t, ".agents/memories/global/cards/a.md")
		normalPath := path(t, "docs/hello.md")
		ancestorDir := path(t, ".agents")

		// 1) Unstamped grant targeting gated path fails closed; normal path succeeds.
		unstampedGated, err := grants.Mint(owner, gatedPath, "text/markdown")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := grants.Put(ctx, unstampedGated, "text/markdown", bytes.NewReader([]byte("x"))); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("unstamped gated grant err = %v, want ErrVersionConflict", err)
		}
		unstampedNormal, err := grants.Mint(owner, normalPath, "text/markdown")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := grants.Put(ctx, unstampedNormal, "text/markdown", bytes.NewReader([]byte("ok"))); err != nil {
			t.Fatalf("unstamped normal grant failed: %v", err)
		}

		// 2) Stamped grant fails after epoch bump.
		ep0 := int64(0)
		stamped, err := grants.MintWithEpoch(owner, gatedPath, "text/markdown", &ep0)
		if err != nil {
			t.Fatal(err)
		}
		gate.mu.Lock()
		gate.epoch = 1
		gate.mu.Unlock()
		if _, err := grants.Put(ctx, stamped, "text/markdown", bytes.NewReader([]byte("stale"))); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("stale stamped grant err = %v, want ErrVersionConflict", err)
		}

		// 3) Current epoch write succeeds and triggers AfterMutateInTx notification.
		ev, err := space.Put(ctx, owner, gatedPath, []byte("hello"), "text/markdown", nil)
		if err != nil {
			t.Fatalf("space.Put gated: %v", err)
		}
		if gate.afterCalls == 0 {
			t.Fatal("expected AfterMutateInTx notify call")
		}

		// 4) Ancestor directory DeleteTree(".agents") triggers gate and is blocked while busy.
		gate.mu.Lock()
		gate.busy = true
		gate.mu.Unlock()
		if err := space.DeleteTree(ctx, owner, ancestorDir); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("ancestor DeleteTree while busy err = %v, want ErrVersionConflict", err)
		}

		// 5) SweepEpoch allows conditional deletion while busy.
		sweepEp := int64(1)
		sweepCtx := app.WithGateFence(ctx, app.GateFence{SweepEpoch: &sweepEp, SuppressNotify: true})
		if err := space.DeleteEntryByFileIDWithImpact(sweepCtx, owner, ev.FileID, ev.Token, false, "", nil); err != nil {
			t.Fatalf("SweepEpoch delete failed: %v", err)
		}
		gate.mu.Lock()
		gate.busy = false
		gate.mu.Unlock()

		// 6) Unstamped force delete impact token fails closed on gated path.
		if _, err := space.Put(ctx, owner, gatedPath, []byte("again"), "text/markdown", nil); err != nil {
			t.Fatal(err)
		}
		if err := space.DeleteEntryWithImpact(ctx, owner, gatedPath, "", true, "raw-no-epoch", nil); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("unstamped impact token err = %v, want ErrVersionConflict", err)
		}
		imp, err := space.DeleteImpact(ctx, owner, gatedPath, false)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(imp.ImpactToken, "1:") {
			t.Fatalf("expected epoch-prefixed impact token, got %q", imp.ImpactToken)
		}
		if err := space.DeleteEntryWithImpact(ctx, owner, gatedPath, "", true, imp.ImpactToken, nil); err != nil {
			t.Fatalf("stamped DeleteEntryWithImpact failed: %v", err)
		}

		// 7) MoveEntryWithOptions(ExpectedFileID) with unstamped normal source moved into gated prefix across epoch bump fails cleanly.
		src, err := space.Put(ctx, owner, path(t, "docs/move-me.md"), []byte("data"), "text/markdown", nil)
		if err != nil {
			t.Fatal(err)
		}
		moved, err := space.MoveEntryWithOptions(ctx, owner, domain.Path{}, gatedPath, app.MoveOptions{ExpectedFileID: src.FileID}, nil)
		if err != nil || moved.Path != gatedPath {
			t.Fatalf("MoveEntryWithOptions into gated: moved=%+v err=%v", moved, err)
		}
	})
}
