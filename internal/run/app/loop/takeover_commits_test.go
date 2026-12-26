package loop_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/eino/schema"
	"github.com/mochyai/mochy/internal/kernel"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

// committedCrash loses the lease at the at-th commit. By default the commit
// lands and the holder never learns of it. With before, only the commits
// after ran reports true count, and the one lost rolls back instead: what
// the holder did up to it (a tool it ran) has no record.
type committedCrash struct {
	store.Transactor
	count  *atomic.Int32
	at     int32
	before bool
	ran    func() bool
}

func (x committedCrash) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	if x.before {
		return x.Transactor.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			if err := fn(ctx, tx); err != nil || !x.ran() {
				return err
			}
			if x.count.Add(1) == x.at {
				return store.ErrLeaseLost
			}
			return nil
		}, opts...)
	}
	if err := x.Transactor.InTx(ctx, fn, opts...); err != nil {
		return err
	}
	if x.count.Add(1) == x.at {
		return store.ErrLeaseLost
	}
	return nil
}

func TestTakeoverAtEveryLoopCommit(t *testing.T) {
	t.Parallel()
	harnessesBoth(t, func(t *testing.T, newHarness harnessFactory) {
		run := func(t *testing.T, crashAt int32) ([]string, int32) {
			h := newHarness(t,
				turn{calls: []schema.ToolCall{call("read", "read", "{}")}},
				turn{calls: []schema.ToolCall{call("ask", "ask", "{}")}},
				turn{calls: []schema.ToolCall{call("bg", "background", "{}"), call("child", "delegate", `{"task":"x"}`)}},
				turn{text: "done"})
			h.tool("read", idem, reply("file"))
			h.tool("ask", asker, deferring(tool.DeferQuestion))
			h.tool("delegate", delegator, deferring(tool.DeferDelegation))
			h.tool("background", tool.Traits{Idempotent: tool.Yes, Yieldable: tool.Yes, ConcurrentSafe: tool.No}, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
				return toolrt.Outcome{Result: callOut("background started", false).Result, Deferred: &tool.Deferred{Kind: tool.DeferBackground, Exec: inv.Exec, Pos: inv.Pos, Handle: []byte("handle")}}, nil
			})
			var commits atomic.Int32
			h.db = func(tx store.Transactor) store.Transactor {
				return committedCrash{Transactor: tx, count: &commits, at: crashAt}
			}
			for range 10 {
				res, err := h.drive(t.Context(), false)
				if err != nil {
					t.Fatal(err)
				}
				switch res.Kind {
				case app.LeaseLost:
					h.mem.d = newFx(t, h.mem.d.DB)
					continue
				case app.Parked:
					for _, key := range res.Outcome.Waiting {
						// Question and delegation settlements are persisted by their owning
						// contexts; the loop only consumes them on the next attempt.
						if key.Ordinal == 0 && len(res.Outcome.Delegations) == 0 {
							h.mem.Answer(domain.Settlement{Key: key, Kind: domain.SettleAnswer, Intent: domain.IntentQuestion, Payload: "answer"})
						}
					}
					for _, d := range res.Outcome.Delegations {
						h.mem.SetResult(domain.ExecOf("r1", domain.CallKey{Node: kernel.NodeID(d.Pos.Path), Ordinal: d.Pos.Index}), domain.Settlement{Kind: domain.SettleDelegation, Payload: "child done"})
					}
				case app.Ended:
					counts := map[string]int{}
					for _, n := range h.mem.Nodes() {
						if n.Msg.Role == schema.Tool {
							counts[n.Msg.ToolCallID]++
						}
					}
					for _, id := range []string{"read", "ask", "bg", "child"} {
						if counts[id] != 1 {
							t.Fatalf("call %s has %d results", id, counts[id])
						}
					}
					return h.roles(), commits.Load()
				default:
					t.Fatalf("drive %+v", res)
				}
			}
			t.Fatal("attempts did not finish")
			return nil, 0
		}
		want, n := run(t, 0)
		for k := int32(1); k <= n; k++ {
			t.Run(fmt.Sprintf("commit-%d", k), func(t *testing.T) {
				t.Parallel()
				got, _ := run(t, k)
				if !slices.Equal(got, want) {
					t.Fatalf("takeover history %q, reference %q", got, want)
				}
			})
		}
	})
}

// writeResults is the committed results of the write call. History is the
// only fact source: a holder that loses its lease right after committing a
// result never streamed it, and the next gen does not stream it again, so
// the stream shows a result at most once and history exactly once.
func writeResults(h *harness) []string {
	var out []string
	for _, n := range h.mem.Nodes() {
		if n.Msg.Role == schema.Tool && n.Msg.ToolCallID == "write" {
			out = append(out, n.Msg.Content)
		}
	}
	return out
}

func TestUnsafeCallTakeoverAtEveryCommit(t *testing.T) {
	t.Parallel()
	harnessesBoth(t, func(t *testing.T, newHarness harnessFactory) {
		run := func(t *testing.T, crashAt int32, before bool) (int32, bool) {
			turns := []turn{{calls: []schema.ToolCall{call("write", "write", "{}")}}, {text: "done"}}
			if before {
				// A lost round commit makes the model answer once more.
				turns = append(turns, turn{text: "done"})
			}
			h := newHarness(t, turns...)
			h.tool("write", unsafe, reply("written"))
			var commits atomic.Int32
			h.db = func(tx store.Transactor) store.Transactor {
				return committedCrash{Transactor: tx, count: &commits, at: crashAt, before: before,
					ran: func() bool { return h.execCount("write") > 0 }}
			}
			for range 4 {
				res, err := h.drive(t.Context(), false)
				if err != nil {
					t.Fatal(err)
				}
				if res.Kind == app.LeaseLost {
					h.mem.d = newFx(t, h.mem.d.DB)
					continue
				}
				if res.Kind != app.Ended {
					t.Fatalf("drive %+v", res)
				}
				results := writeResults(h)
				if n := strings.Count(strings.Join(idsOf(h, runevent.ToolCallResult), ","), "write"); n > 1 {
					t.Fatalf("the stream shows the write result %d times", n)
				}
				if len(results) != 1 || h.execCount("write") > 1 {
					t.Fatalf("results %q, executions %d", results, h.execCount("write"))
				}
				interrupted := results[0] == domain.TextInterrupted
				if !interrupted && (results[0] != "written" || h.execCount("write") != 1) {
					t.Fatalf("results %q, executions %d", results, h.execCount("write"))
				}
				return commits.Load(), interrupted
			}
			t.Fatal("takeover did not finish")
			return 0, false
		}
		// A commit that lands, and a commit that rolls back after the tool ran:
		// the second leaves a tool with no record, which must never run again.
		for _, before := range []bool{false, true} {
			commits, _ := run(t, 0, before)
			interrupted := false
			for k := int32(1); k <= commits; k++ {
				t.Run(fmt.Sprintf("before=%v/%d", before, k), func(t *testing.T) {
					_, lost := run(t, k, before)
					interrupted = interrupted || lost
				})
			}
			if !interrupted {
				t.Errorf("no adopted unsafe-call boundary was exercised (before=%v)", before)
			}
		}
	})
}
