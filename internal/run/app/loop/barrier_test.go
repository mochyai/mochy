package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/app/apptest"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
	"github.com/mochyai/mochy/internal/tools/web"
)

var (
	safeRead    = tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes}
	safeWorld   = tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Needs: tool.Needs{World: true}}
	safeWeb     = tool.Traits{Idempotent: tool.Yes, Yieldable: tool.Yes, ConcurrentSafe: tool.Yes}
	serialWrite = tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No, Needs: tool.Needs{World: true}}
	serialExec  = tool.Traits{Idempotent: tool.Yes, Yieldable: tool.Yes, ConcurrentSafe: tool.No, Needs: tool.Needs{World: true}}
	serialQuery = tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.No}
	serialEnv   = tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No, Defers: tool.DeferQuestion}
	serialNote  = tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No}
	safeAgent   = tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Defers: tool.DeferDelegation}
	safeSendMsg = tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Defers: tool.DeferSessionMessage}
)

func latestFileVersion(files *tool.FileContext, path string) (string, bool) {
	if files == nil {
		return "", false
	}
	for i := len(files.States) - 1; i >= 0; i-- {
		if files.States[i].Path == path {
			return files.States[i].Version, !files.States[i].Invalid
		}
	}
	return "", false
}

// TestBarrierPureReadConcurrency verifies that consecutive ConcurrentSafe tools
// execute concurrently inside one segment.
func TestBarrierPureReadConcurrency(t *testing.T) {
	t.Parallel()
	h := newMemHarness(t,
		turn{calls: []llm.ToolCall{
			call("r0", "Read", `{"file_path":"/a.go"}`),
			call("r1", "Read", `{"file_path":"/b.go"}`),
			call("g2", "Grep", `{"pattern":"foo"}`),
		}, stop: "tool_calls"},
		turn{text: "done", stop: "stop"})

	var entered atomic.Int32
	allIn := make(chan struct{})
	enter := func() {
		if entered.Add(1) == 3 {
			close(allIn)
		}
		select {
		case <-allIn:
		case <-time.After(5 * time.Second):
			t.Error("concurrent-safe calls did not enter invokeTool together")
		}
	}
	h.tool("Read", safeRead, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		enter()
		return callOut("read:"+inv.Args, false), nil
	})
	h.tool("Grep", safeWorld, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
		enter()
		return callOut("grep:ok", false), nil
	})
	h.mustDrive(app.Ended)
	if entered.Load() != 3 {
		t.Fatalf("entered = %d, want 3", entered.Load())
	}
}

// TestBarrierSegmentsWitnessAndLaterLease verifies [Read0, Read1, Edit2, Read3,
// Read4]: concurrent segment 0 settles before Edit2 runs alone, Edit2 updates
// the file witness before concurrent segment 2 runs, and segment 2 calls each
// receive valid leases, emitters and YieldNow from lazy segment adoption.
func TestBarrierSegmentsWitnessAndLaterLease(t *testing.T) {
	t.Parallel()
	h := newMemHarness(t,
		turn{calls: []llm.ToolCall{
			call("r0", "Read", `{"file_path":"/f.go"}`),
			call("r1", "Read", `{"file_path":"/g.go"}`),
			call("e2", "Edit", `{"file_path":"/f.go"}`),
			call("r3", "Read", `{"file_path":"/f.go"}`),
			call("r4", "Read", `{"file_path":"/g.go"}`),
		}, stop: "tool_calls"},
		turn{text: "done", stop: "stop"})

	var (
		mu       sync.Mutex
		events   []string
		seg0In   atomic.Int32
		seg0Go   = make(chan struct{})
		seg2In   atomic.Int32
		seg2Go   = make(chan struct{})
		seg2Edit atomic.Bool
	)
	record := func(e string) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	}

	h.tool("Read", safeRead, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		switch inv.Call {
		case "r0", "r1":
			record("start:" + inv.Call)
			if seg0In.Add(1) == 2 {
				close(seg0Go)
			}
			<-seg0Go
			record("end:" + inv.Call)
			return callOut("v1", false), nil
		default:
			record("start:" + inv.Call)
			if seg2In.Add(1) == 2 {
				close(seg2Go)
			}
			<-seg2Go
			if !seg2Edit.Load() {
				t.Errorf("%s ran before Edit finished", inv.Call)
			}
			if inv.Lease == nil || inv.YieldNow == nil || inv.Emit == nil {
				t.Errorf("%s missing lease/yieldNow/emit after lazy segment adopt", inv.Call)
			}
			if inv.Call == "r3" {
				if v, ok := latestFileVersion(inv.Files, "/f.go"); !ok || v != "v2" {
					t.Errorf("r3 witness = %q, %v; want version v2 from Edit", v, ok)
				}
			}
			record("end:" + inv.Call)
			return callOut("after-edit", false), nil
		}
	})
	h.tool("Edit", serialWrite, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		if seg0In.Load() != 2 {
			t.Errorf("Edit started while seg0 count = %d", seg0In.Load())
		}
		record("start:e2")
		o := callOut("edited", false)
		o.File = &tool.FileState{Path: "/f.go", Version: "v2"}
		seg2Edit.Store(true)
		record("end:e2")
		return o, nil
	})

	h.mustDrive(app.Ended)
	mu.Lock()
	defer mu.Unlock()
	editStart := slices.Index(events, "start:e2")
	editEnd := slices.Index(events, "end:e2")
	for _, pre := range []string{"end:r0", "end:r1"} {
		if idx := slices.Index(events, pre); idx < 0 || idx > editStart {
			t.Fatalf("%s (%d) did not precede start:e2 (%d): %v", pre, idx, editStart, events)
		}
	}
	for _, post := range []string{"start:r3", "start:r4"} {
		if idx := slices.Index(events, post); idx < editEnd {
			t.Fatalf("%s (%d) did not follow end:e2 (%d): %v", post, idx, editEnd, events)
		}
	}
}

// TestBarrierChainedWritesAndQueryEnvironmentsSerial verifies strict call-order
// serialization for [Edit0, Edit1, exec2] and [Environment(all),
// Environment(id=other)].
func TestBarrierChainedWritesAndQueryEnvironmentsSerial(t *testing.T) {
	t.Parallel()
	t.Run("chained writes", func(t *testing.T) {
		t.Parallel()
		h := newMemHarness(t,
			turn{calls: []llm.ToolCall{
				call("e0", "Edit", `{"file_path":"/x.go"}`),
				call("e1", "Edit", `{"file_path":"/x.go"}`),
				call("sh2", "exec_command", `{"cmd":"go test"}`),
			}, stop: "tool_calls"},
			turn{text: "ok", stop: "stop"})

		var mu sync.Mutex
		var order []string
		h.tool("Edit", serialWrite, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			mu.Lock()
			order = append(order, "start:"+inv.Call)
			mu.Unlock()
			o := callOut("ok", false)
			if inv.Call == "e0" {
				o.File = &tool.FileState{Path: "/x.go", Version: "v1"}
			} else {
				if v, ok := latestFileVersion(inv.Files, "/x.go"); !ok || v != "v1" {
					t.Errorf("e1 did not see e0 witness: %q, %v", v, ok)
				}
				o.File = &tool.FileState{Path: "/x.go", Version: "v2"}
			}
			mu.Lock()
			order = append(order, "end:"+inv.Call)
			mu.Unlock()
			return o, nil
		})
		h.tool("exec_command", serialExec, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			mu.Lock()
			order = append(order, "start:"+inv.Call, "end:"+inv.Call)
			mu.Unlock()
			return callOut("pass", false), nil
		})
		h.mustDrive(app.Ended)
		want := []string{"start:e0", "end:e0", "start:e1", "end:e1", "start:sh2", "end:sh2"}
		if !slices.Equal(order, want) {
			t.Fatalf("order = %v, want %v", order, want)
		}
	})

	t.Run("Environment serializes cross-session grant", func(t *testing.T) {
		t.Parallel()
		h := newMemHarness(t,
			turn{calls: []llm.ToolCall{
				call("q0", "Environment", `{"action":"list","scope":"all"}`),
				call("q1", "Environment", `{"action":"list","environment_id":"other-sb"}`),
			}, stop: "tool_calls"},
			turn{text: "ok", stop: "stop"})

		var granted atomic.Bool
		h.tool("Environment", serialQuery, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			if inv.Call == "q0" {
				granted.Store(true)
				return callOut(`{"count":1}`, false), nil
			}
			if !granted.Load() {
				return callOut(`{"error":"access denied"}`, true), nil
			}
			return callOut(`{"count":1,"id":"other-sb"}`, false), nil
		})
		h.mustDrive(app.Ended)
		if res := h.results(); len(res) != 2 || !strings.Contains(res[1], "other-sb") {
			t.Fatalf("results = %v, want q1 to observe q0 grant", res)
		}
	})
}

type trackingWorld struct {
	id     string
	writes atomic.Int32
}

func (w *trackingWorld) Capabilities() execenv.Capabilities {
	return execenv.Capabilities{FS: true, Process: true}
}
func (w *trackingWorld) Ref() execenv.Ref                                 { return execenv.Ref{Provider: "mem", Handle: w.id} }
func (w *trackingWorld) FS() execenv.FS                                   { return trackingFS{w} }
func (w *trackingWorld) Process() execenv.Process                         { return nil }
func (w *trackingWorld) Browser(context.Context) (execenv.Browser, error) { return nil, nil }

type trackingFS struct{ w *trackingWorld }

func (f trackingFS) Resolve(_ context.Context, p string) (execenv.Target, error) {
	return execenv.Target{Path: p, DisplayPath: p}, nil
}
func (f trackingFS) Stat(context.Context, execenv.Target) (execenv.Info, error) {
	return execenv.Info{}, nil
}
func (f trackingFS) Read(context.Context, execenv.Target, int64, int64) ([]byte, execenv.Version, error) {
	return []byte("local-from-" + f.w.id), "v1", nil
}
func (f trackingFS) Write(context.Context, execenv.Target, []byte, execenv.Guard) (execenv.Version, error) {
	f.w.writes.Add(1)
	return "v2", nil
}
func (f trackingFS) Remove(context.Context, execenv.Target, execenv.Guard) error { return nil }
func (f trackingFS) ReadDir(context.Context, execenv.Target) ([]execenv.Info, error) {
	return nil, nil
}
func (f trackingFS) Walk(context.Context, execenv.Target, execenv.WalkSpec) (execenv.WalkResult, error) {
	return execenv.WalkResult{}, nil
}
func (f trackingFS) Extensions(context.Context) (execenv.FSExtensions, error) {
	return execenv.FSExtensions{}, nil
}

type staticResolver struct {
	w     execenv.World
	calls atomic.Int32
}

func (r *staticResolver) Do(context.Context, kernel.BranchID) (execenv.World, error) {
	r.calls.Add(1)
	return r.w, nil
}

// TestBarrierEnvSwitchAskAtomicPreCloseAndSpillGuard verifies A2:
//   - Environment(B) -> ActAsk atomically closes subsequent World-dependent
//     calls (Write, local Read) with TextEnvSwitchPending in one RecordResults
//     Tx without invoking them or writing to A;
//   - cloud Read("space:/...") still succeeds;
//   - WebFetch(>30KB) receives sc.World == nil so it spills as UnsavedNoWorld
//     without writing to A;
//   - note executes normally and the attempt parks;
//   - across crash/deny/second-crash recovery, WebFetch(>30KB) continues to
//     receive sc.World == nil via priorEnvSwitchDenied.
func TestBarrierEnvSwitchAskAtomicPreCloseAndSpillGuard(t *testing.T) {
	t.Parallel()
	t.Run("same batch atomic pre-close and spill guard", func(t *testing.T) {
		t.Parallel()
		worldA := &trackingWorld{id: "A"}
		h := newMemHarness(t,
			turn{calls: []llm.ToolCall{
				call("env", toolsdomain.ToolEnvironment, `{"action":"switch","environment_id":"B"}`),
				call("wr", "Write", `{"file_path":"/tmp/x.txt","content":"bad"}`),
				call("rd_local", toolsdomain.ToolRead, `{"file_path":"/src/a.go"}`),
				call("rd_cloud", toolsdomain.ToolRead, `{"file_path":"space:/notes.txt"}`),
				call("wf", "WebFetch", `{"url":"https://example.com"}`),
				call("nt", "note", `{"text":"remember"}`),
			}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"})
		h.ports = func(p *app.Ports) { p.Worlds = &staticResolver{w: worldA} }

		var wfWorldNil atomic.Bool
		h.tool(toolsdomain.ToolEnvironment, serialEnv, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			d, err := inboxapp.ApprovalDeferred(inv.Exec, inv.Pos, "B")
			return toolrt.Outcome{Deferred: &d}, err
		})
		h.tool("Write", serialWrite, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
			t.Error("Write should have been atomically pre-closed")
			return callOut("wrote", false), nil
		})
		h.tool(toolsdomain.ToolRead, safeRead, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			if toolsdomain.CallNeedsWorld(toolsdomain.ToolRead, inv.Args) {
				t.Errorf("local Read(%s) should have been atomically pre-closed", inv.Args)
			}
			return callOut("cloud-notes", false), nil
		})
		h.tool("WebFetch", safeWeb, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			wfWorldNil.Store(inv.World == nil)
			if inv.World == nil {
				return callOut(toolsdomain.UnsavedText("WebFetch", strings.Repeat("x", 35000), toolsdomain.UnsavedNoWorld), false), nil
			}
			return callOut("spilled-to-A", false), nil
		})
		h.tool("note", serialNote, reply("noted"))

		res := h.mustDrive(app.Parked)
		if len(res.Outcome.Waiting) != 1 || res.Outcome.Waiting[0].Ordinal != 0 {
			t.Fatalf("waiting = %+v, want only Environment(0)", res.Outcome.Waiting)
		}
		if h.execCount("Write") != 0 || h.execCount(toolsdomain.ToolRead) != 1 || !wfWorldNil.Load() {
			t.Fatalf("counts Write=%d Read=%d wfWorldNil=%v", h.execCount("Write"), h.execCount(toolsdomain.ToolRead), wfWorldNil.Load())
		}
		if worldA.writes.Load() != 0 {
			t.Fatalf("world A writes = %d, want 0", worldA.writes.Load())
		}
		byCall := map[string]string{}
		for _, n := range h.mem.Nodes() {
			if n.Msg.Role == llm.Tool {
				byCall[n.Msg.ToolCallID] = n.Msg.Content
			}
		}
		if byCall["wr"] != domain.TextEnvSwitchPending || byCall["rd_local"] != domain.TextEnvSwitchPending {
			t.Fatalf("pre-closed results = %q / %q", byCall["wr"], byCall["rd_local"])
		}
		if byCall["rd_cloud"] != "cloud-notes" || byCall["nt"] != "noted" || !strings.Contains(byCall["wf"], "Partial preview only") {
			t.Fatalf("non-world results = %+v", byCall)
		}

		// Recovery after denial keeps wr and rd_local closed with TextEnvSwitchPending.
		envKey := res.Outcome.Waiting[0]
		h.mem.Answer(domain.Settlement{Key: envKey, Kind: domain.SettleAnswer, Intent: domain.IntentApproval, Approved: false, Payload: "refused"})
		h.mustDrive(app.Ended)
		if h.execCount("Write") != 0 {
			t.Fatalf("Write ran on recovery: %d", h.execCount("Write"))
		}
	})

	t.Run("crash after deny keeps WebFetch World nil on second takeover", func(t *testing.T) {
		t.Parallel()
		worldA := &trackingWorld{id: "A"}
		h := newMemHarness(t,
			turn{calls: []llm.ToolCall{
				call("env", toolsdomain.ToolEnvironment, `{"action":"switch","environment_id":"B"}`),
				call("wf", "WebFetch", `{"url":"https://example.com"}`),
			}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"})
		h.ports = func(p *app.Ports) { p.Worlds = &staticResolver{w: worldA} }

		var wfRuns atomic.Int32
		var wfWorldNil []bool
		h.tool(toolsdomain.ToolEnvironment, serialEnv, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			d, err := inboxapp.ApprovalDeferred(inv.Exec, inv.Pos, "B")
			return toolrt.Outcome{Deferred: &d}, err
		})
		h.tool("WebFetch", safeWeb, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			n := wfRuns.Add(1)
			wfWorldNil = append(wfWorldNil, inv.World == nil)
			if n == 1 {
				// Simulate crash before WebFetch commits during first attempt.
				return toolrt.Outcome{}, app.ErrFenced
			}
			if n == 2 {
				// Simulate second crash after ActDenied committed, before WebFetch commits.
				return toolrt.Outcome{}, app.ErrFenced
			}
			return callOut("preview", false), nil
		})

		// Attempt 1: Environment asks, WebFetch crashes (LeaseLost).
		h.mustDrive(app.LeaseLost)
		envKey := domain.CallKey{Node: h.mem.Nodes()[1].ID, Ordinal: 0}
		// User denies B with an approval display card (as production Settlements sets).
		h.mem.Answer(domain.Settlement{
			Key:      envKey,
			Kind:     domain.SettleAnswer,
			Intent:   domain.IntentApproval,
			Approved: false,
			Payload:  "declined",
			Display:  json.RawMessage(`{"ask_user_question":{"status":"answered"}}`),
		})
		// Attempt 2: takeover writes ActDenied, then WebFetch crashes again (LeaseLost).
		h.mustDrive(app.LeaseLost)
		// Attempt 3: second takeover reads committed ActDenied from history; WebFetch
		// must STILL see inv.World == nil.
		h.mustDrive(app.Ended)

		if len(wfWorldNil) != 3 {
			t.Fatalf("wfWorldNil = %v, want 3 runs", wfWorldNil)
		}
		for i, isNil := range wfWorldNil {
			if !isNil {
				t.Fatalf("attempt %d: WebFetch saw non-nil World (history: %v)", i+1, wfWorldNil)
			}
		}
	})

	t.Run("single-Tx rollback commits neither inbox question nor pre-closed result", func(t *testing.T) {
		t.Parallel()
		harnessesBoth(t, func(t *testing.T, newHarness harnessFactory) {
			h := withApprovals(newHarness(t,
				turn{calls: []llm.ToolCall{
					call("env", toolsdomain.ToolEnvironment, `{"action":"switch","environment_id":"B"}`),
					call("wr", "Write", `{"file_path":"/tmp/x.txt","content":"bad"}`),
				}, stop: "tool_calls"},
				turn{text: "done", stop: "stop"}))
			h.tool(toolsdomain.ToolEnvironment, serialEnv, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
				d, err := inboxapp.ApprovalDeferred(inv.Exec, inv.Pos, "B")
				return toolrt.Outcome{Deferred: &d}, err
			})
			h.tool("Write", serialWrite, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
				t.Error("Write must not run before Environment settles")
				return callOut("wrote", false), nil
			})
			var writes atomic.Int32
			h.db = func(tx store.Transactor) store.Transactor {
				return committedCrash{Transactor: tx, count: &writes, at: 1, before: true, ran: func() bool {
					return h.execCount(toolsdomain.ToolEnvironment) > 0
				}}
			}
			h.mustDrive(app.LeaseLost)
			if len(h.cards()) != 0 {
				t.Fatalf("inbox cards committed despite rollback: %+v", h.cards())
			}
			if got := h.toolResults(); len(got) != 0 {
				t.Fatalf("tool results committed despite rollback: %+v", got)
			}
		})
	})

	t.Run("approve recovery keeps pre-closed Write closed", func(t *testing.T) {
		t.Parallel()
		harnesses(t, func(t *testing.T, newHarness harnessFactory) {
			h := withApprovals(newHarness(t,
				turn{calls: []llm.ToolCall{
					call("env", toolsdomain.ToolEnvironment, `{"action":"switch","environment_id":"B"}`),
					call("wr", "Write", `{"file_path":"/tmp/x.txt","content":"bad"}`),
				}, stop: "tool_calls"},
				turn{text: "done", stop: "stop"}))
			h.tool(toolsdomain.ToolEnvironment, serialEnv, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
				_, st, err := h.mem.d.Stores.Questions().CallApproval(ctx, inv.Run, inv.Pos)
				if err != nil {
					return toolrt.Outcome{}, err
				}
				if st.Status == "approved" {
					return callOut(`{"environment_id":"B"}`, false), nil
				}
				d, err := inboxapp.ApprovalDeferred(inv.Exec, inv.Pos, "B")
				return toolrt.Outcome{Deferred: &d}, err
			})
			h.tool("Write", serialWrite, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
				t.Error("pre-closed Write must not run even after approval")
				return callOut("wrote", false), nil
			})
			h.mustDrive(app.Parked)
			h.answer(true)
			h.mustDrive(app.Ended)
			if h.execCount("Write") != 0 {
				t.Fatalf("Write ran %d times, want 0", h.execCount("Write"))
			}
			res := h.toolResults()
			if !slices.Equal(res["wr"], []string{domain.TextEnvSwitchPending}) {
				t.Fatalf("Write results = %v, want [%q]", res["wr"], domain.TextEnvSwitchPending)
			}
			if !slices.Equal(res["env"], []string{`{"environment_id":"B"}`}) {
				t.Fatalf("env results = %v, want switched to B", res["env"])
			}
		})
	})

	t.Run("subsequent OK Environment resets spill guard for WebFetch", func(t *testing.T) {
		t.Parallel()
		worldA := &trackingWorld{id: "A"}
		h := newMemHarness(t,
			turn{calls: []llm.ToolCall{
				call("e1", toolsdomain.ToolEnvironment, `{"action":"switch","environment_id":"B"}`),
				call("e2", toolsdomain.ToolEnvironment, `{"action":"switch","environment_id":"C"}`),
				call("wf", "WebFetch", `{"url":"https://example.com"}`),
			}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"})
		h.ports = func(p *app.Ports) { p.Worlds = &staticResolver{w: worldA} }
		h.tool(toolsdomain.ToolEnvironment, serialEnv, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			if strings.Contains(inv.Args, `"B"`) {
				return callOut("B offline", true), nil
			}
			return callOut(`{"environment_id":"C"}`, false), nil
		})
		var wfWorldNil atomic.Bool
		h.tool("WebFetch", safeWeb, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			wfWorldNil.Store(inv.World == nil)
			return callOut("fetched", false), nil
		})
		h.mustDrive(app.Ended)
		if wfWorldNil.Load() {
			t.Fatal("WebFetch got nil World after subsequent Environment(C) succeeded")
		}
	})

	t.Run("real tools Catalog Read cloud and WebFetch shape spillover", func(t *testing.T) {
		t.Parallel()
		worldA := &trackingWorld{id: "A"}
		h := newMemHarness(t,
			turn{calls: []llm.ToolCall{
				call("env", toolsdomain.ToolEnvironment, `{"action":"switch","environment_id":"B"}`),
				call("wr", "Write", `{"file_path":"/tmp/x.txt","content":"bad"}`),
				call("rd_local", toolsdomain.ToolRead, `{"file_path":"/src/a.go"}`),
				call("rd_cloud", toolsdomain.ToolRead, `{"file_path":"space:/notes.txt"}`),
				call("wf", "WebFetch", `{"url":"https://example.com"}`),
			}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"})
		var all []toolrt.Tool
		all = append(all, toolsapp.GeneralTools(toolsapp.GeneralDeps{
			CloudSpace: stubSpace{"notes.txt": "hello from cloud"},
			Clock:      h.clock,
		})...)
		all = append(all, apptest.WebTools(nil, stubWebFetcher{body: strings.Repeat("a", 35000)})...)
		all = append(all, stubAskEnvTool{})
		cat, err := toolsapp.RegisterTools(t.Context(), toolsapp.Deps{Clock: h.clock}, all)
		if err != nil {
			t.Fatal(err)
		}
		ports := app.Ports{
			History: h.mem.d.Stores.Conversation, Inputs: h.mem.d.Stores.Inbox,
			Settlements: h.mem, Tools: cat, Worlds: &staticResolver{w: worldA},
			Execs: execapp.NewToolExecs(h.mem.d.Exec), Models: h, Attachments: h.mem, DB: h.mem.d.DB,
		}
		var nextID atomic.Int32
		drv := app.NewDriver(ports, h.stores(), cat.Execute, app.Options{
			NewNodeID: func() kernel.NodeID { return kernel.NodeID("n" + strings.Repeat("c", int(nextID.Add(1)))) },
			Clock:     h.clock,
			Registry:  h.mem.d.Registry,
		})
		h.mem.useRun("rx1", "r1", "r1")
		spec := app.AttemptSpec{
			Run: "r1", Exec: "rx1", Owner: "o1", Tree: "t1", Branch: "b1",
			RootRun: "r1", RootBranch: "b1", Lease: h.mem.TakeLease(),
			Config: app.AttemptConfig{Selection: tool.Selection{
				Mode:   "agent",
				Groups: []string{toolsapp.GroupFS, toolsapp.GroupShell, toolsapp.GroupWeb},
			}},
		}
		res, err := drv.Drive(t.Context(), app.DriveInput{Spec: spec})
		if err != nil || res.Kind != app.Parked {
			t.Fatalf("Drive = %+v, %v; want parked", res, err)
		}
		if len(res.Outcome.Waiting) != 1 || res.Outcome.Waiting[0].Ordinal != 0 {
			t.Fatalf("waiting = %+v, want only Environment(0)", res.Outcome.Waiting)
		}
		if worldA.writes.Load() != 0 {
			t.Fatalf("world A writes = %d, want 0 (no Write, no spillover to A)", worldA.writes.Load())
		}
		byCall := map[string]string{}
		for _, n := range h.mem.Nodes() {
			if n.Msg.Role == llm.Tool {
				byCall[n.Msg.ToolCallID] = n.Msg.Content
			}
		}
		if byCall["wr"] != domain.TextEnvSwitchPending || byCall["rd_local"] != domain.TextEnvSwitchPending {
			t.Fatalf("pre-closed results = %q / %q", byCall["wr"], byCall["rd_local"])
		}
		if !strings.Contains(byCall["rd_cloud"], "hello from cloud") {
			t.Fatalf("cloud Read result = %q, want cloud notes content", byCall["rd_cloud"])
		}
		if !strings.Contains(byCall["wf"], "Partial preview only") {
			t.Fatalf("WebFetch result = %q, want UnsavedNoWorld preview from real shape()", byCall["wf"])
		}
	})
}

// TestBarrierSyncEnvSwitchErrorPreservesWorldForLocalRead is the anti-regression
// test for synchronous Environment failures (e.g. offline machine): a
// synchronous error without an approval card must NOT zero out sc.World for a
// subsequent local Read on focus A.
func TestBarrierSyncEnvSwitchErrorPreservesWorldForLocalRead(t *testing.T) {
	t.Parallel()
	worldA := &trackingWorld{id: "A"}
	h := newMemHarness(t,
		turn{calls: []llm.ToolCall{
			call("env", toolsdomain.ToolEnvironment, `{"action":"switch","environment_id":"offline_B"}`),
			call("rd", toolsdomain.ToolRead, `{"file_path":"/src/a.go"}`),
		}, stop: "tool_calls"},
		turn{text: "done", stop: "stop"})
	h.ports = func(p *app.Ports) { p.Worlds = &staticResolver{w: worldA} }

	h.tool(toolsdomain.ToolEnvironment, serialEnv, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
		return callOut(`{"error":"user machine offline_B is offline"}`, true), nil
	})
	h.tool(toolsdomain.ToolRead, safeRead, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		if inv.World == nil {
			return callOut("missing world", true), nil
		}
		tg, err := inv.World.FS().Resolve(ctx, "/src/a.go")
		if err != nil {
			return callOut(err.Error(), true), nil
		}
		data, _, err := inv.World.FS().Read(ctx, tg, 0, 100)
		if err != nil {
			return callOut(err.Error(), true), nil
		}
		return callOut(string(data), false), nil
	})

	h.mustDrive(app.Ended)
	res := h.results()
	if len(res) != 2 || res[1] != "local-from-A" {
		t.Fatalf("results = %v; want local Read to succeed on A", res)
	}
}

// monitorTraits mirror the Monitor tool's: it needs no world by its traits,
// so only a call carrying a command depends on the environment focus.
var monitorTraits = tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes,
	Group: toolsapp.GroupShell, NoSpill: true}

const (
	monitorWithCommand = `{"description":"CI","prompt":"fix it","interval_ms":60000,"command":"true"}`
	monitorNoCommand   = `{"description":"Reminder","prompt":"check","interval_ms":600000}`
)

// A Environment that fails synchronously leaves the focus where it was,
// so a Monitor with a command in the same round runs on the current focus.
func TestBarrierMonitorAfterFailedEnvSwitchUsesCurrentFocus(t *testing.T) {
	t.Parallel()
	worldA := &trackingWorld{id: "A"}
	h := newMemHarness(t,
		turn{calls: []llm.ToolCall{
			call("env", toolsdomain.ToolEnvironment, `{"action":"switch","environment_id":"offline_B"}`),
			call("mon", toolsdomain.ToolMonitor, monitorWithCommand),
		}, stop: "tool_calls"},
		turn{text: "done", stop: "stop"})
	h.ports = func(p *app.Ports) { p.Worlds = &staticResolver{w: worldA} }
	h.tool(toolsdomain.ToolEnvironment, serialEnv, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
		return callOut(`{"error":"user machine offline_B is offline"}`, true), nil
	})
	h.tool(toolsdomain.ToolMonitor, monitorTraits, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		if inv.World == nil {
			return callOut("no world", true), nil
		}
		return callOut("created on "+inv.World.Ref().Handle, false), nil
	})

	h.mustDrive(app.Ended)
	if res := h.results(); len(res) != 2 || res[1] != "created on A" {
		t.Fatalf("results = %v; want the Monitor created on focus A", res)
	}
}

// A Environment that asks closes a Monitor with a command in the same
// round without running it, approved or denied, while a Monitor without a
// command, which runs nowhere, is created as usual.
func TestBarrierEnvSwitchAskClosesMonitorWithCommand(t *testing.T) {
	t.Parallel()
	worldA := &trackingWorld{id: "A"}
	h := newMemHarness(t,
		turn{calls: []llm.ToolCall{
			call("env", toolsdomain.ToolEnvironment, `{"action":"switch","environment_id":"B"}`),
			call("mon_cmd", toolsdomain.ToolMonitor, monitorWithCommand),
			call("mon_plain", toolsdomain.ToolMonitor, monitorNoCommand),
		}, stop: "tool_calls"},
		turn{text: "done", stop: "stop"})
	h.ports = func(p *app.Ports) { p.Worlds = &staticResolver{w: worldA} }
	h.tool(toolsdomain.ToolEnvironment, serialEnv, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		d, err := inboxapp.ApprovalDeferred(inv.Exec, inv.Pos, "B")
		return toolrt.Outcome{Deferred: &d}, err
	})
	var withCommand atomic.Int32
	h.tool(toolsdomain.ToolMonitor, monitorTraits, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		if toolsdomain.CallNeedsWorld(toolsdomain.ToolMonitor, inv.Args) {
			withCommand.Add(1)
			return callOut("created with command", false), nil
		}
		return callOut("created", false), nil
	})

	res := h.mustDrive(app.Parked)
	if len(res.Outcome.Waiting) != 1 || res.Outcome.Waiting[0].Ordinal != 0 {
		t.Fatalf("waiting = %+v, want only Environment(0)", res.Outcome.Waiting)
	}
	byCall := map[string]string{}
	for _, n := range h.mem.Nodes() {
		if n.Msg.Role == llm.Tool {
			byCall[n.Msg.ToolCallID] = n.Msg.Content
		}
	}
	if byCall["mon_cmd"] != domain.TextEnvSwitchPending || byCall["mon_plain"] != "created" {
		t.Fatalf("results = %+v, want mon_cmd closed as env switch pending and mon_plain created", byCall)
	}

	h.mem.Answer(domain.Settlement{Key: res.Outcome.Waiting[0], Kind: domain.SettleAnswer,
		Intent: domain.IntentApproval, Approved: false, Payload: "refused"})
	h.mustDrive(app.Ended)
	if n := withCommand.Load(); n != 0 {
		t.Fatalf("Monitor with a command ran %d times, want 0", n)
	}
	if n := h.execCount(toolsdomain.ToolMonitor); n != 1 {
		t.Fatalf("Monitor ran %d times, want 1 (only the one without a command)", n)
	}
}

// TestBarrierParallelDelegationsDeterministicOrder verifies that parallel
// SendMessage calls execute concurrently yet o.Delegations is sorted strictly
// in call order (Pos.Round, Pos.Index) even when they finish in reverse order.
func TestBarrierParallelDelegationsDeterministicOrder(t *testing.T) {
	t.Parallel()
	h := newMemHarness(t,
		turn{calls: []llm.ToolCall{
			call("m0", "SendMessage", `{"to":"b2","message":"first"}`),
			call("m1", "SendMessage", `{"to":"b2","message":"second"}`),
			call("m2", "SendMessage", `{"to":"b2","message":"third"}`),
		}, stop: "tool_calls"},
		turn{text: "done", stop: "stop"})

	var entered atomic.Int32
	allIn := make(chan struct{})
	done2, done1 := make(chan struct{}), make(chan struct{})
	h.tool("SendMessage", safeSendMsg, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		if entered.Add(1) == 3 {
			close(allIn)
		}
		<-allIn
		// Finish in reverse order: 2 -> 1 -> 0.
		switch inv.Pos.Index {
		case 1:
			<-done2
		case 0:
			<-done1
		}
		d := tool.Deferred{Kind: tool.DeferSessionMessage, Exec: inv.Exec, Pos: inv.Pos, Intent: []byte(inv.Args)}
		if inv.Pos.Index == 2 {
			close(done2)
		} else if inv.Pos.Index == 1 {
			close(done1)
		}
		return toolrt.Outcome{Deferred: &d}, nil
	})

	res := h.mustDrive(app.Parked)
	if len(res.Outcome.Delegations) != 3 {
		t.Fatalf("delegations = %d, want 3", len(res.Outcome.Delegations))
	}
	for i, d := range res.Outcome.Delegations {
		if d.Pos.Index != i {
			t.Fatalf("delegation[%d].Pos.Index = %d, want %d", i, d.Pos.Index, i)
		}
	}
}

// TestBarrierEdgeCasesCancelErrorPanicDeclared covers:
//   - text-only replies and all-undeclared batches (len(segs) == 0);
//   - undeclared call sandwiched between declared tools (no deadlock);
//   - segment-0 pre-cancel and upstream error blocking downstream via batchErr;
//   - o.Release panic recovery and final(err) guard;
//   - panic in !active path (newNode panic) without mu self-deadlock.
func TestBarrierEdgeCasesCancelErrorPanicDeclared(t *testing.T) {
	t.Parallel()

	t.Run("all undeclared calls handled without panic", func(t *testing.T) {
		t.Parallel()
		h := newMemHarness(t,
			turn{calls: []llm.ToolCall{call("u0", "UnknownTool", `{}`)}, stop: "tool_calls"},
			turn{text: "recovered", stop: "stop"})
		h.tool("Read", safeRead, reply("ok"))
		h.mustDrive(app.Ended)
		if res := h.results(); len(res) != 1 || res[0] != app.TextUnknownTool {
			t.Fatalf("results = %v, want [%q]", res, app.TextUnknownTool)
		}
	})

	t.Run("undeclared tool between declared tools does not deadlock", func(t *testing.T) {
		t.Parallel()
		h := newMemHarness(t,
			turn{calls: []llm.ToolCall{
				call("e0", "Edit", `{}`),
				call("u1", "Ghost", `{}`),
				call("e2", "Edit", `{}`),
			}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"})
		h.tool("Edit", serialWrite, reply("edited"))
		h.mustDrive(app.Ended)
		if h.execCount("Edit") != 2 {
			t.Fatalf("Edit runs = %d, want 2", h.execCount("Edit"))
		}
		if !slices.Contains(h.results(), app.TextUnknownTool) {
			t.Fatalf("results = %v, want TextUnknownTool for Ghost", h.results())
		}
	})

	t.Run("upstream error blocks downstream via batchErr", func(t *testing.T) {
		t.Parallel()
		h := newMemHarness(t,
			turn{calls: []llm.ToolCall{
				call("e0", "Edit", `{}`),
				call("r1", "Read", `{}`),
			}, stop: "tool_calls"})
		boom := errors.New("infra boom")
		h.tool("Edit", serialWrite, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			return toolrt.Outcome{}, boom
		})
		h.tool("Read", safeRead, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			t.Error("downstream Read ran after upstream infra error")
			return callOut("ok", false), nil
		})
		if _, err := h.drive(t.Context(), false); !errors.Is(err, boom) {
			t.Fatalf("err = %v, want %v", err, boom)
		}
		if h.execCount("Read") != 0 {
			t.Fatalf("Read ran %d times", h.execCount("Read"))
		}
	})

	t.Run("release panic isolated and final guard respected", func(t *testing.T) {
		t.Parallel()
		h := newMemHarness(t,
			turn{calls: []llm.ToolCall{
				call("e0", "Edit", `{}`),
				call("r1", "Read", `{}`),
			}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"})
		h.tool("Edit", serialWrite, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			o := callOut("edited", false)
			o.Release = func(context.Context) { panic("release exploded") }
			return o, nil
		})
		h.tool("Read", safeRead, reply("read-ok"))
		h.mustDrive(app.Ended)
		if got := h.results(); !slices.Equal(got, []string{"edited", "read-ok"}) {
			t.Fatalf("results = %v, want [edited read-ok]", got)
		}

		// final(err) == false (ErrFenced on settle) must NOT call o.Release.
		h2 := newMemHarness(t, turn{calls: []llm.ToolCall{call("e0", "Edit", `{}`)}, stop: "tool_calls"})
		var released atomic.Bool
		var writes atomic.Int32
		h2.tool("Edit", serialWrite, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			o := callOut("edited", false)
			o.Release = func(context.Context) { released.Store(true) }
			return o, nil
		})
		// Commit count 1 after Edit ran rolls back RecordResults with ErrLeaseLost -> LeaseLost.
		h2.db = func(tx store.Transactor) store.Transactor {
			return committedCrash{Transactor: tx, count: &writes, at: 1, before: true, ran: func() bool { return h2.execCount("Edit") > 0 }}
		}
		h2.mustDrive(app.LeaseLost)
		if released.Load() {
			t.Fatal("o.Release called when final(err) was false")
		}
	})

	t.Run("segment-0 pre-cancel blocks dispatch before starting tool", func(t *testing.T) {
		t.Parallel()
		h := newMemHarness(t, turn{text: "done", stop: "stop"})
		h.tool("Read", safeRead, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			t.Error("Read must not start when ctx is canceled before segment-0 waitGate")
			return callOut("ok", false), nil
		})
		wantCause := errors.New("pre-canceled batch")
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		// Cancel ctx right as prepare resolves the world, before runAll enters segment-0 waitGate.
		h.ports = func(p *app.Ports) {
			p.Worlds = cancelingResolver{onDo: func() { cancel(wantCause) }}
		}
		h.mem.Seed(msg.Node{
			ID:   "a1",
			Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r1"}},
			Msg:  &llm.Message{Role: llm.Assistant, ToolCalls: []llm.ToolCall{call("r0", "Read", `{}`)}},
		})
		if _, err := h.drive(ctx, false); !errors.Is(err, wantCause) {
			t.Fatalf("Drive err = %v, want %v", err, wantCause)
		}
		if h.execCount("Read") != 0 {
			t.Fatalf("Read ran %d times, want 0", h.execCount("Read"))
		}
	})

	t.Run("cancel concurrent with barrier release prevents downstream start", func(t *testing.T) {
		t.Parallel()
		h := newMemHarness(t,
			turn{calls: []llm.ToolCall{
				call("e0", "Edit", `{}`),
				call("r1", "Read", `{}`),
			}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"})
		wantCause := errors.New("canceled on boundary")
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		h.tool("Edit", serialWrite, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			cancel(wantCause)
			return callOut("edited", false), nil
		})
		h.tool("Read", safeRead, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			t.Error("downstream Read must not start when ctx canceled concurrently with barrier release")
			return callOut("ok", false), nil
		})
		if _, err := h.drive(ctx, false); !errors.Is(err, wantCause) {
			t.Fatalf("Drive err = %v, want %v", err, wantCause)
		}
		if h.execCount("Read") != 0 {
			t.Fatalf("Read ran %d times, want 0", h.execCount("Read"))
		}
	})

	t.Run("inactive panic does not deadlock mu and propagates batchErr", func(t *testing.T) {
		t.Parallel()
		h := newMemHarness(t, turn{text: "done", stop: "stop"})
		h.tool("Edit", serialWrite, reply("edited"))
		// Seed an open assistant turn calling an inactive tool ("Ghost") followed
		// by Edit so takeover dispatches them via StepDispatch.
		h.mem.Seed(msg.Node{
			ID:   "a1",
			Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r1"}},
			Msg: &llm.Message{
				Role: llm.Assistant,
				ToolCalls: []llm.ToolCall{
					call("u0", "Ghost", `{}`),
					call("e1", "Edit", `{}`),
				},
			},
		})
		// Build a Driver whose NewNodeID panics when runInactive builds Ghost's result node.
		ports := app.Ports{
			History: h.mem.d.Stores.Conversation, Inputs: h.mem.d.Stores.Inbox,
			Settlements: h.mem, Tools: h, Worlds: h,
			Execs: nil, Models: h, Attachments: h.mem, DB: h.mem.d.DB,
		}
		drv := app.NewDriver(ports, h.stores(), h.exec, app.Options{
			NewNodeID: func() kernel.NodeID { panic("newNode boom") },
			Clock:     h.clock,
			Registry:  h.mem.d.Registry,
		})
		spec := app.AttemptSpec{Run: "r1", Exec: "rx1", Owner: "o1", Tree: "t1", Branch: "b1", RootRun: "r1", RootBranch: "b1", Lease: h.mem.TakeLease()}
		_, err := drv.Drive(t.Context(), app.DriveInput{Spec: spec})
		if err == nil || !strings.Contains(err.Error(), "runCall panic: newNode boom") {
			t.Fatalf("Drive err = %v, want runCall panic: newNode boom", err)
		}
		if h.execCount("Edit") != 0 {
			t.Fatalf("Edit ran %d times after inactive panic", h.execCount("Edit"))
		}
	})
}

// stubSpace is a read-only space of files by path.
type stubSpace map[string]string

func (stubSpace) SpaceID(context.Context, kernel.OwnerID) (string, error) { return "space-1", nil }

func (stubSpace) Browse(context.Context, kernel.OwnerID, filesdomain.Path, string) (filesdomain.Browsed, error) {
	return filesdomain.Browsed{}, nil
}

func (stubSpace) Walk(context.Context, kernel.OwnerID, filesdomain.Path, func(filesdomain.EntryView) error) error {
	return nil
}

func (s stubSpace) Stat(_ context.Context, _ kernel.OwnerID, p filesdomain.Path) (filesdomain.EntryView, error) {
	body, ok := s[p.String()]
	if !ok {
		return filesdomain.EntryView{}, filesdomain.ErrNotFound
	}
	return filesdomain.EntryView{Path: p, Size: int64(len(body)), MediaType: "text/plain", Token: "t1"}, nil
}

func (s stubSpace) Read(ctx context.Context, o kernel.OwnerID, p filesdomain.Path, _, _ int64) (filesdomain.EntryView, io.ReadCloser, error) {
	v, err := s.Stat(ctx, o, p)
	if err != nil {
		return v, nil, err
	}
	return v, io.NopCloser(strings.NewReader(s[p.String()])), nil
}

func (stubSpace) URL(context.Context, kernel.OwnerID, filesdomain.Path) (filesapp.Signed, filesdomain.EntryView, error) {
	return filesapp.Signed{}, filesdomain.EntryView{}, errors.New("read-only space")
}

func (stubSpace) Put(context.Context, kernel.OwnerID, filesdomain.Path, []byte, string,
	func(context.Context, store.Tx) error) (filesdomain.EntryView, error) {
	return filesdomain.EntryView{}, errors.New("read-only space")
}

func (stubSpace) PutExpected(context.Context, kernel.OwnerID, filesdomain.Path, []byte, string, filesdomain.EntryToken,
	func(context.Context, store.Tx) error) (filesdomain.EntryView, error) {
	return filesdomain.EntryView{}, errors.New("read-only space")
}

func (stubSpace) CopyEntry(context.Context, kernel.OwnerID, filesdomain.Path, filesdomain.Path,
	func(context.Context, store.Tx) error) (filesdomain.EntryView, error) {
	return filesdomain.EntryView{}, errors.New("read-only space")
}

func (stubSpace) CopyAttachment(context.Context, kernel.OwnerID, string, filesdomain.Path,
	func(context.Context, store.Tx) error) (filesdomain.EntryView, error) {
	return filesdomain.EntryView{}, errors.New("read-only space")
}

func (stubSpace) DeleteEntryWithImpact(context.Context, kernel.OwnerID, filesdomain.Path, filesdomain.EntryToken, bool, string,
	func(context.Context, store.Tx) error) error {
	return errors.New("read-only space")
}

func (stubSpace) DeleteTreeWithImpact(context.Context, kernel.OwnerID, filesdomain.Path, bool, string,
	func(context.Context, store.Tx) error) (int, error) {
	return 0, errors.New("read-only space")
}

type stubWebFetcher struct{ body string }

func (f stubWebFetcher) Fetch(_ context.Context, r web.FetchRequest) (web.FetchResponse, error) {
	return web.FetchResponse{
		FinalURL:    r.URL,
		Status:      200,
		ContentType: "text/plain",
		Body:        []byte(f.body),
	}, nil
}

type stubAskEnvTool struct{}

func (stubAskEnvTool) Info(context.Context) (*llm.ToolInfo, error) {
	return &llm.ToolInfo{Name: toolsdomain.ToolEnvironment, Desc: "switch environment"}, nil
}

func (stubAskEnvTool) Traits() tool.Traits {
	return tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No, Defers: tool.DeferQuestion, Group: toolsapp.GroupShell}
}

func (stubAskEnvTool) Intent(_ context.Context, sc toolrt.Scope, _ string) (tool.Deferred, error) {
	return inboxapp.ApprovalDeferred(sc.Exec, sc.Pos, "B")
}

type cancelingResolver struct{ onDo func() }

func (r cancelingResolver) Do(context.Context, kernel.BranchID) (execenv.World, error) {
	r.onDo()
	return &trackingWorld{id: "A"}, nil
}

func (stubSpace) MoveEntryWithOptions(context.Context, kernel.OwnerID, filesdomain.Path, filesdomain.Path, filesapp.MoveOptions, func(context.Context, store.Tx) error) (filesdomain.EntryView, error) {
	return filesdomain.EntryView{}, errors.New("space does not support moves")
}

func (stubSpace) MoveTree(context.Context, kernel.OwnerID, filesdomain.Path, filesdomain.Path, func(context.Context, store.Tx) error) (int, error) {
	return 0, errors.New("space does not support moves")
}
