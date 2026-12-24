package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	agentapp "github.com/mochyai/mochy/internal/agent/app"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/inject"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type fakeSkillContent struct {
	content  string
	basePath string
	err      error
}

// fakeLiveCatalog implements app.LiveCatalog for tests (paired with
// agent/app.LiveCatalog for single_impl).
type fakeLiveCatalog struct {
	mu          sync.Mutex
	presets     []wire.PresetSummary
	skills      []wire.SkillSummary
	loaded      map[string]fakeSkillContent
	presetCalls int
	skillCalls  int
	loadCalls   [][]string
	presetSnaps []store.Snapshot
	allowlists  [][]string
	listErr     error
	unresolved  []string
	onList      func(ctx context.Context)
}

func (f *fakeLiveCatalog) ListPresetsAt(sn store.Snapshot, _ kernel.OwnerID) ([]wire.PresetSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.presetCalls++
	f.presetSnaps = append(f.presetSnaps, sn)
	return slices.Clone(f.presets), nil
}

func (f *fakeLiveCatalog) ListSkills(ctx context.Context, _ kernel.OwnerID, allowlist []string) ([]wire.SkillSummary, []string, error) {
	f.mu.Lock()
	f.skillCalls++
	f.allowlists = append(f.allowlists, slices.Clone(allowlist))
	onList := f.onList
	err := f.listErr
	unresolved := slices.Clone(f.unresolved)
	skills := slices.Clone(f.skills)
	f.mu.Unlock()
	if onList != nil {
		onList(ctx)
	}
	if err != nil {
		if len(unresolved) > 0 {
			return skills, unresolved, err
		}
		return nil, slices.Clone(allowlist), err
	}
	return skills, nil, nil
}

func (f *fakeLiveCatalog) setListErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listErr = err
	f.unresolved = nil
}

func (f *fakeLiveCatalog) setPartialListErr(resolved []wire.SkillSummary, unresolved []string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.skills = slices.Clone(resolved)
	f.unresolved = slices.Clone(unresolved)
	f.listErr = err
}

func (f *fakeLiveCatalog) LoadSkills(_ context.Context, _ kernel.OwnerID, allowlist, names []string) ([]agentapp.LoadedSkill, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loadCalls = append(f.loadCalls, slices.Clone(names))
	seen := map[string]bool{}
	var out []agentapp.LoadedSkill
	var firstErr error
	for _, name := range names {
		if name == "" || seen[name] || !slices.Contains(allowlist, name) {
			continue
		}
		seen[name] = true
		entry, ok := f.loaded[name]
		if !ok {
			continue
		}
		if entry.err != nil {
			if firstErr == nil {
				firstErr = entry.err
			}
			continue
		}
		out = append(out, agentapp.LoadedSkill{
			Name:     name,
			BasePath: entry.basePath,
			Content:  entry.content,
		})
	}
	return out, firstErr
}

func (f *fakeLiveCatalog) setLoadedSkill(name, basePath, content string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.loaded == nil {
		f.loaded = map[string]fakeSkillContent{}
	}
	f.loaded[name] = fakeSkillContent{content: content, basePath: basePath}
}

func (f *fakeLiveCatalog) setLoadErr(name string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.loaded == nil {
		f.loaded = map[string]fakeSkillContent{}
	}
	f.loaded[name] = fakeSkillContent{err: err}
}

func (f *fakeLiveCatalog) deleteLoadedSkill(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.loaded, name)
}

func (f *fakeLiveCatalog) lookupSkill(allowlist []string, name string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Contains(allowlist, name) {
		return "", false, nil
	}
	entry, ok := f.loaded[name]
	if !ok {
		return "", false, nil
	}
	return entry.content, true, entry.err
}

func (f *fakeLiveCatalog) loadCallBatches() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.loadCalls)
}

func (f *fakeLiveCatalog) setSkills(skills []wire.SkillSummary) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.skills = slices.Clone(skills)
}

func (f *fakeLiveCatalog) setPresets(presets []wire.PresetSummary) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.presets = slices.Clone(presets)
}

func (f *fakeLiveCatalog) counts() (presets, skills int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.presetCalls, f.skillCalls
}

// fakeCloudSpace implements app.CloudSpace for tests (paired with
// files/app.Space for single_impl).
type fakeCloudSpace struct {
	mu      sync.Mutex
	spaceID string
	calls   int
}

func (f *fakeCloudSpace) SpaceID(context.Context, kernel.OwnerID) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.spaceID, nil
}

func (f *fakeCloudSpace) set(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.spaceID = id
}

// snapshotSpy wraps store.DB to count Read transactions and capture the
// Snapshot handed to each Read callback.
type snapshotSpy struct {
	store.DB
	mu    sync.Mutex
	reads []store.Snapshot
}

func (s *snapshotSpy) Read(ctx context.Context, fn func(context.Context, store.Snapshot) error) error {
	return s.DB.Read(ctx, func(ctx context.Context, sn store.Snapshot) error {
		s.mu.Lock()
		s.reads = append(s.reads, sn)
		s.mu.Unlock()
		return fn(ctx, sn)
	})
}

func (s *snapshotSpy) readSnapshots() []store.Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.reads)
}

// countingTx wraps app.Transactor to count committed writer transactions
// (excluding rolled-back CutTx stream-CAS retries).
type countingTx struct {
	app.Transactor
	committed atomic.Int32
}

func (c *countingTx) InTx(ctx context.Context, fn func(ctx context.Context, tx store.Tx) error, opts ...store.TxOption) error {
	err := c.Transactor.InTx(ctx, fn, opts...)
	if err == nil {
		c.committed.Add(1)
	}
	return err
}

func toolNames(infos []*schema.ToolInfo) []string {
	out := make([]string, len(infos))
	for i, info := range infos {
		out[i] = info.Name
	}
	return out
}

func contextStateHashes(t *testing.T, h *harness) []string {
	t.Helper()
	return contextStateHashesOf(t, h, "rx1")
}

func contextStateHashesOf(t *testing.T, h *harness, exec kernel.ExecID) []string {
	t.Helper()
	h.mem.mu.Lock()
	gen := h.mem.lease.Gen
	h.mem.mu.Unlock()
	var out []string
	for _, c := range streamChunks(t, h.mem.d, exec, gen) {
		if c.Event.Type != runevent.Custom || c.Event.Name != app.ContextStateName {
			continue
		}
		var cs app.ContextState
		b, err := json.Marshal(c.Event.Value)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &cs); err != nil {
			t.Fatal(err)
		}
		out = append(out, cs.InstructionsHash)
	}
	return out
}

// TestSingleBoundaryPerRoundAndErrToolsChangedRebuild verifies that Round 1
// runs boundary() exactly once (not twice across Drive and BeforeModelRewriteState)
// and that adding a new tool mid-run triggers errToolsChanged and rebuilds
// ChatModelAgent directly without a duplicate boundary pass.
func TestSingleBoundaryPerRoundAndErrToolsChangedRebuild(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{calls: []schema.ToolCall{call("c1", "read", "{}")}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"},
		)
		h.tool("read", idem, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			// Mid-run tool addition: triggers scheme-A tail append + errToolsChanged.
			h.tool("write", idem, reply("written"))
			return reply("file")(ctx, inv)
		})
		rec := recordBoundaries(h)
		h.mustDrive(app.Ended)

		// Expected boundary reads:
		// 1) Before Round 1 (StepCall, consumed by l.initial without re-running boundary)
		// 2) Before Round 2 (StepCall, detects new tool -> errToolsChanged -> consumed by l.initial)
		// 3) After Round 2 (StepFinish)
		if len(rec.read) != 3 {
			t.Fatalf("boundary reads = %d (%v), want exactly 3 (1 per round + 1 finish)", len(rec.read), rec.read)
		}
		if h.model.calls() != 2 {
			t.Fatalf("model calls = %d, want 2", h.model.calls())
		}
		if got := toolNames(h.model.toolsAt(0)); !slices.Equal(got, []string{"read"}) {
			t.Fatalf("round 1 tools = %v, want [read]", got)
		}
		if got := toolNames(h.model.toolsAt(1)); !slices.Equal(got, []string{"read", "write"}) {
			t.Fatalf("round 2 tools = %v, want [read write]", got)
		}
		last := h.model.input(1)
		if !strings.Contains(last[len(last)-1].Content, "Added tools now available: write.") {
			t.Fatalf("round 2 tail message = %q, want AddTools delta text", last[len(last)-1].Content)
		}
	})
}

// TestSharedBoundaryReadSnapshotAndConditionalPresets verifies that ClaimableAt
// and ListPresetsAt share a single DB.Read snapshot only when pending is empty,
// NextStep is StepCall, and Agent is active; Chat/non-Agent and StepClaim runs
// issue zero preset queries.
func TestSharedBoundaryReadSnapshotAndConditionalPresets(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		t.Run("no Agent tool skips presets", func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, turn{text: "hi", stop: "stop"})
			cat := &fakeLiveCatalog{presets: []wire.PresetSummary{{ID: "p1", Name: "Coder", Description: "codes"}}}
			cs := &fakeCloudSpace{spaceID: "space-unused"}
			h.catalog = cat
			h.cloudSpace = cs
			h.mustDrive(app.Ended)
			if p, _ := cat.counts(); p != 0 {
				t.Fatalf("ListPresetsAt called %d times without Agent tool, want 0", p)
			}
			cs.mu.Lock()
			csCalls := cs.calls
			cs.mu.Unlock()
			if csCalls != 0 {
				t.Fatalf("SpaceID called %d times without Read or cloud tools, want 0", csCalls)
			}
		})
		t.Run("Agent active shares one DB.Read snapshot and skips StepClaim", func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, turn{text: "hi", stop: "stop"})
			h.tool("Agent", tool.Traits{ConcurrentSafe: tool.Yes, Defers: tool.DeferDelegation}, reply("ok"))
			cat := &fakeLiveCatalog{presets: []wire.PresetSummary{{ID: "p1", Name: "Coder", Description: "codes"}}}
			h.catalog = cat
			// Queued input forces StepClaim before StepCall: boundary runs
			// StepClaim (0 preset reads), StepCall (1 shared-snapshot preset
			// read), then StepFinish (0 preset reads).
			h.mem.AddInput("extra", 1)
			spy := &snapshotSpy{DB: h.mem.d.DB}
			h.ports = func(p *app.Ports) { p.DB = spy }
			h.mustDrive(app.Ended)

			cat.mu.Lock()
			snaps := slices.Clone(cat.presetSnaps)
			cat.mu.Unlock()
			reads := spy.readSnapshots()
			// Expected DB.Read calls: StepClaim, StepCall, StepFinish = 3.
			if len(reads) != 3 {
				t.Fatalf("DB.Read count = %d, want 3 (StepClaim + StepCall + StepFinish)", len(reads))
			}
			// Expected ListPresetsAt calls: exactly 1 on StepCall's shared DB.Read snapshot.
			if len(snaps) != 1 {
				t.Fatalf("ListPresetsAt calls = %d, want 1 (StepCall shared Read)", len(snaps))
			}
			if snaps[0] != reads[1] {
				t.Fatalf("StepCall ListPresetsAt did not reuse the exact DB.Read snapshot")
			}
		})
	})
}

// TestBoundaryEpochCreationAcrossStartStates verifies that all ContextEpoch
// creation runs exclusively through the single fenced boundary() -> prepareCall()
// path (OpenStream never piggybacks an Epoch), covering clean Turn 1, legacy
// open tool calls, queued-only roots, already-finished runs, and OpenStream
// partial recovery.
func TestBoundaryEpochCreationAcrossStartStates(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		t.Run("clean turn 1 opens epoch in fenced boundary CommitBoundary", func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, turn{text: "ok", stop: "stop"})
			h.system = "be concise"
			h.tool("read", idem, reply("file"))
			var counter *countingTx
			h.db = func(tx app.Transactor) app.Transactor {
				counter = &countingTx{Transactor: tx}
				return counter
			}
			h.mustDrive(app.Ended)
			// 3 committed writer Txs: Tx #1 OpenStream, Tx #2 CommitBoundary(+Epoch+CAS), Tx #3 CommitRound.
			if got := counter.committed.Load(); got != 3 {
				t.Fatalf("committed writer Txs = %d, want 3 (OpenStream, CommitBoundary, CommitRound)", got)
			}
			raw := h.mem.RawEntries()
			ep, ok := raw[1].Entry.(wire.ContextEpochEntry)
			if len(raw) != 3 || !ok || ep.Reason != wire.EpochReasonInitial || raw[1].No != 0 {
				t.Fatalf("raw entries = %+v, want [u0, native initial Epoch (No=0), assistant]", raw)
			}
			wantHash := wire.InstructionsHash("be concise")
			if hashes := contextStateHashes(t, h); !slices.Equal(hashes, []string{wantHash}) {
				t.Fatalf("context_state hashes = %v, want [%s]", hashes, wantHash)
			}
			hist := h.mem.History()
			if len(hist.Snapshots) != 1 {
				t.Fatalf("persisted CAS snapshots = %d, want 1", len(hist.Snapshots))
			}
		})

		t.Run("open tool call on legacy branch settles before opening Epoch", func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, turn{text: "after settle", stop: "stop"})
			h.tool("read", idem, reply("file"))
			// Legacy branch with an open tool call and no ContextEpoch yet.
			h.mem.Seed(msg.Node{
				ID:   "a_open",
				Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r1"}},
				Msg:  schema.AssistantMessage("", []schema.ToolCall{call("c1", "read", "{}")}),
			})
			h.mustDrive(app.Ended)
			raw := h.mem.RawEntries()
			// Order must be: u0, a_open, tool result, legacy_baseline Epoch, final assistant.
			epochIdx := slices.IndexFunc(raw, func(e wire.PathEntry) bool {
				_, ok := e.Entry.(wire.ContextEpochEntry)
				return ok
			})
			toolIdx := slices.IndexFunc(raw, func(e wire.PathEntry) bool {
				n, ok := e.Entry.(wire.Node)
				return ok && n.Role == wire.RoleTool
			})
			if epochIdx < 0 || toolIdx < 0 || epochIdx < toolIdx {
				t.Fatalf("expected Epoch after tool result, got epochIdx=%d toolIdx=%d", epochIdx, toolIdx)
			}
			if got := raw[epochIdx].Entry.(wire.ContextEpochEntry).Reason; got != wire.EpochReasonLegacyBaseline {
				t.Fatalf("epoch reason = %q, want %q", got, wire.EpochReasonLegacyBaseline)
			}
		})

		t.Run("fallback b: queued-only root waits for StepClaim before opening Epoch", func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, turn{text: "ok", stop: "stop"})
			// Open a brand new empty branch b2 (no seeded user node) and queue an inbox item.
			b2 := kernel.BranchID("b2")
			h.mem.branch = b2
			h.mem.tx(func(ctx context.Context, _ store.Tx, l *actapp.Listing) error {
				return convapp.NewOpenRoot().Do(ctx, h.mem.conv(l), "o1", "t2", b2, h.clock.Now())
			})
			h.mem.useRun("rx2", "r2", "r2")
			h.mem.AddInput("first queued", 1)
			it, _, err := h.mem.d.Work.Get(t.Context(), workapp.RefKey(runapp.KindAttempt, workdomain.DedupeKey("r2")))
			if err != nil {
				t.Fatalf("get r2 work item: %v", err)
			}
			s, _ := itemKinds(runapp.KindAttempt)
			held, done := h.mem.d.DB.Process().Hold(t.Context(), it.FenceKey())
			t.Cleanup(done)
			in, err := h.mem.d.Work.Acquire(held, it.ID(), time.Now(), s)
			if err != nil {
				t.Fatalf("acquire r2 lease: %v", err)
			}
			spec := app.AttemptSpec{
				Run: "r2", Exec: "rx2", Owner: "o1", Tree: "t2", Branch: b2,
				RootRun: "r2", RootBranch: b2, Lease: in.Lease,
			}
			if res, err := h.driver().Drive(t.Context(), app.DriveInput{Spec: spec}); err != nil || res.Kind != app.Ended {
				t.Fatalf("Drive b2 = %+v, %v", res, err)
			}
			raw := h.mem.RawEntries()
			n0, ok0 := raw[0].Entry.(wire.Node)
			_, ok1 := raw[1].Entry.(wire.ContextEpochEntry)
			n2, ok2 := raw[2].Entry.(wire.Node)
			if len(raw) != 3 || !ok0 || n0.Role != wire.RoleUser || !ok1 || !ok2 || n2.Role != wire.RoleAssistant {
				t.Fatalf("raw entries on queued-only root = %+v, want [claimed user, native Epoch, assistant]", raw)
			}
		})

		t.Run("already-finished run writes no Epoch and skips EpochContributor", func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			var epochCalls atomic.Int32
			h.epochContrib = []inject.EpochContributor{epochMemories{&epochCalls}}
			h.mem.Seed(msg.Node{
				ID:   "a_done",
				Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r1"}},
				Msg:  schema.AssistantMessage("already answered", nil),
			})
			h.mustDrive(app.Ended)
			for _, e := range h.mem.RawEntries() {
				if _, ok := wire.ContextEpochOf(e.Entry); ok {
					t.Fatalf("unexpected ContextEpoch written for already-finished run: %+v", e)
				}
			}
			if got := epochCalls.Load(); got != 0 {
				t.Fatalf("EpochContributor called %d times for already-finished run, want 0", got)
			}
		})

		t.Run("OpenStream stream recovery commits partial before boundary opens Epoch", func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, turn{text: "recovered follow-up", stop: "stop"})
			// Pre-seed durable partial output on an earlier attempt of r1 so
			// OpenStream recovers it (n != nil) and must skip Epoch piggyback.
			oldLease := h.mem.TakeLease()
			w := app.Write{
				Ref: domain.AttemptRef{Run: "r1", Lease: oldLease}, Owner: "o1", Tree: "t1", Branch: "b1",
				Exec: "rx1", RootRun: "r1", RootBranch: "b1", Expected: h.mem.seeded,
			}
			if _, err := app.NewWrites(h.mem.stores()).OpenStream(t.Context(), w, 1, app.Resume{}); err != nil {
				t.Fatalf("seed OpenStream: %v", err)
			}
			app.NewWrites(h.mem.stores()).OpenRound(w.Ref, 1, "")
			app.NewWrites(h.mem.stores()).Emit(w.Ref, runevent.NewTextMessageStart("partial1"))
			app.NewWrites(h.mem.stores()).Emit(w.Ref, runevent.NewTextMessageContent("partial1", "halfway"))
			if err := app.NewWrites(h.mem.stores()).FlushStream(t.Context(), w); err != nil {
				t.Fatalf("FlushStream: %v", err)
			}
			// Taking over recovers the superseded partial output in OpenStream
			// (skipping Epoch piggyback), then opens the Epoch in StepCall before
			// running the replacement round.
			res := h.mustDrive(app.Ended)
			if res.Outcome.Kind != domain.OutcomeDone {
				t.Fatalf("outcome = %+v, want OutcomeDone after recovery and replacement round", res.Outcome)
			}
			raw := h.mem.RawEntries()
			n1, ok1 := raw[1].Entry.(wire.Node)
			_, ok2 := raw[2].Entry.(wire.ContextEpochEntry)
			n3, ok3 := raw[3].Entry.(wire.Node)
			if len(raw) != 4 || !ok1 || n1.ID != "partial1" || !n1.Superseded || !ok2 || !ok3 || n3.Role != wire.RoleAssistant {
				t.Fatalf("raw entries = %+v, want [u0, partial1(Superseded), native Epoch, replacement assistant]", raw)
			}
		})
	})
}

// TestSchemeADisabledToolIsolation verifies that disabling tools within an
// Epoch keeps them declared in tools[] (100% cache-safe), emits a DisableTools
// Delta, and hard-rejects calls in runCall with TextToolDisabled (vs
// TextUnknownTool for undeclared tools) without ever calling WorldResolver,
// AdoptExecs, AskIn, or Catalog.Execute.
func TestSchemeADisabledToolIsolation(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{calls: []schema.ToolCall{call("c1", "shell", "{}")}, stop: "tool_calls"},
			turn{text: "run1 done", stop: "stop"},
		)
		h.tool("shell", tool.Traits{Needs: tool.Needs{World: true}, Idempotent: tool.Yes, ConcurrentSafe: tool.No}, reply("ran"))
		h.tool("ask", tool.Traits{ConcurrentSafe: tool.No, Defers: tool.DeferQuestion}, reply("asked"))
		h.mustDrive(app.Ended)

		worldBefore := h.worldResolves()
		shellBefore := h.execCount("shell")

		// Run 2 disables both shell and ask (e.g. Agent -> Chat switch).
		h.removeTool("shell")
		h.removeTool("ask")
		h.mem.Seed(msg.Node{ID: "u1", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("try tools")})
		h.model.turns = []turn{
			{calls: []schema.ToolCall{
				call("c2", "shell", "{}"),
				call("c3", "ask", "{}"),
				call("c4", "ghost", "{}"),
			}, stop: "tool_calls"},
			{text: "run2 done", stop: "stop"},
		}
		if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
			t.Fatalf("driveRun r2: %v", err)
		}

		// tools[] stayed strictly monotonic (non-shrinking).
		if got := toolNames(h.model.toolsAt(2)); !slices.Equal(got, []string{"shell", "ask"}) {
			t.Fatalf("run2 tools = %v, want [shell ask] (non-shrinking)", got)
		}
		// Zero World resolution and zero Catalog.Execute invocations in run 2.
		if h.worldResolves() != worldBefore {
			t.Fatalf("WorldResolver called %d extra times for disabled tools, want 0", h.worldResolves()-worldBefore)
		}
		if h.execCount("shell") != shellBefore || h.execCount("ask") != 0 {
			t.Fatalf("disabled tool executed: shell=%d (was %d), ask=%d", h.execCount("shell"), shellBefore, h.execCount("ask"))
		}
		// Verify exact error texts: disabled tools get TextToolDisabled, undeclared gets TextUnknownTool.
		byCall := map[string]msg.Node{}
		for _, n := range h.mem.Nodes() {
			if n.Msg.Role == schema.Tool {
				byCall[n.Msg.ToolCallID] = n
			}
		}
		for _, id := range []string{"c2", "c3"} {
			if n := byCall[id]; !n.Meta.IsError || n.Msg.Content != domain.TextToolDisabled {
				t.Fatalf("disabled call %s result = %q (err=%v), want %q", id, n.Msg.Content, n.Meta.IsError, domain.TextToolDisabled)
			}
		}
		if n := byCall["c4"]; !n.Meta.IsError || n.Msg.Content != app.TextUnknownTool {
			t.Fatalf("unknown call c4 result = %q (err=%v), want %q", n.Msg.Content, n.Meta.IsError, app.TextUnknownTool)
		}
	})
}

// TestMidRunEditsInstructionsAndCloudSpaceMigration verifies mid-run skill and
// preset edits emitting a ContextDelta on Round 2, mid-conversation
// SetInstructions emitting a Parts-free Delta + context_state event, and
// cross-deployment cloud space migration (A -> offline desktop -> B).
func TestMidRunEditsInstructionsAndCloudSpaceMigration(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		cat := &fakeLiveCatalog{
			skills:  []wire.SkillSummary{{Name: "deploy", Description: "v1 deploy"}},
			presets: []wire.PresetSummary{{ID: "p1", Name: "Reviewer", Description: "reviews code"}},
		}
		cs := &fakeCloudSpace{spaceID: "space-A"}

		h := newHarness(t,
			turn{calls: []schema.ToolCall{call("c1", "Read", "{}")}, stop: "tool_calls"},
			turn{text: "run1 done", stop: "stop"},
		)
		h.system = "sys A"
		h.catalog = cat
		h.cloudSpace = cs
		h.spec = func(s *app.AttemptSpec) {
			s.Config.Selection.Skills = []string{"deploy"}
			s.Config.Selection.Groups = []string{"fs"} // Read reaches space:/ only with the file tools
		}
		h.tool("Agent", tool.Traits{ConcurrentSafe: tool.Yes, Defers: tool.DeferDelegation}, reply("ok"))
		h.tool("activate_skill", idem, reply("ok"))
		h.tool("Read", idem, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			// User edits skill description and adds a saved preset mid-run.
			cat.setSkills([]wire.SkillSummary{{Name: "deploy", Description: "v2 deploy"}})
			cat.setPresets([]wire.PresetSummary{
				{ID: "p1", Name: "Reviewer", Description: "reviews code"},
				{ID: "p2", Name: "Writer", Description: "writes docs"},
			})
			return reply("ok")(ctx, inv)
		})
		h.mustDrive(app.Ended)

		// Round 1 input contains initial Epoch env text (skills, agents, cloud space).
		r1Text := strings.Join(render(h.model.input(0)), "\n")
		for _, want := range []string{"system:sys A", "v1 deploy", "Reviewer", "space:/"} {
			if !strings.Contains(r1Text, want) {
				t.Fatalf("round 1 missing %q:\n%s", want, r1Text)
			}
		}
		// Round 2 input appends mid-run skill + preset Delta without breaking prefix.
		r2 := h.model.input(1)
		tail := r2[len(r2)-1].Content
		if !strings.Contains(tail, "v2 deploy") || !strings.Contains(tail, "Writer") {
			t.Fatalf("round 2 tail missing mid-run skill/preset delta: %q", tail)
		}

		// Run 2 switches Instructions only ("sys A" -> "sys B"): Parts must stay
		// nil (no redundant user text) and context_state must emit the new hash.
		h.system = "sys B"
		h.mem.Seed(msg.Node{ID: "u2", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("next")})
		h.model.turns = []turn{{text: "run2 done", stop: "stop"}}
		if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
			t.Fatalf("driveRun r2: %v", err)
		}
		r3 := h.model.input(2)
		if r3[0].Role != schema.System || r3[0].Content != "sys B" {
			t.Fatalf("run 2 system = %+v, want sys B", r3[0])
		}
		if r3[len(r3)-1].Content != "next" {
			t.Fatalf("SetInstructions-only delta emitted unexpected trailing message: %q", r3[len(r3)-1].Content)
		}
		if got := contextStateHashesOf(t, h, "rx1"); !slices.Equal(got, []string{wire.InstructionsHash("sys A")}) {
			t.Fatalf("rx1 context_state hashes = %v, want [sha256(sys A)]", got)
		}
		if got := contextStateHashesOf(t, h, "rx2"); !slices.Equal(got, []string{wire.InstructionsHash("sys B")}) {
			t.Fatalf("rx2 context_state hashes = %v, want [sha256(sys B)]", got)
		}

		// Run 3 moves to offline desktop (CloudSpace = nil), then Run 4 moves to
		// cloud B (space-B != space-A): must detect cross-deployment switch!
		h.cloudSpace = nil
		h.mem.Seed(msg.Node{ID: "u3", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("offline")})
		h.model.turns = []turn{{text: "offline done", stop: "stop"}}
		if _, err := h.driveRun(t.Context(), "r3", false); err != nil {
			t.Fatalf("driveRun r3: %v", err)
		}
		r4 := h.model.input(3)
		if !strings.Contains(r4[len(r4)-1].Content, "currently unavailable") {
			t.Fatalf("offline run missing unavailable cloud space delta: %q", r4[len(r4)-1].Content)
		}

		cs.set("space-B")
		h.cloudSpace = cs
		h.mem.Seed(msg.Node{ID: "u4", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("cloud B")})
		h.model.turns = []turn{{text: "cloud B done", stop: "stop"}}
		if _, err := h.driveRun(t.Context(), "r4", false); err != nil {
			t.Fatalf("driveRun r4: %v", err)
		}
		r5 := h.model.input(4)
		if !strings.Contains(r5[len(r5)-1].Content, "switched to a different File Space") {
			t.Fatalf("cloud B run missing switched cloud space delta: %q", r5[len(r5)-1].Content)
		}
	})
}

// TestCompactionRebakeAndCrashTakeover verifies that compaction summarization
// uses the OLD Epoch's tools/instructions, and that crashing right after
// CommitSegment before the new Epoch commits is cleanly recovered on takeover
// by opening a fresh compaction Epoch that drops summarized zombie tools while
// retaining visible tail tool calls and re-invoking EpochContributor once.
func TestCompactionRebakeAndCrashTakeover(t *testing.T) {
	t.Parallel()
	harnessesBoth(t, func(t *testing.T, newHarness harnessFactory) {
		ctx, cancel := context.WithCancelCause(t.Context())
		big := strings.Repeat("u", 30000)
		h := newHarness(t)
		seedPath(h, "u:"+big)
		h.system = "SYS"
		var epochCalls atomic.Int32
		h.epochContrib = []inject.EpochContributor{epochMemories{&epochCalls}}

		h.tool("zombie", idem, reply("z"))
		h.tool("bulk", idem, bulk(35000))

		// Round 1 calls bulk; meanwhile zombie is disabled (stays in E1 via scheme A).
		var summarized atomic.Bool
		m := &windowModel{
			window: 50000,
			replies: []turn{
				{calls: []schema.ToolCall{call("c1", "bulk", "{}")}, hook: func() { h.removeTool("zombie") }},
				{text: "after compact", stop: "stop"},
			},
			summaries: []turn{{text: "<summary>compact handoff</summary>", stop: "stop", hook: func() { summarized.Store(true) }}},
		}
		var purposes []string
		windowed(h, m, nil, &purposes)

		// Crash deterministically on the first writer Tx after CommitSegment
		// has persisted (CommitBoundary for E2), independent of CutTx retries.
		var crashed atomic.Bool
		h.db = hookTx(func(int) error {
			if !summarized.Load() || crashed.Load() {
				return nil
			}
			hist, err := h.mem.d.Stores.Conversation.ReadMessages(context.Background(), "b1")
			if err != nil {
				return err
			}
			if hist.Segment != nil && crashed.CompareAndSwap(false, true) {
				cancel(errGiveUp)
				return context.Canceled
			}
			return nil
		})
		if _, err := h.drive(ctx, false); !errors.Is(err, errGiveUp) {
			t.Fatalf("first attempt = %v, want errGiveUp after CommitSegment", err)
		}
		// Segment committed, no compaction Epoch yet.
		epochsBefore := 0
		for _, e := range h.mem.RawEntries() {
			if _, ok := e.Entry.(wire.ContextEpochEntry); ok {
				epochsBefore++
			}
		}
		if epochsBefore != 1 {
			t.Fatalf("epochs before takeover = %d, want 1", epochsBefore)
		}

		// Takeover attempt opens E2 (Reason: compaction) and drops zombie!
		h.db = nil
		h.mustDrive(app.Ended)

		var epochs []wire.ContextEpoch
		for _, e := range h.mem.RawEntries() {
			if ep, ok := e.Entry.(wire.ContextEpochEntry); ok {
				epochs = append(epochs, ep.ContextEpoch)
			}
		}
		if len(epochs) != 2 {
			t.Fatalf("epochs after takeover = %d, want 2", len(epochs))
		}
		if epochs[1].Reason != wire.EpochReasonCompaction || epochs[1].SegmentID == "" {
			t.Fatalf("second epoch = %+v, want compaction with non-empty SegmentID", epochs[1])
		}
		// Zombie tool was never called in nodes[keep:] and was removed from E2.
		for _, ref := range epochs[1].Tools {
			if ref.Name == "zombie" {
				t.Fatalf("compaction re-bake kept zombie tool: %+v", epochs[1].Tools)
			}
		}
		// Verify a subsequent run inside E2 does NOT invoke EpochContributor again.
		callsAfterE2 := epochCalls.Load()
		h.mem.Seed(msg.Node{ID: "u_post", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("follow up")})
		m.replies = []turn{{text: "done post", stop: "stop"}}
		if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
			t.Fatalf("driveRun r2: %v", err)
		}
		if epochCalls.Load() != callsAfterE2 {
			t.Fatalf("EpochContributor called on Delta/Noop run: before=%d after=%d", callsAfterE2, epochCalls.Load())
		}
	})
}

// TestCASImmutabilityAndCompatVersionAndPolicyRebake verifies that non-breaking
// tool description edits do not alter the active Epoch's compiled tool schema
// (CAS hash stays pinned), while a CompatVersion bump or custom RebakePolicy
// opens a new Epoch with the updated schema.
func TestCASImmutabilityAndCompatVersionAndPolicyRebake(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{text: "r1", stop: "stop"})
		h.toolWithDesc("read", "v1 description", tool.Traits{CompatVersion: 1, ConcurrentSafe: tool.Yes}, reply("ok"))
		h.mustDrive(app.Ended)
		if got := h.model.toolsAt(0)[0].Desc; got != "v1 description" {
			t.Fatalf("run 1 tool desc = %q, want v1 description", got)
		}

		// Rolling deploy tweaks description without bumping CompatVersion: CAS
		// keeps the active Epoch byte-identical.
		h.toolWithDesc("read", "v1 tweaked", tool.Traits{CompatVersion: 1, ConcurrentSafe: tool.Yes}, reply("ok"))
		h.mem.Seed(msg.Node{ID: "u2", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("second")})
		h.model.turns = []turn{{text: "r2", stop: "stop"}}
		if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
			t.Fatalf("driveRun r2: %v", err)
		}
		if got := h.model.toolsAt(1)[0].Desc; got != "v1 description" {
			t.Fatalf("run 2 tool desc = %q, want frozen CAS v1 description", got)
		}

		// Breaking schema upgrade bumps CompatVersion -> triggers compat_version Re-bake.
		h.toolWithDesc("read", "v2 breaking", tool.Traits{CompatVersion: 2, ConcurrentSafe: tool.Yes}, reply("ok"))
		h.mem.Seed(msg.Node{ID: "u3", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("third")})
		h.model.turns = []turn{{text: "r3", stop: "stop"}}
		if _, err := h.driveRun(t.Context(), "r3", false); err != nil {
			t.Fatalf("driveRun r3: %v", err)
		}
		if got := h.model.toolsAt(2)[0].Desc; got != "v2 breaking" {
			t.Fatalf("run 3 tool desc = %q, want v2 breaking after CompatVersion re-bake", got)
		}

		// Custom RebakePolicy triggers a policy Epoch on Run 4.
		var policyFired atomic.Bool
		h.rebake = func(domain.RebakeInput) (string, bool) {
			if policyFired.CompareAndSwap(false, true) {
				return "idle_ttl", true
			}
			return "", false
		}
		h.mem.Seed(msg.Node{ID: "u4", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("fourth")})
		h.model.turns = []turn{{text: "r4", stop: "stop"}}
		if _, err := h.driveRun(t.Context(), "r4", false); err != nil {
			t.Fatalf("driveRun r4: %v", err)
		}
		var reasons []string
		for _, e := range h.mem.RawEntries() {
			if ep, ok := e.Entry.(wire.ContextEpochEntry); ok {
				reasons = append(reasons, ep.Reason)
			}
		}
		wantReasons := []string{wire.EpochReasonInitial, wire.EpochReasonCompatVersion, "idle_ttl"}
		if !slices.Equal(reasons, wantReasons) {
			t.Fatalf("epoch reasons = %v, want %v", reasons, wantReasons)
		}
	})
}

// TestLegacyPreEpochCompactionSummaryRetainsTools verifies that compacting a
// legacy pre-Epoch branch (where the baseline Epoch is appended after cut)
// still supplies the baseline Epoch's Instructions and Tools to summarize(cut).
func TestLegacyPreEpochCompactionSummaryRetainsTools(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t)
		h.system = "LEGACY_SYS"
		h.tool("legacy_tool", idem, reply("ok"))
		seedPath(h,
			"u:first goal",
			"a:+legacy_tool",
			"t:legacy_tool:result",
			"a:intermediate reply",
			"u:second turn",
			"a:latest reply",
		)
		// Legacy pre-Epoch history: Drive appends legacy_baseline Epoch at the
		// tail, then overflows on Round 1 and summarizes nodes[:cut].
		h.model.turns = []turn{
			{err: overflow()},
			{text: "<summary>legacy summary</summary>", stop: "stop"},
			{text: "done", stop: "stop"},
		}
		h.mustDrive(app.Ended)

		// Call 1 is the compaction summary request over nodes[:cut].
		sumIn := h.model.input(1)
		if sumIn[0].Role != schema.System || sumIn[0].Content != "LEGACY_SYS" {
			t.Fatalf("legacy summary system = %+v, want LEGACY_SYS", sumIn[0])
		}
		if got := toolNames(h.model.toolsAt(1)); !slices.Equal(got, []string{"legacy_tool"}) {
			t.Fatalf("legacy summary tools = %v, want [legacy_tool]", got)
		}
	})
}

// TestDuplicateSkillActivationDedupInLoop verifies end-to-end duplicate
// activate_skill elision in the loop: same-round parallel duplicate calls elide
// the second commit under a.mu, subsequent identical calls elide, and an
// external SKILL.md body edit returns full new instructions.
func TestDuplicateSkillActivationDedupInLoop(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		var bodyMu sync.Mutex
		body := "<skill_content name=\"deploy\">\nStep 1: run build.\n</skill_content>"
		getBody := func() string {
			bodyMu.Lock()
			defer bodyMu.Unlock()
			return body
		}
		setBody := func(v string) {
			bodyMu.Lock()
			defer bodyMu.Unlock()
			body = v
		}

		h := newHarness(t,
			// Round 1: two identical activate_skill("deploy") calls in parallel.
			turn{calls: []schema.ToolCall{
				call("c1", "activate_skill", `{"name":"deploy"}`),
				call("c2", "activate_skill", `{"name":"deploy"}`),
			}, stop: "tool_calls"},
			// Round 2: another activate_skill("deploy") with unchanged body -> elided.
			turn{calls: []schema.ToolCall{
				call("c3", "activate_skill", `{"name":"deploy"}`),
			}, stop: "tool_calls", hook: func() {}},
			// Round 3: body edited externally before this call -> full new body returned.
			turn{calls: []schema.ToolCall{
				call("c4", "activate_skill", `{"name":"deploy"}`),
			}, stop: "tool_calls"},
			// Round 4: repeated call after edit -> elided again.
			turn{calls: []schema.ToolCall{
				call("c5", "activate_skill", `{"name":"deploy"}`),
			}, stop: "tool_calls"},
			turn{text: "all done", stop: "stop"},
		)
		h.spec = func(s *app.AttemptSpec) {
			s.Config.Selection.Skills = []string{"deploy"}
		}
		var calls atomic.Int32
		h.tool("activate_skill", idem, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			if calls.Add(1) == 4 {
				// Simulate external SKILL.md edit before c4 returns.
				setBody("<skill_content name=\"deploy\">\nStep 1: run tests first.\n</skill_content>")
			}
			return reply(getBody())(ctx, inv)
		})
		h.mustDrive(app.Ended)

		byCall := map[string]string{}
		for _, n := range h.mem.Nodes() {
			if n.Msg.Role == schema.Tool {
				byCall[n.Msg.ToolCallID] = n.Msg.Content
			}
		}
		const wantElided = `Skill "deploy" is already loaded above; instructions unchanged.`
		const wantV1 = "<skill_content name=\"deploy\">\nStep 1: run build.\n</skill_content>"
		const wantV2 = "<skill_content name=\"deploy\">\nStep 1: run tests first.\n</skill_content>"

		// Between parallel c1 and c2, exactly one got full v1 and the other was elided.
		c1, c2 := byCall["c1"], byCall["c2"]
		if !((c1 == wantV1 && c2 == wantElided) || (c2 == wantV1 && c1 == wantElided)) {
			t.Fatalf("parallel duplicate calls: c1=%q c2=%q, want one full v1 and one elided", c1, c2)
		}
		if byCall["c3"] != wantElided {
			t.Fatalf("c3 = %q, want %q", byCall["c3"], wantElided)
		}
		if byCall["c4"] != wantV2 {
			t.Fatalf("c4 after external edit = %q, want full v2 %q", byCall["c4"], wantV2)
		}
		if byCall["c5"] != wantElided {
			t.Fatalf("c5 after v2 = %q, want %q", byCall["c5"], wantElided)
		}
	})
}

// TestCompactionSkillRecoveryAndPostCompactionDedupInLoop verifies real
// post-compaction skill recovery in ContextEpoch (recency order, keep-tail
// skip, per-skill 5K-token truncation, revoked/deleted exclusion, multi-compaction
// survival) and all post-compaction duplicate activation dedup branches.
func TestCompactionSkillRecoveryAndPostCompactionDedupInLoop(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		deployContent := "<skill_content name=\"deploy\">\nDeploy safely.\n</skill_content>"
		bigContent := "<skill_content name=\"big-skill\">\n" + strings.Repeat("B", 22000) + "\n</skill_content>"
		revokedContent := "<skill_content name=\"revoked\">\nOld secret.\n</skill_content>"
		deletedContent := "<skill_content name=\"deleted\">\nGone soon.\n</skill_content>"
		tailContentV1 := "<skill_content name=\"in-tail\">\nTail v1.\n</skill_content>"
		tailContentV2 := "<skill_content name=\"in-tail\">\nTail v2.\n</skill_content>"

		cat := &fakeLiveCatalog{
			skills: []wire.SkillSummary{
				{Name: "deploy", Description: "deploy"},
				{Name: "big-skill", Description: "big"},
				{Name: "revoked", Description: "revoked"},
				{Name: "deleted", Description: "deleted"},
				{Name: "in-tail", Description: "in-tail"},
			},
		}
		cat.setLoadedSkill("deploy", "/skills/deploy", deployContent)
		cat.setLoadedSkill("big-skill", "/skills/big-skill", bigContent)
		cat.setLoadedSkill("revoked", "/skills/revoked", revokedContent)
		cat.setLoadedSkill("deleted", "/skills/deleted", deletedContent)
		cat.setLoadedSkill("in-tail", "/skills/in-tail", tailContentV1)

		var selMu sync.Mutex
		selectedSkills := []string{"deploy", "big-skill", "revoked", "deleted", "in-tail"}
		setSelected := func(list []string) {
			selMu.Lock()
			defer selMu.Unlock()
			selectedSkills = slices.Clone(list)
		}

		// Run 1 activates all five skills in distinct rounds so recency order
		// is deterministic: in-tail (oldest), revoked, deleted, big-skill, deploy (newest).
		h := newHarness(t,
			turn{calls: []schema.ToolCall{call("c_tail1", "activate_skill", `{"name":"in-tail"}`)}, stop: "tool_calls"},
			turn{calls: []schema.ToolCall{call("c_rev", "activate_skill", `{"name":"revoked"}`)}, stop: "tool_calls"},
			turn{calls: []schema.ToolCall{call("c_del", "activate_skill", `{"name":"deleted"}`)}, stop: "tool_calls"},
			turn{calls: []schema.ToolCall{call("c_big", "activate_skill", `{"name":"big-skill"}`)}, stop: "tool_calls"},
			turn{calls: []schema.ToolCall{call("c_dep", "activate_skill", `{"name":"deploy"}`)}, stop: "tool_calls"},
			turn{text: "run1 done", stop: "stop"},
		)
		h.catalog = cat
		h.spec = func(s *app.AttemptSpec) {
			selMu.Lock()
			s.Config.Selection.Skills = slices.Clone(selectedSkills)
			selMu.Unlock()
		}
		h.tool("activate_skill", idem, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			name := domain.ParseSkillCallName(inv.Args)
			content, ok, err := cat.lookupSkill(inv.Selection.Skills, name)
			if err != nil {
				return toolrt.ErrorOutcome(err), nil
			}
			if !ok {
				return toolrt.ErrorOutcome(errors.New("unknown skill")), nil
			}
			return reply(content)(ctx, inv)
		})
		h.mustDrive(app.Ended)

		// Before Run 2: revoke "revoked" from Selection.Skills, delete "deleted"
		// from disk/catalog, and update "in-tail" to v2 so calling it in Run 2
		// puts its exact live v2 body in the kept tail!
		setSelected([]string{"deploy", "big-skill", "deleted", "in-tail"})
		cat.deleteLoadedSkill("deleted")
		cat.setLoadedSkill("in-tail", "/skills/in-tail", tailContentV2)
		cat.setSkills([]wire.SkillSummary{
			{Name: "deploy", Description: "deploy"},
			{Name: "big-skill", Description: "big"},
			{Name: "in-tail", Description: "in-tail"},
		})

		// Run 2: Round 1 loads in-tail v2 (which stays in the kept tail when
		// Round 2 overflows!), Round 2 overflows -> Compaction #1 -> E2 opens ->
		// Round 3 re-invokes deploy (Match 2) and big-skill (Match 3) ->
		// Round 4 re-invokes big-skill again (Match 1) -> finishes.
		h.mem.Seed(msg.Node{ID: "u2", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("keep going")})
		h.model.turns = []turn{
			{calls: []schema.ToolCall{call("c_tail2", "activate_skill", `{"name":"in-tail"}`)}, stop: "tool_calls"},
			{err: overflow()},
			{text: "<summary>summary 1</summary>", stop: "stop"},
			{calls: []schema.ToolCall{
				call("c_dep2", "activate_skill", `{"name":"deploy"}`),
				call("c_big2", "activate_skill", `{"name":"big-skill"}`),
			}, stop: "tool_calls"},
			{calls: []schema.ToolCall{call("c_big3", "activate_skill", `{"name":"big-skill"}`)}, stop: "tool_calls"},
			{text: "run2 done", stop: "stop"},
		}
		if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
			t.Fatalf("driveRun r2: %v", err)
		}

		// Inspect compaction Epoch E2.
		var epochs []wire.ContextEpochEntry
		for _, e := range h.mem.RawEntries() {
			if ep, ok := e.Entry.(wire.ContextEpochEntry); ok {
				epochs = append(epochs, ep)
			}
		}
		if len(epochs) != 2 {
			t.Fatalf("epochs after compaction #1 = %d, want 2", len(epochs))
		}
		e2 := epochs[1].ContextEpoch
		if e2.Reason != wire.EpochReasonCompaction {
			t.Fatalf("E2 reason = %q, want compaction", e2.Reason)
		}
		// Recovered order: deploy (newest compacted not in tail) then big-skill;
		// in-tail was re-invoked in kept tail so it sorts first in LoadSkills
		// before PlanRecoveredSkills skips it because exact v2 is already in tail;
		// revoked and deleted excluded.
		if batches := cat.loadCallBatches(); len(batches) != 1 || !slices.Equal(batches[0], []string{"in-tail", "deploy", "big-skill", "deleted", "revoked"}) {
			t.Fatalf("LoadSkills batches after compaction #1 = %v, want single batch [in-tail deploy big-skill deleted revoked]", batches)
		}
		wantE2 := []wire.RecoveredSkill{
			{Name: "deploy", ContentHash: wire.SkillContentHash(deployContent), Truncated: false},
			{Name: "big-skill", ContentHash: "", Truncated: true},
		}
		if !slices.Equal(e2.RecoveredSkills, wantE2) {
			t.Fatalf("E2.RecoveredSkills = %+v, want %+v", e2.RecoveredSkills, wantE2)
		}
		e2Text := epochs[1].Text
		for _, want := range []string{"NOT a new skill invocation", "### Skill: deploy\nPath: /skills/deploy", "### Skill: big-skill\nPath: /skills/big-skill"} {
			if !strings.Contains(e2Text, want) {
				t.Fatalf("E2 prose missing %q:\n%s", want, e2Text)
			}
		}
		for _, forbidden := range []string{"Old secret.", "Gone soon.", "### Skill: in-tail"} {
			if strings.Contains(e2Text, forbidden) {
				t.Fatalf("E2 prose leaked %q:\n%s", forbidden, e2Text)
			}
		}

		// Verify post-compaction duplicate activation dedup results!
		byCall := map[string]string{}
		for _, n := range h.mem.Nodes() {
			if n.Msg.Role == schema.Tool {
				byCall[n.Msg.ToolCallID] = n.Msg.Content
			}
		}
		wantDeployMatch2 := `Skill "deploy" was loaded earlier (see the recovered-skills reminder above); this is a NEW invocation — follow those instructions now, including any setup steps.`
		if byCall["c_dep2"] != wantDeployMatch2 {
			t.Fatalf("c_dep2 = %q, want Match 2 %q", byCall["c_dep2"], wantDeployMatch2)
		}
		wantBigMatch3 := `(Re-invocation of "big-skill" — the previously loaded copy was truncated by compaction; the full instructions follow.)` + "\n\n" + bigContent
		if byCall["c_big2"] != wantBigMatch3 {
			t.Fatalf("c_big2 len=%d prefix=%q, want Match 3 full content", len(byCall["c_big2"]), byCall["c_big2"][:min(120, len(byCall["c_big2"]))])
		}
		wantBigMatch1 := `Skill "big-skill" is already loaded above; instructions unchanged.`
		if byCall["c_big3"] != wantBigMatch1 {
			t.Fatalf("c_big3 = %q, want Match 1 %q", byCall["c_big3"], wantBigMatch1)
		}

		// Run 3 triggers Compaction #2: skills from before Compaction #1 must
		// survive into Epoch E3!
		h.mem.Seed(msg.Node{ID: "u3", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("compact again")})
		h.model.turns = []turn{
			{err: overflow()},
			{text: "<summary>summary 2</summary>", stop: "stop"},
			{text: "run3 done", stop: "stop"},
		}
		if _, err := h.driveRun(t.Context(), "r3", false); err != nil {
			t.Fatalf("driveRun r3: %v", err)
		}
		var epochs3 []wire.ContextEpoch
		for _, e := range h.mem.RawEntries() {
			if ep, ok := e.Entry.(wire.ContextEpochEntry); ok {
				epochs3 = append(epochs3, ep.ContextEpoch)
			}
		}
		if len(epochs3) != 3 {
			t.Fatalf("epochs after compaction #2 = %d, want 3", len(epochs3))
		}
		e3Names := make([]string, len(epochs3[2].RecoveredSkills))
		for i, rs := range epochs3[2].RecoveredSkills {
			e3Names[i] = rs.Name
		}
		// Most recent before Compaction #2: big-skill (c_big3), deploy (c_dep2), in-tail (c_tail2).
		if !slices.Equal(e3Names, []string{"big-skill", "deploy", "in-tail"}) {
			t.Fatalf("E3 recovered skills = %v, want [big-skill deploy in-tail] in true recency order", e3Names)
		}
		if batches := cat.loadCallBatches(); len(batches) != 2 {
			t.Fatalf("LoadSkills batch count after compaction #2 = %d, want 2", len(batches))
		}
	})
}

// lockedLog is a log sink the driver may write to from several goroutines.
type lockedLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// A skill listing that fails at a round boundary is logged and the run goes
// on with the skill catalog already folded into its context: the failed read
// writes no Delta, and the next listing that succeeds diffs as usual.
func TestSkillListingFailureKeepsFoldedCatalog(t *testing.T) {
	t.Parallel()
	listErr := errors.New("skill store unavailable")
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		t.Run("mid run", func(t *testing.T) {
			t.Parallel()
			cat := &fakeLiveCatalog{skills: []wire.SkillSummary{{Name: "deploy", Description: "v1 deploy"}}}
			logs := &lockedLog{}
			h := newHarness(t,
				turn{calls: []schema.ToolCall{call("c1", "lookup", "{}")}, stop: "tool_calls"},
				turn{text: "run1 done", stop: "stop"},
			)
			h.catalog = cat
			h.log = slog.New(slog.NewTextHandler(logs, nil))
			h.spec = func(s *app.AttemptSpec) { s.Config.Selection.Skills = []string{"deploy"} }
			h.tool("activate_skill", idem, reply("ok"))
			h.tool("lookup", idem, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
				cat.setSkills([]wire.SkillSummary{{Name: "deploy", Description: "v2 deploy"}})
				cat.setListErr(listErr)
				return reply("ok")(ctx, inv)
			})
			h.mustDrive(app.Ended)

			r2 := strings.Join(render(h.model.input(1)), "\n")
			if !strings.Contains(r2, "v1 deploy") || strings.Contains(r2, "v2 deploy") || strings.Contains(r2, "Skills removed") {
				t.Fatalf("round 2 after a failed listing must keep the folded catalog:\n%s", r2)
			}
			if slices.ContainsFunc(h.mem.RawEntries(), func(e wire.PathEntry) bool {
				_, ok := wire.ContextDeltaOf(e.Entry)
				return ok
			}) {
				t.Fatal("failed listing committed a ContextDelta entry")
			}
			if got := logs.String(); !strings.Contains(got, "list skills failed") || !strings.Contains(got, listErr.Error()) {
				t.Fatalf("listing failure not logged: %q", got)
			}

			cat.setListErr(nil)
			h.mem.Seed(msg.Node{ID: "u2", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("next")})
			h.model.turns = []turn{{text: "run2 done", stop: "stop"}}
			if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
				t.Fatalf("driveRun r2: %v", err)
			}
			if r3 := strings.Join(render(h.model.input(2)), "\n"); !strings.Contains(r3, "v2 deploy") {
				t.Fatalf("listing that succeeds again must diff the catalog:\n%s", r3)
			}
		})
		t.Run("narrowed selection", func(t *testing.T) {
			t.Parallel()
			cat := &fakeLiveCatalog{skills: []wire.SkillSummary{
				{Name: "deploy", Description: "v1 deploy"}, {Name: "review", Description: "v1 review"},
			}}
			h := newHarness(t, turn{text: "run1 done", stop: "stop"})
			h.catalog = cat
			h.log = slog.New(slog.NewTextHandler(io.Discard, nil))
			h.spec = func(s *app.AttemptSpec) { s.Config.Selection.Skills = []string{"deploy", "review"} }
			h.tool("activate_skill", idem, reply("ok"))
			h.mustDrive(app.Ended)

			cat.setListErr(listErr)
			h.spec = func(s *app.AttemptSpec) { s.Config.Selection.Skills = []string{"deploy"} }
			h.mem.Seed(msg.Node{ID: "u2", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("next")})
			h.model.turns = []turn{{text: "run2 done", stop: "stop"}}
			if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
				t.Fatalf("driveRun r2: %v", err)
			}
			if r2 := strings.Join(render(h.model.input(1)), "\n"); !strings.Contains(r2, "Skills removed (no longer available): review.") {
				t.Fatalf("a failed listing must still drop the skills this run did not select, and only those:\n%s", r2)
			}
		})
		t.Run("first boundary", func(t *testing.T) {
			t.Parallel()
			cat := &fakeLiveCatalog{skills: []wire.SkillSummary{{Name: "deploy", Description: "v1 deploy"}}, listErr: listErr}
			h := newHarness(t, turn{text: "done", stop: "stop"})
			h.catalog = cat
			h.log = slog.New(slog.NewTextHandler(io.Discard, nil))
			h.spec = func(s *app.AttemptSpec) { s.Config.Selection.Skills = []string{"deploy"} }
			h.tool("activate_skill", idem, reply("ok"))
			h.mustDrive(app.Ended)

			if r1 := strings.Join(render(h.model.input(0)), "\n"); strings.Contains(r1, "v1 deploy") {
				t.Fatalf("round 1 shows a catalog the failed listing never read:\n%s", r1)
			}
			for _, e := range h.mem.RawEntries() {
				if ep, ok := e.Entry.(wire.ContextEpochEntry); ok && len(ep.Env.Skills) != 0 {
					t.Fatalf("epoch skills = %+v, want none", ep.Env.Skills)
				}
			}
		})
	})
}

// A rebake in a segment whose skills the store fails to load waits: the
// current epoch, which carries the recovered skill, stays and the request
// still shows its body; once the store answers the rebake commits with
// the skill. Both a policy rebake and the upgrade of an epoch an earlier
// server opened wait this way.
func TestRebakeWaitsForCompactedSkills(t *testing.T) {
	t.Parallel()
	loadErr := errors.New("skill store unavailable")
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		for _, tc := range []struct {
			name   string
			reason string
		}{
			{"policy", "idle_ttl"},
			{"older layout", wire.EpochReasonLayoutUpgrade},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				content := "<skill_content name=\"deploy\">\nDeploy safely.\n</skill_content>"
				cat := &fakeLiveCatalog{skills: []wire.SkillSummary{{Name: "deploy", Description: "deploy"}}}
				cat.setLoadedSkill("deploy", "/skills/deploy", content)
				h := newHarness(t,
					turn{calls: []schema.ToolCall{call("c1", "activate_skill", `{"name":"deploy"}`)}, stop: "tool_calls"},
					turn{text: "run1 done", stop: "stop"},
				)
				h.catalog = cat
				h.log = slog.New(slog.NewTextHandler(io.Discard, nil))
				h.spec = func(s *app.AttemptSpec) { s.Config.Selection.Skills = []string{"deploy"} }
				h.tool("activate_skill", idem, reply(content))
				h.mustDrive(app.Ended)

				drive := func(run kernel.RunID, turns ...turn) {
					t.Helper()
					h.mem.Seed(msg.Node{ID: kernel.NodeID("u_" + run), Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("go on")})
					h.model.turns = turns
					if _, err := h.driveRun(t.Context(), run, false); err != nil {
						t.Fatalf("driveRun %s: %v", run, err)
					}
				}
				epochs := func() []wire.ContextEpochEntry {
					var out []wire.ContextEpochEntry
					for _, e := range h.mem.RawEntries() {
						if ep, ok := e.Entry.(wire.ContextEpochEntry); ok {
							out = append(out, ep)
						}
					}
					return out
				}
				drive("r2", turn{err: overflow()}, turn{text: "<summary>sum</summary>", stop: "stop"}, turn{text: "run2 done", stop: "stop"})
				compacted := epochs()[len(epochs())-1]
				if compacted.Reason != wire.EpochReasonCompaction || len(compacted.RecoveredSkills) != 1 {
					t.Fatalf("compaction epoch = %+v, want one recovered skill", compacted.ContextEpoch)
				}

				var fire atomic.Bool
				if tc.reason == wire.EpochReasonLayoutUpgrade {
					older := compacted
					older.Layout = 0
					seedEntries(t, h, nil, older)
				} else {
					fire.Store(true)
					h.rebake = func(domain.RebakeInput) (string, bool) { return tc.reason, fire.Load() }
				}
				cat.setLoadErr("deploy", loadErr)
				before := len(epochs())
				drive("r3", turn{text: "run3 done", stop: "stop"})
				if got := len(epochs()); got != before {
					t.Fatalf("a rebake on a failed skill load committed %d epochs", got-before)
				}
				if last := h.model.input(h.model.calls() - 1); !hasContent(last, "Deploy safely.") {
					t.Fatalf("request while the rebake waits lost the skill: %v", render(last))
				}

				cat.setLoadedSkill("deploy", "/skills/deploy", content)
				drive("r4", turn{text: "run4 done", stop: "stop"})
				fire.Store(false)
				got := epochs()
				if len(got) != before+1 {
					t.Fatalf("epochs after the store answers = %d, want %d", len(got), before+1)
				}
				healed := got[len(got)-1]
				if healed.Reason != tc.reason || len(healed.RecoveredSkills) != 1 || !strings.Contains(healed.Text, "Deploy safely.") {
					t.Fatalf("rebake once the store answers = %+v, want %s with the skill", healed.ContextEpoch, tc.reason)
				}
				if last := h.model.input(h.model.calls() - 1); !hasContent(last, "Deploy safely.") {
					t.Fatalf("request after the rebake lost the skill: %v", render(last))
				}
			})
		}
	})
}
