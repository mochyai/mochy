package loop_test

import (
	"context"
	"slices"
	"testing"
	"time"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/llm"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	storeapp "github.com/mochyai/mochy/internal/store/app"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// The first segment has finished. Stop after the second segment's lease is
// durable, before the driver has acknowledged its COMMIT.
func TestStopDuringExecAdoption(t *testing.T) {
	t.Parallel()
	matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
		h := newHarnessOn(t, db, turn{calls: []llm.ToolCall{call("r", "read", "{}"), call("s", "shell", "{}")}, stop: "tool_calls"})
		h.tool("read", idem, reply("file body"))
		h.tool("shell", unsafe, reply("unexpected"))
		bounded, release := context.WithTimeout(t.Context(), 10*time.Second)
		defer release()
		ctx, cancel := context.WithCancelCause(bounded)
		defer cancel(nil)
		shell := domain.ExecOf("r1", domain.CallKey{Node: "n1", Ordinal: 1})
		driveCtx := context.WithValue(ctx, commitHookKey{}, func(txCtx context.Context) {
			if ctx.Err() != nil || h.execCount("read") == 0 {
				return
			}
			ok, err := h.mem.HasExec(t.Context(), shell)
			if err != nil {
				t.Error(err)
			}
			if ok {
				want, _ := ctx.Deadline()
				if deadline, ok := txCtx.Deadline(); !ok || deadline.After(want) {
					t.Errorf("lease COMMIT deadline = %v, want no later than %v", deadline, want)
				}
				cancel(execdomain.ErrStopped)
			}
		})
		res, err := h.drive(driveCtx, false)
		if err != nil || res.Kind != app.Stopped || h.execCount("shell") != 0 {
			t.Fatalf("drive = %+v, %v; shell ran %d times", res, err, h.execCount("shell"))
		}
		if got, want := h.roles(), []string{"user:hello", "assistant:", "tool:file body", "tool:" + domain.TextCancelled}; !slices.Equal(got, want) {
			t.Fatalf("history = %v, want %v", got, want)
		}
	}, matrix.Wrap(func(e storeapp.Engine) storeapp.Engine { return stopEngine{e} }))
}

type commitHookKey struct{}
type baseEngine = storeapp.Engine
type stopEngine struct{ baseEngine }

func (e stopEngine) Begin(ctx context.Context) (storeapp.EngineTx, error) {
	tx, err := e.baseEngine.Begin(ctx)
	hook, _ := ctx.Value(commitHookKey{}).(func(context.Context))
	if err != nil || hook == nil {
		return tx, err
	}
	return stopTx{tx, ctx, hook}, nil
}

type stopTx struct {
	storeapp.EngineTx
	ctx  context.Context
	hook func(context.Context)
}

// Like a driver reading the reply on the transaction context, lose the
// acknowledgement only if cancellation actually reaches that context.
func (tx stopTx) Commit() error {
	if err := tx.EngineTx.Commit(); err != nil {
		return err
	}
	tx.hook(tx.ctx)
	if tx.ctx.Err() != nil {
		return store.ErrCommitUnknown
	}
	return nil
}
