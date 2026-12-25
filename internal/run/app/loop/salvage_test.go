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

	"github.com/cloudwego/eino/schema"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/toolrt"
)

type memRouteRepo struct {
	mu     sync.Mutex
	routes map[kernel.BranchID]modeldomain.RouteState
}

func newMemRouteRepo() *memRouteRepo {
	return &memRouteRepo{routes: map[kernel.BranchID]modeldomain.RouteState{}}
}

func (r *memRouteRepo) Route(_ context.Context, _ kernel.OwnerID, b kernel.BranchID) (*modeldomain.RouteState, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.routes[b]
	if !ok {
		return nil, false, nil
	}
	cp := s
	cp.Failed = slices.Clone(s.Failed)
	return &cp, false, nil
}

func (r *memRouteRepo) RouteIn(ctx context.Context, _ store.Tx, owner kernel.OwnerID, b kernel.BranchID) (*modeldomain.RouteState, bool, error) {
	return r.Route(ctx, owner, b)
}

func (r *memRouteRepo) SaveRoute(_ context.Context, _ kernel.OwnerID, b kernel.BranchID, s modeldomain.RouteState, _ *kernel.LeaseRef) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := s
	cp.Failed = slices.Clone(s.Failed)
	r.routes[b] = cp
	return nil
}

func (r *memRouteRepo) SaveRouteIn(ctx context.Context, tx store.Tx, owner kernel.OwnerID, b kernel.BranchID, s modeldomain.RouteState) error {
	if tx != nil {
		cp := s
		cp.Failed = slices.Clone(s.Failed)
		tx.OnCommit(func() {
			r.mu.Lock()
			r.routes[b] = cp
			r.mu.Unlock()
		})
		return nil
	}
	return r.SaveRoute(ctx, owner, b, s, nil)
}

func (r *memRouteRepo) ForgetBranchesIn(_ context.Context, tx store.Tx, bs []kernel.BranchID) error {
	tx.OnCommit(func() {
		r.mu.Lock()
		for _, b := range bs {
			delete(r.routes, b)
		}
		r.mu.Unlock()
	})
	return nil
}

func (r *memRouteRepo) MarkFailed(context.Context, kernel.OwnerID, string, time.Time) error {
	return nil
}
func (r *memRouteRepo) MarkServed(context.Context, kernel.OwnerID, string, time.Time) error {
	return nil
}
func (r *memRouteRepo) PublishSwitch(context.Context, modelapp.SwitchHint) error { return nil }
func (r *memRouteRepo) Switches(context.Context) <-chan modelapp.SwitchHint      { return nil }

func newTestModelRouter(repo *memRouteRepo) *modelapp.Router {
	return modelapp.NewRouter(nil, repo, nil, nil, nil, nil, modelapp.UsageLog{}, false)
}

func remnantEventOf(t *testing.T, h *harness) *runevent.RoundRemnant {
	t.Helper()
	for _, c := range h.mem.Chunks() {
		if c.Event.Type == runevent.Custom && c.Event.Name == runevent.RoundRemnantName {
			var rr runevent.RoundRemnant
			if err := json.Unmarshal(c.Event.Value, &rr); err != nil {
				t.Fatalf("unmarshal round_remnant: %v", err)
			}
			return &rr
		}
	}
	return nil
}

func TestSalvageInterruptedRetrySwitchAndDeferredStop(t *testing.T) {
	t.Parallel()

	t.Run("interrupted Retry commits [M2, M1] atomically with NextRoute, runs Keep, and continues", func(t *testing.T) {
		t.Parallel()
		harnessesBoth(t, func(t *testing.T, newHarness harnessFactory) {
			repo := newMemRouteRepo()
			sal := &modelapp.Salvage{
				Split: &modelapp.StreamSplit{
					Keep: schema.AssistantMessage("prefix", []schema.ToolCall{
						{Index: ptr(0), ID: "c0", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: `{"p":"a"}`}},
					}),
					Remnant: schema.AssistantMessage("", []schema.ToolCall{
						{Index: ptr(1), ID: "c1", Type: "function", Function: schema.FunctionCall{Name: "Write", Arguments: `{"p":`}},
					}),
				},
				NextRoute: &modeldomain.RouteState{
					Run:     "r1",
					Channel: modeldomain.ChannelRef{ID: "ch-a", Name: "Channel A"},
					Calls:   1,
				},
			}
			h := newHarness(t,
				turn{
					raw:       []*schema.Message{schema.AssistantMessage("prefix", nil), callChunk(0, "c0", "Read", `{"p":"a"}`), callChunk(1, "c1", "Write", `{"p":`)},
					streamErr: modelFailure{kind: runevent.FailureUnavailable},
					salvage:   sal,
				},
				turn{text: "all done", stop: "stop"})
			h.models = newTestModelRouter(repo)
			h.tool("Read", safeRead, reply("file-a"))
			h.tool("Write", serialWrite, reply("written"))

			res := h.mustDrive(app.Ended)
			if res.Outcome.Kind != domain.OutcomeDone {
				t.Fatalf("outcome = %+v, want done", res.Outcome)
			}
			if h.execCount("Read") != 1 || h.execCount("Write") != 0 {
				t.Fatalf("Read=%d Write=%d, want 1/0", h.execCount("Read"), h.execCount("Write"))
			}
			nodes := h.mem.Nodes()
			// [user, M2 (Remnant), M1 (Keep), tool result, final assistant]
			if len(nodes) != 5 {
				t.Fatalf("nodes = %d (%v), want 5", len(nodes), h.roles())
			}
			m2, m1 := nodes[1], nodes[2]
			if !m2.Meta.Incomplete || m1.Meta.Incomplete {
				t.Fatalf("M2.Incomplete=%v M1.Incomplete=%v", m2.Meta.Incomplete, m1.Meta.Incomplete)
			}
			rr := remnantEventOf(t, h)
			if rr == nil || rr.KeepID != string(m1.ID) || rr.RemnantID != string(m2.ID) || len(rr.RemnantCalls) != 1 || rr.RemnantCalls[0].ID != "c1" {
				t.Fatalf("round_remnant = %+v", rr)
			}
			// Verify NextRoute persisted atomically.
			saved, _, _ := repo.Route(t.Context(), "o1", h.mem.branch)
			if saved == nil || saved.Calls != 1 {
				t.Fatalf("saved route = %+v, want Calls=1", saved)
			}
			// Second model call must NOT include Incomplete M2 in model history.
			in2 := h.model.input(1)
			for _, m := range in2 {
				for _, tc := range m.ToolCalls {
					if tc.ID == "c1" {
						t.Fatalf("remnant call c1 leaked into model input: %+v", in2)
					}
				}
			}
		})
	})

	t.Run("interrupted Switch emits Switched notice after lock release without deadlock", func(t *testing.T) {
		t.Parallel()
		repo := newMemRouteRepo()
		fb := &modelapp.Fallback{
			From:    modeldomain.ChannelRef{ID: "ch-a", Name: "A"},
			To:      modeldomain.ChannelRef{ID: "ch-b", Name: "B"},
			Reason:  modeldomain.ReasonChannelUnavailable,
			Attempt: 2,
		}
		sal := &modelapp.Salvage{
			Split: &modelapp.StreamSplit{
				Keep: schema.AssistantMessage("ok", []schema.ToolCall{
					{Index: ptr(0), ID: "c0", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: `{}`}},
				}),
			},
			NextRoute: &modeldomain.RouteState{
				Run:     "r1",
				Channel: modeldomain.ChannelRef{ID: "ch-b", Name: "B"},
			},
			Fallback: fb,
		}
		h := newMemHarness(t,
			turn{
				raw:       []*schema.Message{schema.AssistantMessage("ok", nil), callChunk(0, "c0", "Read", `{}`)},
				streamErr: modelFailure{kind: runevent.FailureUnavailable},
				salvage:   sal,
			},
			turn{text: "continued on B", stop: "stop"})
		h.models = newTestModelRouter(repo)
		h.tool("Read", safeRead, reply("v"))

		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("outcome = %+v, want done", res.Outcome)
		}
		foundSwitch := false
		for _, c := range h.mem.Chunks() {
			if c.Event.Type == runevent.Custom && c.Event.Name == app.ProviderFallbackName {
				foundSwitch = true
			}
		}
		if !foundSwitch {
			t.Fatalf("expected provider_fallback custom event emitted after Switch salvage")
		}
	})

	t.Run("deferred channel stop runs Keep tools first across inbox and crash takeover then stops with original error", func(t *testing.T) {
		t.Parallel()
		harnessesBoth(t, func(t *testing.T, newHarness harnessFactory) {
			repo := newMemRouteRepo()
			origErr := &modelapp.CallError{
				Class:     modeldomain.FailUnavailable,
				Status:    503,
				MidStream: true,
				Stop:      &modelapp.CallStop{Kind: modeldomain.StopAllChannels, Channel: modeldomain.ChannelRef{ID: "ch-a", Name: "A"}, At: time.Unix(1700000000, 0).UTC()},
				Err:       errors.New("upstream 503 exhausted"),
			}
			sal := &modelapp.Salvage{
				Split: &modelapp.StreamSplit{
					Keep: schema.AssistantMessage("partial", []schema.ToolCall{
						{Index: ptr(0), ID: "c0", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: `{}`}},
					}),
					Remnant: schema.AssistantMessage("", []schema.ToolCall{
						{Index: ptr(1), ID: "c1", Type: "function", Function: schema.FunctionCall{Name: "Write", Arguments: `{"x`}},
					}),
				},
				NextRoute: &modeldomain.RouteState{
					Run:     "r1",
					Channel: modeldomain.ChannelRef{ID: "ch-a", Name: "A"},
					Stopped: &modeldomain.RouteStop{
						Kind:      modeldomain.StopAllChannels,
						Channel:   modeldomain.ChannelRef{ID: "ch-a", Name: "A"},
						At:        time.Unix(1700000000, 0).UTC(),
						Class:     modeldomain.FailUnavailable,
						Status:    503,
						MidStream: true,
						Message:   "upstream 503 exhausted",
					},
				},
				StopErr: origErr,
			}
			h := newHarness(t, turn{
				raw:       []*schema.Message{schema.AssistantMessage("partial", nil), callChunk(0, "c0", "Read", `{}`), callChunk(1, "c1", "Write", `{"x`)},
				streamErr: origErr,
				salvage:   sal,
			})
			h.models = newTestModelRouter(repo)
			var readRuns atomic.Int32
			h.tool("Read", safeRead, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
				if readRuns.Add(1) == 1 {
					// Enqueue an inbox message AND simulate crash before tool settles.
					h.mem.AddInput("extra user msg", 5)
					return toolrt.Outcome{}, app.ErrFenced
				}
				return callOut("ok-read", false), nil
			})
			h.tool("Write", serialWrite, reply("never"))

			// First drive loses lease mid-tool.
			h.mustDrive(app.LeaseLost)
			// Second drive (takeover) settles Read, then hits boundary -> PendingStop fires BEFORE StepClaim!
			res := h.mustDrive(app.Ended)
			if h.execCount("Read") != 2 || h.execCount("Write") != 0 {
				t.Fatalf("Read=%d Write=%d, want 2/0", h.execCount("Read"), h.execCount("Write"))
			}
			if res.Outcome.Kind != domain.OutcomeFailed || res.Outcome.Failure != runevent.FailureUnavailable {
				t.Fatalf("outcome = %+v, want Failed(unavailable)", res.Outcome)
			}
			if res.Outcome.ChannelStop == nil || res.Outcome.ChannelStop.Kind != string(modeldomain.StopAllChannels) {
				t.Fatalf("outcome.ChannelStop = %+v, want %s", res.Outcome.ChannelStop, modeldomain.StopAllChannels)
			}
			// Inbox item must NOT have been claimed by the stopped run.
			for _, n := range h.mem.Nodes() {
				if n.Msg.Content == "extra user msg" {
					t.Fatalf("stopped 1c run must not claim queued inbox item")
				}
			}
		})
	})
}

func TestSalvageLengthClosingEventsAndValidation(t *testing.T) {
	t.Parallel()

	t.Run("length salvage with nil Remnant emits closing events and runs Keep", func(t *testing.T) {
		t.Parallel()
		sal := &modelapp.Salvage{
			Split: &modelapp.StreamSplit{
				Keep: &schema.Message{
					Role:             schema.Assistant,
					ReasoningContent: "thought",
					Content:          "answer",
					ToolCalls: []schema.ToolCall{
						{Index: ptr(0), ID: "c0", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: `{}`}},
					},
					ResponseMeta: &schema.ResponseMeta{
						FinishReason: "length",
						Usage:        &schema.TokenUsage{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30},
					},
				},
			},
		}
		h := newMemHarness(t,
			turn{
				raw: []*schema.Message{
					{Role: schema.Assistant, ReasoningContent: "thought"},
					schema.AssistantMessage("answer", nil),
					callChunk(0, "c0", "Read", `{}`),
					finish("length"),
				},
				salvage: sal,
			},
			turn{text: "done", stop: "stop"})
		h.tool("Read", safeRead, reply("res"))
		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone || h.execCount("Read") != 1 {
			t.Fatalf("outcome=%+v read=%d", res.Outcome, h.execCount("Read"))
		}
		if remnantEventOf(t, h) != nil {
			t.Fatalf("nil Remnant must not emit round_remnant")
		}
		hasUsage, hasTextEnd := false, false
		for _, c := range h.mem.Chunks() {
			if c.Event.Type == runevent.Custom && c.Event.Name == runevent.MessageUsageName {
				hasUsage = true
			}
			if c.Event.Type == runevent.TextMessageEnd {
				hasTextEnd = true
			}
		}
		if !hasUsage || !hasTextEnd {
			t.Fatalf("expected message_usage=%v and TEXT_MESSAGE_END=%v", hasUsage, hasTextEnd)
		}
	})

	t.Run("NextRoute != nil with nil Stores.Models returns explicit error", func(t *testing.T) {
		t.Parallel()
		sal := &modelapp.Salvage{
			Split: &modelapp.StreamSplit{
				Keep: schema.AssistantMessage("p", []schema.ToolCall{
					{Index: ptr(0), ID: "c0", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: `{}`}},
				}),
			},
			NextRoute: &modeldomain.RouteState{Run: "r1", Calls: 1},
		}
		h := newMemHarness(t, turn{
			raw:       []*schema.Message{schema.AssistantMessage("p", nil), callChunk(0, "c0", "Read", `{}`)},
			streamErr: modelFailure{kind: runevent.FailureUnavailable},
			salvage:   sal,
		})
		// Deliberately leave h.models == nil!
		h.tool("Read", safeRead, reply("res"))
		_, err := h.drive(t.Context(), false)
		if err == nil {
			t.Fatal("expected error when NextRoute != nil and Stores.Models == nil")
		}
	})
}

func TestSalvageConcurrentUserStopFallsBackCleanly(t *testing.T) {
	t.Parallel()
	repo := newMemRouteRepo()
	sal := &modelapp.Salvage{
		Split: &modelapp.StreamSplit{
			Keep: schema.AssistantMessage("partial", []schema.ToolCall{
				{Index: ptr(0), ID: "c0", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: `{}`}},
			}),
			Remnant: schema.AssistantMessage("tail", []schema.ToolCall{
				{Index: ptr(1), ID: "c1", Type: "function", Function: schema.FunctionCall{Name: "Write", Arguments: `{"x`}},
			}),
		},
		NextRoute: &modeldomain.RouteState{Run: "r1", Calls: 1},
	}
	var h *harness
	h = newMemHarness(t, turn{
		raw:       []*schema.Message{schema.AssistantMessage("partial", nil), callChunk(0, "c0", "Read", `{}`), callChunk(1, "c1", "Write", `{"x`)},
		streamErr: modelFailure{kind: runevent.FailureUnavailable},
		salvage:   sal,
		pace: func(i int) {
			if i == 0 {
				// Mark run as stopping in DB while streaming (before CommitRound's lockRoot).
				if _, err := h.mem.d.Exec.Cancel(t.Context(), execapp.CancelCmd{Owner: "o1", ID: "rx1", Reason: execdomain.UserStop}); err != nil {
					t.Errorf("Cancel: %v", err)
				}
			}
		},
	})
	h.models = newTestModelRouter(repo)
	h.tool("Read", safeRead, reply("res"))
	h.tool("Write", serialWrite, reply("w"))

	res := h.mustDrive(app.Stopped)
	if res.Outcome.Kind != domain.OutcomeCancelled {
		t.Fatalf("outcome = %+v, want Cancelled", res.Outcome)
	}
	if h.execCount("Read") != 0 || h.execCount("Write") != 0 {
		t.Fatalf("stopping run must execute 0 tools, got Read=%d Write=%d", h.execCount("Read"), h.execCount("Write"))
	}
	if remnantEventOf(t, h) != nil {
		t.Fatalf("stopping fallback must not emit round_remnant")
	}
	// Exactly one incomplete assistant node committed (no double commit from closeAll,
	// and closeAll pairs its open calls with synthetic cancelled tool results).
	nodes := h.mem.Nodes()
	var assts int
	for _, n := range nodes {
		if n.Msg.Role == schema.Assistant {
			assts++
			if !n.Meta.Incomplete {
				t.Fatalf("expected assistant node to be Incomplete")
			}
		}
	}
	if assts != 1 {
		t.Fatalf("expected 1 incomplete assistant node, got %d (%v)", assts, h.roles())
	}
	// NextRoute must NOT have been persisted.
	if saved, _, _ := repo.Route(t.Context(), "o1", h.mem.branch); saved != nil {
		t.Fatalf("stopping fallback must skip NextRoute, got %+v", saved)
	}
}

func TestSalvageCombinedWithPart1WriteBarrierAndTakeover(t *testing.T) {
	t.Parallel()

	t.Run("salvage [Read, Edit, exec_command] preserves write-serial order and crash takeover", func(t *testing.T) {
		t.Parallel()
		harnessesBoth(t, func(t *testing.T, newHarness harnessFactory) {
			repo := newMemRouteRepo()
			sal := &modelapp.Salvage{
				Split: &modelapp.StreamSplit{
					Keep: schema.AssistantMessage("applying edits", []schema.ToolCall{
						{Index: ptr(0), ID: "r0", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: `{"file_path":"/a.go"}`}},
						{Index: ptr(1), ID: "e1", Type: "function", Function: schema.FunctionCall{Name: "Edit", Arguments: `{"file_path":"/a.go"}`}},
						{Index: ptr(2), ID: "sh2", Type: "function", Function: schema.FunctionCall{Name: "exec_command", Arguments: `{"cmd":"test"}`}},
					}),
					Remnant: schema.AssistantMessage("", []schema.ToolCall{
						{Index: ptr(3), ID: "w3", Type: "function", Function: schema.FunctionCall{Name: "Write", Arguments: `{"file_path":`}},
					}),
				},
				NextRoute: &modeldomain.RouteState{Run: "r1", Calls: 1},
			}
			h := newHarness(t,
				turn{
					raw: []*schema.Message{
						schema.AssistantMessage("applying edits", nil),
						callChunk(0, "r0", "Read", `{"file_path":"/a.go"}`),
						callChunk(1, "e1", "Edit", `{"file_path":"/a.go"}`),
						callChunk(2, "sh2", "exec_command", `{"cmd":"test"}`),
						callChunk(3, "w3", "Write", `{"file_path":`),
					},
					streamErr: modelFailure{kind: runevent.FailureUnavailable},
					salvage:   sal,
				},
				turn{text: "verified", stop: "stop"})
			h.models = newTestModelRouter(repo)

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
			h.tool("Write", serialWrite, reply("never"))

			// Crash while Read runs (before Edit gate).
			h.mustDrive(app.LeaseLost)
			m1 := h.mem.Nodes()[2].ID // [user, M2, M1]
			hasEdit, err := app.Settlements{Exec: h.mem.d.Exec}.HasExec(t.Context(), domain.ExecOf("r1", domain.CallKey{Node: m1, Ordinal: 1}))
			if err != nil || hasEdit {
				t.Fatalf("HasExec(Edit) = %v, %v; want false before Edit gate", hasEdit, err)
			}

			// Takeover completes Read -> Edit -> exec_command in strict write-serial order.
			res := h.mustDrive(app.Ended)
			if res.Outcome.Kind != domain.OutcomeDone {
				t.Fatalf("outcome = %+v, want done", res.Outcome)
			}
			if !slices.Equal(order, []string{"Read", "Edit", "exec_command"}) {
				t.Fatalf("order = %v, want [Read Edit exec_command]", order)
			}
			if h.execCount("Edit") != 1 || h.execCount("Write") != 0 {
				t.Fatalf("Edit=%d Write=%d, want 1/0", h.execCount("Edit"), h.execCount("Write"))
			}
		})
	})

	t.Run("salvage [Read, Agent] crash during Read dispatches Agent on takeover via ReadResult(ErrNotFound)", func(t *testing.T) {
		t.Parallel()
		harnessesBoth(t, func(t *testing.T, newHarness harnessFactory) {
			sal := &modelapp.Salvage{
				Split: &modelapp.StreamSplit{
					Keep: schema.AssistantMessage("delegating", []schema.ToolCall{
						{Index: ptr(0), ID: "r0", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: `{"file_path":"/a.go"}`}},
						{Index: ptr(1), ID: "a1", Type: "function", Function: schema.FunctionCall{Name: "Agent", Arguments: `{"prompt":"help"}`}},
					}),
					Remnant: schema.AssistantMessage("", []schema.ToolCall{
						{Index: ptr(2), ID: "w2", Type: "function", Function: schema.FunctionCall{Name: "Write", Arguments: `{"x`}},
					}),
				},
			}
			h := newHarness(t,
				turn{
					raw: []*schema.Message{
						schema.AssistantMessage("delegating", nil),
						callChunk(0, "r0", "Read", `{"file_path":"/a.go"}`),
						callChunk(1, "a1", "Agent", `{"prompt":"help"}`),
						callChunk(2, "w2", "Write", `{"x`),
						finish("length"),
					},
					salvage: sal,
				},
				turn{text: "agent done", stop: "stop"})

			var readRuns atomic.Int32
			h.tool("Read", safeRead, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
				if readRuns.Add(1) == 1 {
					return toolrt.Outcome{}, app.ErrFenced
				}
				return callOut("v1", false), nil
			})
			h.tool("Agent", safeAgent, reply("sub-done"))
			h.tool("Write", serialWrite, reply("never"))

			h.mustDrive(app.LeaseLost)
			res := h.mustDrive(app.Ended)
			if res.Outcome.Kind != domain.OutcomeDone {
				t.Fatalf("outcome = %+v, want done", res.Outcome)
			}
			if h.execCount("Agent") != 1 || h.execCount("Write") != 0 {
				t.Fatalf("Agent=%d Write=%d, want 1/0", h.execCount("Agent"), h.execCount("Write"))
			}
		})
	})

	t.Run("salvage [Read, Edit, exec_command] crash during Edit interrupts Edit and exec_command", func(t *testing.T) {
		t.Parallel()
		harnessesBoth(t, func(t *testing.T, newHarness harnessFactory) {
			sal := &modelapp.Salvage{
				Split: &modelapp.StreamSplit{
					Keep: schema.AssistantMessage("editing", []schema.ToolCall{
						{Index: ptr(0), ID: "r0", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: `{"file_path":"/a.go"}`}},
						{Index: ptr(1), ID: "e1", Type: "function", Function: schema.FunctionCall{Name: "Edit", Arguments: `{"file_path":"/a.go"}`}},
						{Index: ptr(2), ID: "sh2", Type: "function", Function: schema.FunctionCall{Name: "exec_command", Arguments: `{"cmd":"test"}`}},
					}),
					Remnant: schema.AssistantMessage("", []schema.ToolCall{
						{Index: ptr(3), ID: "w3", Type: "function", Function: schema.FunctionCall{Name: "Write", Arguments: `{"x`}},
					}),
				},
			}
			h := newHarness(t,
				turn{
					raw: []*schema.Message{
						schema.AssistantMessage("editing", nil),
						callChunk(0, "r0", "Read", `{"file_path":"/a.go"}`),
						callChunk(1, "e1", "Edit", `{"file_path":"/a.go"}`),
						callChunk(2, "sh2", "exec_command", `{"cmd":"test"}`),
						callChunk(3, "w3", "Write", `{"x`),
						finish("length"),
					},
					salvage: sal,
				},
				turn{text: "recovered", stop: "stop"})
			h.tool("Read", safeRead, reply("v1"))
			h.tool("Edit", serialWrite, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
				return toolrt.Outcome{}, app.ErrFenced
			})
			h.tool("exec_command", serialExec, reply("never"))
			h.tool("Write", serialWrite, reply("never"))

			h.mustDrive(app.LeaseLost)
			res := h.mustDrive(app.Ended)
			if res.Outcome.Kind != domain.OutcomeDone {
				t.Fatalf("outcome = %+v, want done", res.Outcome)
			}
			if h.execCount("Edit") != 1 || h.execCount("exec_command") != 0 || h.execCount("Write") != 0 {
				t.Fatalf("Edit=%d exec_command=%d Write=%d, want 1/0/0", h.execCount("Edit"), h.execCount("exec_command"), h.execCount("Write"))
			}
		})
	})
}

func TestSalvageCommitRoundAtomicRollbackAndRetry(t *testing.T) {
	t.Parallel()
	harnessesBoth(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t)
		routes := modelsql.NewRoutes(h.mem.d.DB)
		h.models = modelapp.NewRouter(nil, routes, nil, nil, nil, nil, modelapp.UsageLog{}, false)

		lease := h.mem.TakeLease()
		ws := app.NewWrites(h.stores())
		wGood := app.Write{
			Owner:    "o1",
			Branch:   h.mem.branch,
			Exec:     "rx1",
			RootRun:  "r1",
			Ref:      domain.AttemptRef{Run: "r1", Lease: lease},
			Expected: h.mem.History().View.Head,
		}
		if _, err := ws.OpenStream(t.Context(), wGood, 1, app.Resume{}); err != nil {
			t.Fatalf("OpenStream: %v", err)
		}
		wBad := wGood
		wBad.Expected = 999 // Wrong expected head -> ErrSeqConflict forces rollback.
		rw := app.RoundWrite{
			Round: 1,
			Facts: domain.RoundFacts{Node: "m1", Stop: domain.StopToolUse},
			PreNodes: []wire.Node{{
				ID:         "m2",
				Role:       wire.RoleAssistant,
				Incomplete: true,
				Superseded: true,
				Origin:     wire.Origin{Run: "r1"},
				Parts:      wire.Parts{wire.Text{Text: "tail"}},
			}},
			Node: wire.Node{
				ID:     "m1",
				Role:   wire.RoleAssistant,
				Origin: wire.Origin{Run: "r1"},
				Parts:  wire.Parts{wire.Text{Text: "keep"}},
			},
			NextRoute: &modeldomain.RouteState{
				Run:     "r1",
				Channel: modeldomain.ChannelRef{ID: "ch-a", Name: "A"},
				Calls:   1,
			},
		}
		if _, err := ws.CommitRound(t.Context(), wBad, rw); !errors.Is(err, app.ErrSeqConflict) {
			t.Fatalf("CommitRound with wrong expected = %v, want ErrSeqConflict", err)
		}
		// Both nodes AND model_routes must have rolled back atomically.
		if len(h.mem.Nodes()) != 1 {
			t.Fatalf("nodes after rolled-back CommitRound = %d, want 1", len(h.mem.Nodes()))
		}
		if saved, _, err := routes.Route(t.Context(), "o1", h.mem.branch); err != nil || saved != nil {
			t.Fatalf("model_routes after rolled-back CommitRound = %+v, %v; want nil", saved, err)
		}

		// Retry with true head succeeds atomically (nodes + route both committed).
		res, err := ws.CommitRound(t.Context(), wGood, rw)
		if err != nil {
			t.Fatalf("CommitRound retry: %v", err)
		}
		if res.Head <= wGood.Expected || len(h.mem.Nodes()) != 3 {
			t.Fatalf("after commit: head=%d nodes=%d", res.Head, len(h.mem.Nodes()))
		}
		saved, _, err := routes.Route(t.Context(), "o1", h.mem.branch)
		if err != nil || saved == nil || saved.Calls != 1 {
			t.Fatalf("model_routes after commit = %+v, %v; want Calls=1", saved, err)
		}
	})
}

type countingAttachments struct {
	base app.Attachments
	puts atomic.Int32
}

func (c *countingAttachments) Put(ctx context.Context, owner kernel.OwnerID, idemKey, mime string, r io.Reader) (string, error) {
	c.puts.Add(1)
	return c.base.Put(ctx, owner, idemKey, mime, r)
}

func (c *countingAttachments) Stat(ctx context.Context, owner kernel.OwnerID, key string) (filesapp.ObjectMeta, error) {
	return c.base.Stat(ctx, owner, key)
}

func (c *countingAttachments) Refs() *filesapp.RefService { return c.base.Refs() }

// closingHeldEvents emits image_content with a structured blob key (and no URL)
// on both salvage paths: Keep with nil Remnant, and concurrent-stop fallback
// (where reuseStoredMedia avoids uploading the same image a second time).
func TestSalvageClosingHeldEventsImages(t *testing.T) {
	t.Parallel()
	checkImageEvent := func(t *testing.T, h *harness, wantNode kernel.NodeID) string {
		t.Helper()
		evs := customs(h, runevent.ImageContentName)
		var v struct {
			MessageID string `json:"messageId"`
			MIMEType  string `json:"mime_type"`
			Key       string `json:"key"`
			URL       string `json:"url"`
		}
		if len(evs) != 1 || json.Unmarshal(evs[0], &v) != nil {
			t.Fatalf("image_content events = %s, want 1", evs)
		}
		if v.MessageID != string(wantNode) || v.MIMEType != "image/png" || v.URL != "" || !strings.HasPrefix(v.Key, "blob-") {
			t.Fatalf("image_content = %+v, want messageId=%s mime=image/png key=blob-* url=''", v, wantNode)
		}
		return v.Key
	}

	t.Run("Keep with nil Remnant emits keyed image_content", func(t *testing.T) {
		t.Parallel()
		keep := imageChunk("drawn")
		keep.ToolCalls = []schema.ToolCall{
			{Index: ptr(0), ID: "c0", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: `{}`}},
		}
		keep.ResponseMeta = &schema.ResponseMeta{FinishReason: "length"}
		sal := &modelapp.Salvage{Split: &modelapp.StreamSplit{Keep: keep}}
		h := newMemHarness(t,
			turn{raw: []*schema.Message{imageChunk("drawn"), callChunk(0, "c0", "Read", `{}`), finish("length")}, salvage: sal},
			turn{text: "done", stop: "stop"})
		h.tool("Read", safeRead, reply("res"))
		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("outcome = %+v, want done", res.Outcome)
		}
		if remnantEventOf(t, h) != nil {
			t.Fatal("nil Remnant must not emit round_remnant")
		}
		n := h.mem.Nodes()[1]
		wantKey := checkImageEvent(t, h, n.ID)
		imgIdx := slices.IndexFunc(n.Msg.AssistantGenMultiContent, func(p schema.MessageOutputPart) bool { return p.Image != nil })
		if imgIdx < 0 {
			t.Fatalf("committed Keep parts = %+v, want stored image", n.Msg.AssistantGenMultiContent)
		}
		gotKey, ok := msg.OutputBlobKey(n.Msg.AssistantGenMultiContent[imgIdx])
		if !ok || gotKey != wantKey || n.Msg.AssistantGenMultiContent[imgIdx].Image.URL != nil {
			t.Fatalf("committed Keep image = %+v, want key %q with nil URL", n.Msg.AssistantGenMultiContent[imgIdx], wantKey)
		}
	})

	t.Run("concurrent user stop fallback reuses stored key and emits keyed image_content", func(t *testing.T) {
		t.Parallel()
		repo := newMemRouteRepo()
		keep := imageChunk("drawn")
		keep.ToolCalls = []schema.ToolCall{
			{Index: ptr(0), ID: "c0", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: `{}`}},
		}
		sal := &modelapp.Salvage{
			Split: &modelapp.StreamSplit{
				Keep: keep,
				Remnant: schema.AssistantMessage("tail", []schema.ToolCall{
					{Index: ptr(1), ID: "c1", Type: "function", Function: schema.FunctionCall{Name: "Write", Arguments: `{"x`}},
				}),
			},
			NextRoute: &modeldomain.RouteState{Run: "r1", Calls: 1},
		}
		var h *harness
		var puts *countingAttachments
		h = newMemHarness(t, turn{
			raw:       []*schema.Message{imageChunk("drawn"), callChunk(0, "c0", "Read", `{}`), callChunk(1, "c1", "Write", `{"x`)},
			streamErr: modelFailure{kind: runevent.FailureUnavailable},
			salvage:   sal,
			pace: func(i int) {
				if i == 0 {
					if _, err := h.mem.d.Exec.Cancel(t.Context(), execapp.CancelCmd{Owner: "o1", ID: "rx1", Reason: execdomain.UserStop}); err != nil {
						t.Errorf("Cancel: %v", err)
					}
				}
			},
		})
		h.ports = func(p *app.Ports) {
			puts = &countingAttachments{base: p.Attachments}
			p.Attachments = puts
		}
		h.models = newTestModelRouter(repo)
		h.tool("Read", safeRead, reply("res"))
		h.tool("Write", serialWrite, reply("w"))

		res := h.mustDrive(app.Stopped)
		if res.Outcome.Kind != domain.OutcomeCancelled {
			t.Fatalf("outcome = %+v, want Cancelled", res.Outcome)
		}
		if remnantEventOf(t, h) != nil {
			t.Fatal("concurrent stop fallback must not emit round_remnant")
		}
		if got := puts.puts.Load(); got != 1 {
			t.Fatalf("attachment puts = %d, want 1 (reuseStoredMedia should avoid duplicate upload)", got)
		}
		n := h.mem.Nodes()[1]
		if !n.Meta.Incomplete {
			t.Fatalf("fallback node should be incomplete: %+v", n.Meta)
		}
		wantKey := checkImageEvent(t, h, n.ID)
		imgIdx := slices.IndexFunc(n.Msg.AssistantGenMultiContent, func(p schema.MessageOutputPart) bool { return p.Image != nil })
		if imgIdx < 0 {
			t.Fatalf("fallback parts = %+v, want stored image", n.Msg.AssistantGenMultiContent)
		}
		gotKey, ok := msg.OutputBlobKey(n.Msg.AssistantGenMultiContent[imgIdx])
		if !ok || gotKey != wantKey || n.Msg.AssistantGenMultiContent[imgIdx].Image.URL != nil {
			t.Fatalf("fallback image = %+v, want key %q with nil URL", n.Msg.AssistantGenMultiContent[imgIdx], wantKey)
		}
	})
}
