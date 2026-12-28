package loop_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

// A send-now during a tool batch moves every call of it to the
// background, the one already waiting and the one that starts after the
// send-now; the next round's call is not moved (old
// TestSendNowBeforeToolRegistration, TestSendNowDuringExecutionStartReturnsReceipt,
// TestSendNowElsewhereDetachesTheRunningTool through the commit's Hint).
func TestSendNowMovesTheWholeBatch(t *testing.T) {
	t.Parallel()
	harnessesBoth(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{calls: []llm.ToolCall{call("c1", "Slow", `{"n":1}`), call("c2", "Slow", `{"n":2}`)}, stop: "tool_calls"},
			turn{calls: []llm.ToolCall{call("c3", "Quick", `{}`)}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		h.batches = app.NewBatches()
		h.batches.Start(ctx, h.mem.d.DB.Hints())
		first, sent := make(chan struct{}), make(chan struct{})
		var mu sync.Mutex
		execs := map[string]kernel.ExecID{}
		seen := func(name string, inv toolrt.Invocation) {
			mu.Lock()
			defer mu.Unlock()
			execs[name] = inv.Exec
		}
		slow := tool.Traits{Idempotent: tool.Yes, Yieldable: tool.Yes, ConcurrentSafe: tool.Yes}
		h.tool("Slow", slow, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			seen(inv.Args, inv)
			if inv.Args == `{"n":1}` {
				close(first)
			} else {
				<-sent // starts after the send-now committed
			}
			select {
			case <-inv.YieldNow:
			case <-time.After(10 * time.Second):
				return toolrt.Outcome{}, context.DeadlineExceeded
			}
			d := tool.Deferred{Kind: tool.DeferBackground, Exec: inv.Exec, Pos: inv.Pos, Handle: []byte("h")}
			o := callOut("moved "+string(inv.Exec), false)
			o.Deferred = &d
			return o, nil
		})
		h.tool("Quick", tool.Traits{Idempotent: tool.Yes, Yieldable: tool.Yes, ConcurrentSafe: tool.Yes}, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			seen("quick", inv)
			select {
			case <-inv.YieldNow:
				return toolrt.Outcome{}, context.Canceled
			default:
				return callOut("quick", false), nil
			}
		})
		go func() {
			<-first
			sendNow(t, h, "rx1")
			close(sent)
		}()
		h.mustDrive(app.Ended)
		got := h.results()
		if len(got) != 3 || got[2] != "quick" {
			t.Fatalf("results %q; want two receipts and the next round's own result", got)
		}
		for _, c := range []string{`{"n":1}`, `{"n":2}`} {
			if e := execution(t, h.mem.d, execs[c]); e.Delivery() != domain.Background {
				t.Errorf("call %s is %s; want background", c, e.Delivery())
			}
		}
		if e := execution(t, h.mem.d, execs["quick"]); e.Delivery() != domain.Foreground || !e.IsEnded() {
			t.Errorf("the next batch's call is %s; want ended in the foreground", e.Delivery())
		}
	})
}

// sendNow commits what a send-now commits for the batch: its Hint.
func sendNow(t *testing.T, h *harness, run kernel.ExecID) {
	t.Helper()
	err := h.mem.d.DB.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		return h.mem.d.DB.Hints().Publish(tx, app.SendNowTopic, []byte(run))
	})
	if err != nil {
		t.Error(err)
	}
}
