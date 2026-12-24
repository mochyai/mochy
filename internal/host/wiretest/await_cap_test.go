package wiretest

import (
	"context"
	"fmt"
	"github.com/mochyai/mochy/internal/host/wire"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// heldAwaits holds every tools.await open until release closes.
type heldAwaits struct {
	jobsFake
	started chan struct{}
	release chan struct{}
}

func (*heldAwaits) GivenUpIn(context.Context, store.Tx, workdomain.ItemID) error { return nil }

func (h *heldAwaits) Run(ctx context.Context, _ toolsapp.AwaitPayload, _ kernel.LeaseRef, _ <-chan struct{}) error {
	h.started <- struct{}{}
	select {
	case <-h.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// TestManyBackgroundCommandsAllFollowed (17-added-restrictions P2
// background row): the old worker launched every claimed attempt without a
// concurrency bound (910e189 internal/biz/task/worker.go:193-202). With 70
// background commands running at once, every one is followed and the 70th
// result commits as soon as its command ends.
func TestManyBackgroundCommandsAllFollowed(t *testing.T) {
	t.Parallel()
	const n = 70
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		h := &heldAwaits{started: make(chan struct{}, n), release: make(chan struct{})}
		js := h.jobsFake.jobs()
		js.Await = h
		r := newRig(t, db, js)
		ids := make([]workdomain.ItemID, n)
		for i := range ids {
			exec := kernel.ExecID("x" + string(rune('A'+i/26)) + string(rune('a'+i%26)))
			b, err := toolsapp.EncodeAwait(toolsapp.AwaitPayload{Scope: toolrt.AwaitScope{Exec: exec}, Deferred: tool.Deferred{Exec: exec}})
			if err != nil {
				t.Fatal(err)
			}
			ids[i] = r.enqueue(t, toolsapp.KindAwait, b)
		}
		p := workapp.NewProcess(db.Process(), workapp.Options{})
		ctx, cancel := context.WithCancel(t.Context())
		var wg sync.WaitGroup
		wg.Go(func() {
			workapp.ClaimLoop{Items: r.w, Hints: db.Hints(), Clock: r.clock, Kinds: r.reg, Process: p,
				Attempt: workapp.RunAttempt{Items: r.w, Clock: r.clock, Process: p}}.Run(ctx)
		})
		defer func() { cancel(); wg.Wait() }()
		deadline := time.After(20 * time.Second)
		for i := range n {
			select {
			case <-h.started:
			case <-deadline:
				t.Fatalf("%d of %d background commands are followed", i, n)
			}
		}
		close(h.release)
		for _, id := range ids {
			waitState(t, r, id, workdomain.Succeeded)
		}
	})
}

func waitState(t *testing.T, r *rig, id workdomain.ItemID, want workdomain.ItemState) {
	t.Helper()
	testkit.EventuallyNoError(t, "item "+string(id)+" to be "+fmt.Sprint(want), testkit.Patience, func() error {
		if got := r.item(t, id).State(); got != want {
			return fmt.Errorf("state %v", got)
		}
		return nil
	})
}
