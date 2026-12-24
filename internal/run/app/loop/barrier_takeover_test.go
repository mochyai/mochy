package loop_test

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

// TestBarrierTakeoverMatrix exercises the crash takeover matrix on SQLite (and
// PG when TEST_DATABASE_DSN is set) using production Settlements and real
// execution rows.
func TestBarrierTakeoverMatrix(t *testing.T) {
	t.Parallel()

	// [Read, Edit(Idem=No), exec_command(Idem=Yes)] crashes while Read runs
	// (before Edit is adopted). HasExec(Edit)==false, so all three redispatch in
	// strict order Read -> Edit -> exec_command, with Edit running once.
	t.Run("unadopted edit redispatches all in order", func(t *testing.T) {
		t.Parallel()
		harnesses(t, func(t *testing.T, newHarness harnessFactory) {
			h := newHarness(t,
				turn{calls: []schema.ToolCall{
					call("r0", "Read", `{"file_path":"/a.go"}`),
					call("e1", "Edit", `{"file_path":"/a.go"}`),
					call("sh2", "exec_command", `{"cmd":"test"}`),
				}, stop: "tool_calls"},
				turn{text: "done", stop: "stop"})

			var readRuns atomic.Int32
			var mu sync.Mutex
			var order []string
			h.tool("Read", safeRead, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
				if readRuns.Add(1) == 1 {
					return toolrt.Outcome{}, app.ErrFenced
				}
				mu.Lock()
				order = append(order, "Read")
				mu.Unlock()
				return callOut("v1", false), nil
			})
			h.tool("Edit", serialWrite, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
				mu.Lock()
				order = append(order, "Edit")
				mu.Unlock()
				return callOut("edited", false), nil
			})
			h.tool("exec_command", serialExec, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
				mu.Lock()
				order = append(order, "exec_command")
				mu.Unlock()
				return callOut("passed", false), nil
			})

			h.mustDrive(app.LeaseLost)
			node := h.mem.Nodes()[1].ID
			hasEdit, err := app.Settlements{Exec: h.mem.d.Exec}.HasExec(t.Context(), domain.ExecOf("r1", domain.CallKey{Node: node, Ordinal: 1}))
			if err != nil || hasEdit {
				t.Fatalf("HasExec(Edit) = %v, %v; want false before Edit segment starts", hasEdit, err)
			}

			h.mustDrive(app.Ended)
			if !slices.Equal(order, []string{"Read", "Edit", "exec_command"}) {
				t.Fatalf("order = %v, want [Read Edit exec_command]", order)
			}
			if h.execCount("Edit") != 1 {
				t.Fatalf("Edit ran %d times, want 1", h.execCount("Edit"))
			}
		})
	})

	// [Read(committed), Edit(adopted, uncommitted), exec_command(unadopted)]
	// crashes while Edit runs. Both Edit and exec_command become ActInterrupted,
	// exec_command runs 0 times and never creates an exec row.
	t.Run("adopted edit crash interrupts subsequent exec without creating row", func(t *testing.T) {
		t.Parallel()
		harnesses(t, func(t *testing.T, newHarness harnessFactory) {
			h := newHarness(t,
				turn{calls: []schema.ToolCall{
					call("r0", "Read", `{"file_path":"/a.go"}`),
					call("e1", "Edit", `{"file_path":"/a.go"}`),
					call("sh2", "exec_command", `{"cmd":"test"}`),
				}, stop: "tool_calls"},
				turn{text: "done", stop: "stop"})

			h.tool("Read", safeRead, reply("v1"))
			h.tool("Edit", serialWrite, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
				return toolrt.Outcome{}, app.ErrFenced
			})
			h.tool("exec_command", serialExec, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
				t.Error("exec_command must not run after interrupted Edit barrier")
				return callOut("ran", false), nil
			})

			h.mustDrive(app.LeaseLost)
			node := h.mem.Nodes()[1].ID
			h.mustDrive(app.Ended)

			if h.execCount("exec_command") != 0 {
				t.Fatalf("exec_command ran %d times, want 0", h.execCount("exec_command"))
			}
			hasExec, err := app.Settlements{Exec: h.mem.d.Exec}.HasExec(t.Context(), domain.ExecOf("r1", domain.CallKey{Node: node, Ordinal: 2}))
			if err != nil || hasExec {
				t.Fatalf("HasExec(exec_command) = %v, %v; want false (no spurious exec row)", hasExec, err)
			}
			byCall := map[string]string{}
			for _, n := range h.mem.Nodes() {
				if n.Msg.Role == schema.Tool {
					byCall[n.Msg.ToolCallID] = n.Msg.Content
				}
			}
			if byCall["e1"] != domain.TextInterrupted || byCall["sh2"] != domain.TextInterrupted {
				t.Fatalf("results = %+v, want TextInterrupted for both e1 and sh2", byCall)
			}
		})
	})

	// [Environment(B) denied, Agent running] with production Settlements ->
	// Environment writes ActDenied, Agent parks waiting on its live child
	// execution with zero re-dispatch and zero extra HasExec queries.
	t.Run("denied env switch preserves running agent without extra HasExec", func(t *testing.T) {
		t.Parallel()
		harnesses(t, func(t *testing.T, newHarness harnessFactory) {
			h := newHarness(t,
				turn{calls: []schema.ToolCall{
					call("env", toolsdomain.ToolEnvironment, `{"action":"switch","environment_id":"B"}`),
					call("ag", "Agent", `{"description":"sub","prompt":"work"}`),
				}, stop: "tool_calls"},
				turn{text: "done", stop: "stop"})

			h.tool(toolsdomain.ToolEnvironment, serialEnv, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
				d, err := inboxapp.ApprovalDeferred(inv.Exec, inv.Pos, "B")
				return toolrt.Outcome{Deferred: &d}, err
			})
			h.tool("Agent", safeAgent, deferring(tool.DeferDelegation))

			res := h.mustDrive(app.Parked)
			node := h.mem.Nodes()[1].ID
			envKey := domain.CallKey{Node: node, Ordinal: 0}
			agKey := domain.CallKey{Node: node, Ordinal: 1}
			agExec := domain.ExecOf("r1", agKey)
			if len(res.Outcome.Delegations) != 1 {
				t.Fatalf("delegations = %+v, want 1", res.Outcome.Delegations)
			}
			// Simulate park() having admitted the child execution row (still running).
			agLease := startChildExec(t, h.mem.d, agExec)

			// User denies B; count HasExec calls on takeover.
			h.mem.Answer(domain.Settlement{Key: envKey, Kind: domain.SettleAnswer, Intent: domain.IntentApproval, Approved: false, Payload: "denied"})
			var hasExecCalls atomic.Int32
			h.ports = func(p *app.Ports) {
				p.Settlements = countingSettlements{SettlementReader: h.mem, hasExecCalls: &hasExecCalls}
			}

			res2 := h.mustDrive(app.Parked)
			if hasExecCalls.Load() != 0 {
				t.Fatalf("HasExec called %d times, want 0 for running delegation", hasExecCalls.Load())
			}
			if h.execCount("Agent") != 1 {
				t.Fatalf("Agent dispatched %d times, want 1 (parked on existing child)", h.execCount("Agent"))
			}
			if !slices.Equal(res2.Outcome.Waiting, []domain.CallKey{agKey}) {
				t.Fatalf("waiting = %+v, want [%v]", res2.Outcome.Waiting, agKey)
			}

			// Child completes and wakes parent -> real result delivered.
			finishChildExec(t, h.mem.d, agExec, agLease, "subagent finished")
			h.mustDrive(app.Ended)
			if got := h.results(); !slices.Contains(got, "subagent finished") {
				t.Fatalf("results = %v, want subagent finished", got)
			}
		})
	})

	// Production Settlements with Agent and SendMessage crashing BEFORE park()
	// admits child execution rows (execapp.ErrNotFound) maps to zero settlement
	// and re-dispatches cleanly once.
	t.Run("production Settlements ErrNotFound before park", func(t *testing.T) {
		t.Parallel()
		harnesses(t, func(t *testing.T, newHarness harnessFactory) {
			h := newHarness(t,
				turn{calls: []schema.ToolCall{
					call("ag", "Agent", `{"description":"sub","prompt":"work"}`),
					call("sm", "SendMessage", `{"to":"b2","message":"hi"}`),
				}, stop: "tool_calls"},
				turn{text: "done", stop: "stop"})
			h.ports = func(p *app.Ports) {
				p.Settlements = app.Settlements{Inbox: h.mem.d.Stores.Inbox, Exec: h.mem.d.Exec}
			}
			h.tool("Agent", safeAgent, deferring(tool.DeferDelegation))
			h.tool("SendMessage", safeSendMsg, deferring(tool.DeferSessionMessage))

			// Seed committed assistant node directly (simulating crash right after
			// CommitRound, before park() admitted child executions).
			h.mem.Seed(msg.Node{
				ID:   "a1",
				Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r1"}},
				Msg: &schema.Message{
					Role: schema.Assistant,
					ToolCalls: []schema.ToolCall{
						call("ag", "Agent", `{"description":"sub","prompt":"work"}`),
						call("sm", "SendMessage", `{"to":"b2","message":"hi"}`),
					},
				},
			})
			res := h.mustDrive(app.Parked)
			if len(res.Outcome.Delegations) != 2 {
				t.Fatalf("delegations = %d, want 2 after ErrNotFound takeover", len(res.Outcome.Delegations))
			}
			if h.execCount("Agent") != 1 || h.execCount("SendMessage") != 1 {
				t.Fatalf("counts Agent=%d SendMessage=%d, want 1 each", h.execCount("Agent"), h.execCount("SendMessage"))
			}
		})
	})

	// [Read(adopted), exec_command(unadopted)] crashes; Read is disabled before
	// recovery. Catalog Traits("Read") prevents false interruptedBarrier, Read
	// closes its historical exec row with EffectEnd and TextToolDisabled, and
	// exec_command runs normally.
	t.Run("disabled historical Read does not block exec_command", func(t *testing.T) {
		t.Parallel()
		harnesses(t, func(t *testing.T, newHarness harnessFactory) {
			h := newHarness(t,
				turn{calls: []schema.ToolCall{
					call("r0", "Read", `{"file_path":"/a.go"}`),
					call("sh1", "exec_command", `{"cmd":"echo hi"}`),
				}, stop: "tool_calls"},
				turn{text: "done", stop: "stop"})

			h.tool("Read", safeRead, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
				return toolrt.Outcome{}, app.ErrFenced
			})
			h.tool("exec_command", serialExec, reply("hi"))

			h.mustDrive(app.LeaseLost)
			node := h.mem.Nodes()[1].ID
			readExec := domain.ExecOf("r1", domain.CallKey{Node: node, Ordinal: 0})
			if e := execution(t, h.mem.d, readExec); e == nil || e.IsEnded() {
				t.Fatalf("Read exec before recovery = %+v, want open adopted row", e)
			}

			// Disable Read (still present in h.allTraits, just like Catalog.Traits).
			h.removeTool("Read")
			h.mustDrive(app.Ended)

			if h.execCount("exec_command") != 1 {
				t.Fatalf("exec_command runs = %d, want 1", h.execCount("exec_command"))
			}
			if e := execution(t, h.mem.d, readExec); e == nil || !e.IsEnded() {
				t.Fatalf("Read exec after recovery = %+v, want ended via EffectEnd", e)
			}
			byCall := map[string]string{}
			for _, n := range h.mem.Nodes() {
				if n.Msg.Role == schema.Tool {
					byCall[n.Msg.ToolCallID] = n.Msg.Content
				}
			}
			if byCall["r0"] != domain.TextToolDisabled || byCall["sh1"] != "hi" {
				t.Fatalf("results = %+v, want Read=TextToolDisabled and exec=hi", byCall)
			}
		})
	})

	// Disabled Agent whose child already finished delivers its real result via
	// ActSettled using catalog historical traits.
	t.Run("disabled finished Agent delivers real result", func(t *testing.T) {
		t.Parallel()
		harnesses(t, func(t *testing.T, newHarness harnessFactory) {
			h := newHarness(t,
				turn{calls: []schema.ToolCall{call("ag", "Agent", `{"description":"sub","prompt":"work"}`)}, stop: "tool_calls"},
				turn{text: "done", stop: "stop"})
			h.tool("Agent", safeAgent, deferring(tool.DeferDelegation))
			h.mustDrive(app.Parked)

			node := h.mem.Nodes()[1].ID
			agExec := domain.ExecOf("r1", domain.CallKey{Node: node, Ordinal: 0})
			agLease := startChildExec(t, h.mem.d, agExec)
			finishChildExec(t, h.mem.d, agExec, agLease, "finished output")

			h.removeTool("Agent")
			h.mustDrive(app.Ended)
			if got := h.results(); len(got) != 1 || got[0] != "finished output" {
				t.Fatalf("results = %v, want [finished output]", got)
			}
		})
	})
}

// TestBarrierDisabledRunningAgentDeliversRealResult verifies that when a
// foreground Agent child execution is STILL RUNNING (exists=true, Kind=="") and
// Agent is disabled before takeover, takeover marks the call dispatched so the
// parent parks and waits — NEVER writing TextToolDisabled — and delivers the
// real child output once the child finishes.
func TestBarrierDisabledRunningAgentDeliversRealResult(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{calls: []schema.ToolCall{call("ag", "Agent", `{"description":"sub","prompt":"work"}`)}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"})
		h.ports = func(p *app.Ports) {
			p.Settlements = app.Settlements{Inbox: h.mem.d.Stores.Inbox, Exec: h.mem.d.Exec}
		}
		h.tool("Agent", safeAgent, deferring(tool.DeferDelegation))
		h.mustDrive(app.Parked)

		node := h.mem.Nodes()[1].ID
		agKey := domain.CallKey{Node: node, Ordinal: 0}
		agExec := domain.ExecOf("r1", agKey)
		// Child execution row exists and is STILL RUNNING.
		agLease := startChildExec(t, h.mem.d, agExec)

		// Disable Agent, then wake parent while child is still running.
		h.removeTool("Agent")
		res := h.mustDrive(app.Parked)
		if !slices.Equal(res.Outcome.Waiting, []domain.CallKey{agKey}) {
			t.Fatalf("waiting = %+v, want [%v]", res.Outcome.Waiting, agKey)
		}
		if len(h.results()) != 0 {
			t.Fatalf("unexpected early tool result while child running: %v", h.results())
		}

		// Now child finishes; parent wakes with Agent still disabled and delivers real result.
		finishChildExec(t, h.mem.d, agExec, agLease, "real child answer")
		h.mustDrive(app.Ended)
		if got := h.results(); len(got) != 1 || got[0] != "real child answer" {
			t.Fatalf("results = %v, want [real child answer]", got)
		}
	})
}

// TestBarrierTakeoverStepDispatchSendNow verifies that StepDispatch in
// boundary.go opens sendNow before prepare and calls endBatch() outside a.mu
// without deadlocking, moving a serial batch to background on send-now.
func TestBarrierTakeoverStepDispatchSendNow(t *testing.T) {
	t.Parallel()
	harnessesBoth(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{text: "done", stop: "stop"})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		h.batches = app.NewBatches()
		h.batches.Start(ctx, h.mem.d.DB.Hints())

		firstStarted := make(chan struct{})
		sent := make(chan struct{})
		h.tool("Slow", serialExec, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			if inv.Call == "s1" {
				close(firstStarted)
			} else {
				<-sent
			}
			select {
			case <-inv.YieldNow:
			case <-time.After(10 * time.Second):
				return toolrt.Outcome{}, context.DeadlineExceeded
			}
			d := tool.Deferred{Kind: tool.DeferBackground, Exec: inv.Exec, Pos: inv.Pos, Handle: []byte("h")}
			o := callOut("bg:"+inv.Call, false)
			o.Deferred = &d
			return o, nil
		})
		// Seed an open assistant node so boundary takes StepDispatch directly.
		h.mem.Seed(msg.Node{
			ID:   "a1",
			Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r1"}},
			Msg: &schema.Message{
				Role: schema.Assistant,
				ToolCalls: []schema.ToolCall{
					call("s1", "Slow", `{}`),
					call("s2", "Slow", `{}`),
				},
			},
		})
		go func() {
			<-firstStarted
			sendNow(t, h, "rx1")
			close(sent)
		}()

		h.mustDrive(app.Ended)
		if got := h.results(); !slices.Equal(got, []string{"bg:s1", "bg:s2"}) {
			t.Fatalf("results = %v, want [bg:s1 bg:s2]", got)
		}
	})
}

// TestBarrierCrossVersionTakeover verifies both upgrade (old pre-adopted batch
// handed to new takeover) and compatible lazy-adopted takeover semantics.
func TestBarrierCrossVersionTakeover(t *testing.T) {
	t.Parallel()

	t.Run("old pre-adopted batch taken over by new conservatively interrupts exec", func(t *testing.T) {
		t.Parallel()
		h := newMemHarness(t, turn{text: "done", stop: "stop"})
		h.tool("Read", safeRead, reply("v1"))
		h.tool("Edit", serialWrite, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
			t.Error("already-adopted Edit must be interrupted, not retried")
			return callOut("edited", false), nil
		})
		h.tool("exec_command", serialExec, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
			t.Error("exec_command must not run after interrupted Edit")
			return callOut("ran", false), nil
		})
		// Seed committed Read + open Edit + open exec_command, with BOTH Edit and
		// exec_command pre-adopted as an older binary would have done in prepare.
		h.mem.Seed(msg.Node{
			ID:   "a1",
			Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r1"}},
			Msg: &schema.Message{
				Role: schema.Assistant,
				ToolCalls: []schema.ToolCall{
					call("r0", "Read", `{}`),
					call("e1", "Edit", `{}`),
					call("sh2", "exec_command", `{}`),
				},
			},
		})
		h.mem.Seed(msg.Node{
			ID:   "t0",
			Meta: msg.NodeMeta{Kind: wire.RoleTool, Origin: wire.Origin{Run: "r1"}},
			Msg:  schema.ToolMessage("v1", "r0", schema.WithToolName("Read")),
		})
		startToolExec(t, h.mem.d, domain.ExecOf("r1", domain.CallKey{Node: "a1", Ordinal: 1}), "Edit", "e1")
		startToolExec(t, h.mem.d, domain.ExecOf("r1", domain.CallKey{Node: "a1", Ordinal: 2}), "exec_command", "sh2")

		h.mustDrive(app.Ended)
		if h.execCount("Edit") != 0 || h.execCount("exec_command") != 0 {
			t.Fatalf("Edit=%d exec=%d, want 0 each", h.execCount("Edit"), h.execCount("exec_command"))
		}
		if e := execution(t, h.mem.d, domain.ExecOf("r1", domain.CallKey{Node: "a1", Ordinal: 2})); e == nil || !e.IsEnded() {
			t.Fatalf("pre-adopted exec_command row was not closed: %+v", e)
		}
	})

	t.Run("lazy-adopted batch runs Read -> Edit -> exec_command in strict order on compatible takeover", func(t *testing.T) {
		t.Parallel()
		h := newMemHarness(t, turn{text: "done", stop: "stop"})
		var mu sync.Mutex
		var order []string
		h.tool("Read", safeRead, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
			mu.Lock()
			order = append(order, "Read")
			mu.Unlock()
			return callOut("v1", false), nil
		})
		h.tool("Edit", serialWrite, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
			mu.Lock()
			order = append(order, "Edit")
			mu.Unlock()
			return callOut("edited", false), nil
		})
		h.tool("exec_command", serialExec, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
			mu.Lock()
			order = append(order, "exec_command")
			mu.Unlock()
			return callOut("ok", false), nil
		})
		// Only Read (segment 0) was adopted before crash; Edit and exec_command have no exec rows.
		h.mem.Seed(msg.Node{
			ID:   "a1",
			Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r1"}},
			Msg: &schema.Message{
				Role: schema.Assistant,
				ToolCalls: []schema.ToolCall{
					call("r0", "Read", `{}`),
					call("e1", "Edit", `{}`),
					call("sh2", "exec_command", `{}`),
				},
			},
		})
		startToolExec(t, h.mem.d, domain.ExecOf("r1", domain.CallKey{Node: "a1", Ordinal: 0}), "Read", "r0")

		h.mustDrive(app.Ended)
		if !slices.Equal(order, []string{"Read", "Edit", "exec_command"}) {
			t.Fatalf("order = %v, want [Read Edit exec_command]", order)
		}
	})
}

type countingSettlements struct {
	app.SettlementReader
	hasExecCalls *atomic.Int32
}

func (c countingSettlements) HasExec(ctx context.Context, exec kernel.ExecID) (bool, error) {
	c.hasExecCalls.Add(1)
	return c.SettlementReader.HasExec(ctx, exec)
}

func startToolExec(t *testing.T, d fx, id kernel.ExecID, name, callID string) {
	t.Helper()
	err := d.DB.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		u := d.Exec.Unit(tx)
		_, _, err := d.Exec.StartIn(ctx, u, execapp.StartCmd{
			ID: id, Kind: execdomain.KindTool, Parent: "rx1", Delivery: execdomain.Foreground,
			Owner: "o1", Branch: "b1", RootRun: "r1",
			Label: execdomain.Label{Tool: name, Call: callID},
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func startChildExec(t *testing.T, d fx, id kernel.ExecID) kernel.LeaseRef {
	t.Helper()
	var lease kernel.LeaseRef
	err := d.DB.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		u := d.Exec.Unit(tx)
		_, l, err := d.Exec.StartIn(ctx, u, execapp.StartCmd{
			ID: id, Kind: execdomain.KindTool, Parent: "rx1", Delivery: execdomain.Foreground,
			Owner: "o1", Branch: "b-child", RootRun: "r1",
			Label: execdomain.Label{Tool: "Agent", Call: string(id)},
		})
		if err != nil {
			return err
		}
		got := *l
		tx.OnCommit(func() { lease = got })
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return lease
}

// TestBarrierUpgradeTakeoverClosedDeniedEnvSwitch verifies upgrade takeover
// where an older binary already closed Environment(B) with a denied result
// while a subsequent world-dependent idempotent call (Write) is still open:
// - persisted inbox denial interrupts Write and closes its exec row (0 writes)
// - synchronous offline error (no inbox question) does NOT block Write
// - approved-then-failed switch does NOT block Write
func TestBarrierUpgradeTakeoverClosedDeniedEnvSwitch(t *testing.T) {
	t.Parallel()
	idemWrite := tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.No, Needs: tool.Needs{World: true}}

	seedApproval := func(t *testing.T, h *harness, key domain.CallKey, wireID, machine string, allow bool) {
		t.Helper()
		execID := domain.ExecOf("r1", key)
		d, err := inboxapp.ApprovalDeferred(execID, key.Pos(), machine)
		if err != nil {
			t.Fatal(err)
		}
		var qID inboxdomain.QuestionID
		h.mem.tx(func(ctx context.Context, tx store.Tx, l *actapp.Listing) error {
			w, _, err := h.mem.d.Stores.Questions().AskIn(ctx, l, time.Unix(1000, 0), inboxapp.AskRef{
				Owner: "o1", Branch: "b1", RootBranch: "b1", Run: "r1", RootRun: "r1",
				Exec: "rx1", ToolCallID: domain.CallID(key), WireCall: wireID,
			}, d)
			if err != nil {
				return err
			}
			id := w.Question.ID()
			tx.OnCommit(func() { qID = id })
			return nil
		})
		if _, err := h.mem.d.Stores.Questions().Answer(t.Context(), principal, qID, verdict(allow)); err != nil {
			t.Fatal(err)
		}
	}

	seedHalfClosed := func(t *testing.T, h *harness, toolName, args string) (domain.CallKey, domain.CallKey) {
		t.Helper()
		h.mem.Seed(msg.Node{
			ID:   "a1",
			Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r1"}},
			Msg: &schema.Message{
				Role: schema.Assistant,
				ToolCalls: []schema.ToolCall{
					call("env", toolName, args),
					call("w1", "Write", `{"file_path":"/x.txt","content":"v"}`),
				},
			},
		})
		h.mem.Seed(msg.Node{
			ID:   "t0",
			Meta: msg.NodeMeta{Kind: wire.RoleTool, Origin: wire.Origin{Run: "r1"}, IsError: true},
			Msg:  schema.ToolMessage("switch did not complete", "env", schema.WithToolName(toolName)),
		})
		envKey := domain.CallKey{Node: "a1", Ordinal: 0}
		wKey := domain.CallKey{Node: "a1", Ordinal: 1}
		startToolExec(t, h.mem.d, domain.ExecOf("r1", wKey), "Write", "w1")
		return envKey, wKey
	}

	for toolName, args := range map[string]string{"use_environment": `{"environment_id":"B"}`, toolsdomain.ToolEnvironment: `{"action":"switch","environment_id":"B"}`} {
		t.Run("committed denied "+toolName+" interrupts open idempotent Write", func(t *testing.T) {
			t.Parallel()
			harnesses(t, func(t *testing.T, newHarness harnessFactory) {
				h := withApprovals(newHarness(t, turn{text: "done", stop: "stop"})).harness
				h.tool(toolsdomain.ToolEnvironment, serialEnv, reply("never"))
				h.tool("Write", idemWrite, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
					t.Error("Write must not run on old focus after prior Environment denial")
					return callOut("wrote", false), nil
				})
				envKey, wKey := seedHalfClosed(t, h, toolName, args)
				seedApproval(t, h, envKey, "env", "B", false)

				h.mustDrive(app.Ended)
				if h.execCount("Write") != 0 {
					t.Fatalf("Write ran %d times, want 0", h.execCount("Write"))
				}
				if e := execution(t, h.mem.d, domain.ExecOf("r1", wKey)); e == nil || !e.IsEnded() {
					t.Fatalf("Write exec row was not closed: %+v", e)
				}
				var gotWrite string
				for _, n := range h.mem.Nodes() {
					if n.Msg.Role == schema.Tool && n.Msg.ToolCallID == "w1" {
						gotWrite = n.Msg.Content
					}
				}
				if gotWrite != domain.TextInterrupted {
					t.Fatalf("Write result = %q, want %q", gotWrite, domain.TextInterrupted)
				}
			})
		})
	}

	t.Run("committed synchronous offline Environment error does not block Write", func(t *testing.T) {
		t.Parallel()
		harnesses(t, func(t *testing.T, newHarness harnessFactory) {
			h := withApprovals(newHarness(t, turn{text: "done", stop: "stop"})).harness
			h.tool(toolsdomain.ToolEnvironment, serialEnv, reply("never"))
			h.tool("Write", idemWrite, reply("wrote-on-A"))
			seedHalfClosed(t, h, toolsdomain.ToolEnvironment, `{"action":"switch","environment_id":"B"}`)

			h.mustDrive(app.Ended)
			if h.execCount("Write") != 1 {
				t.Fatalf("Write ran %d times, want 1", h.execCount("Write"))
			}
		})
	})

	t.Run("committed approved-then-failed Environment does not block Write", func(t *testing.T) {
		t.Parallel()
		harnesses(t, func(t *testing.T, newHarness harnessFactory) {
			h := withApprovals(newHarness(t, turn{text: "done", stop: "stop"})).harness
			h.tool(toolsdomain.ToolEnvironment, serialEnv, reply("never"))
			h.tool("Write", idemWrite, reply("wrote-on-A"))
			envKey, _ := seedHalfClosed(t, h, toolsdomain.ToolEnvironment, `{"action":"switch","environment_id":"B"}`)
			seedApproval(t, h, envKey, "env", "B", true)

			h.mustDrive(app.Ended)
			if h.execCount("Write") != 1 {
				t.Fatalf("Write ran %d times, want 1", h.execCount("Write"))
			}
		})
	})
}

func finishChildExec(t *testing.T, d fx, id kernel.ExecID, lease kernel.LeaseRef, text string) {
	t.Helper()
	err := d.DB.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		u := d.Exec.Unit(tx)
		a, err := d.Exec.OpenAttemptIn(ctx, u, id, lease, 0, false, nil, "")
		if err != nil {
			return err
		}
		return d.Exec.EndIn(ctx, u, a, execdomain.Outcome{Status: execdomain.Completed}, execdomain.ResultRef{Inline: []byte(text)})
	})
	if err != nil {
		t.Fatal(err)
	}
}
