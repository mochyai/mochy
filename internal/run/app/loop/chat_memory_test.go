package loop_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

const pinnedMemory = "pinned memory fact"

// sectionMemory records what each epoch was opened for and answers with
// one memory fragment.
type sectionMemory struct {
	mu       sync.Mutex
	sections [][]string
	readOnly []bool
}

func (s *sectionMemory) EpochEnabled(_ context.Context, _ store.Snapshot, req app.EpochScopeReq) (app.EpochScopeState, error) {
	readOnly := !slices.Contains(req.Tools, toolsdomain.ToolWrite) && !slices.Contains(req.Tools, toolsdomain.ToolEdit)
	return app.EpochScopeState{Enabled: true, ReadOnly: readOnly}, nil
}

func (s *sectionMemory) ContributeEpoch(_ context.Context, r app.EpochReq) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sections = append(s.sections, slices.Clone(r.MemorySections))
	s.readOnly = append(s.readOnly, r.MemoryReadOnly)
	return []string{pinnedMemory}, nil
}

func (s *sectionMemory) AnchorEpochTx(context.Context, store.Tx, app.EpochAnchorReq) (bool, error) {
	return true, nil
}

func (s *sectionMemory) epochs() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.sections)
}

// memoryHarness is a harness whose runs load memory sections through mem,
// with the scope re-bake policy wired, every call answered by m. mode and
// sections set each later run's config.
func memoryHarness(t *testing.T, newHarness harnessFactory, mem *sectionMemory, m *windowModel, mode *string, sections *[]string) *harness {
	h := newHarness(t)
	h.system = "SYS"
	h.epochContrib = []app.EpochContributor{mem}
	h.rebake = domain.ScopeRebakePolicy
	var purposes []string
	windowed(h, m, nil, &purposes)
	h.spec = func(s *app.AttemptSpec) {
		s.Config.Mode, s.Config.MemorySections = *mode, *sections
	}
	return h
}

func (s *sectionMemory) readOnlyTiers() []bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.readOnly)
}

func epochCount(h *harness) int {
	n := 0
	for _, e := range h.mem.RawEntries() {
		if _, ok := e.Entry.(wire.ContextEpochEntry); ok {
			n++
		}
	}
	return n
}

func userTurn(h *harness, id, text string) {
	h.mem.Seed(msg.Node{ID: kernel.NodeID(id), Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage(text)})
}

func lastRequest(t *testing.T, m *windowModel) []*schema.Message {
	t.Helper()
	all := m.requests()
	if len(all) == 0 {
		t.Fatal("no request sent")
	}
	return all[len(all)-1]
}

// An agent run loads its sections' memory; a chat run of the same branch
// sends none and opens no new epoch, nor does the switch back, whose
// request carries the memory again. The epoch's memory stays out of chat
// requests when the deployment no longer contributes memory.
func TestChatRequestsCarryNoMemory(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		mem := &sectionMemory{}
		m := &windowModel{window: 1_000_000}
		mode, sections := wire.ModeAgent, []string{"work"}
		h := memoryHarness(t, newHarness, mem, m, &mode, &sections)

		h.mem.AddInput("go", 1)
		if _, err := h.driveRun(t.Context(), "r1", false); err != nil {
			t.Fatal(err)
		}
		if !hasContent(lastRequest(t, m), pinnedMemory) {
			t.Fatalf("agent request without memory: %v", short(lastRequest(t, m)))
		}
		if got := mem.epochs(); len(got) != 1 || !slices.Equal(got[0], []string{"work"}) {
			t.Fatalf("epochs opened for %v, want [[work]]", got)
		}

		mode, sections = wire.ModeChat, nil
		userTurn(h, "u-chat", "as a chat")
		if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
			t.Fatal(err)
		}
		if req := lastRequest(t, m); hasContent(req, pinnedMemory) || !hasContent(req, "as a chat") {
			t.Fatalf("chat request = %v", short(req))
		}

		mode, sections = wire.ModeAgent, []string{"work"}
		userTurn(h, "u-agent", "as the agent")
		if _, err := h.driveRun(t.Context(), "r3", false); err != nil {
			t.Fatal(err)
		}
		if !hasContent(lastRequest(t, m), pinnedMemory) {
			t.Fatalf("memory missing after switching back: %v", short(lastRequest(t, m)))
		}
		if n := epochCount(h); n != 1 || len(mem.epochs()) != 1 {
			t.Fatalf("switching modes opened epochs: %d stored, %d asked", n, len(mem.epochs()))
		}

		h.epochContrib, h.rebake = nil, nil
		mode, sections = wire.ModeChat, nil
		userTurn(h, "u-off", "memory off now")
		if _, err := h.driveRun(t.Context(), "r4", false); err != nil {
			t.Fatal(err)
		}
		if hasContent(lastRequest(t, m), pinnedMemory) {
			t.Fatalf("chat request shows the older epoch's memory: %v", short(lastRequest(t, m)))
		}
	})
}

// An agent without file-writing tools opens its epoch with the read-only
// memory guide; a chat run keeps that epoch; the agent gaining Write opens
// a new epoch with the writable guide.
func TestMemoryGuideFollowsTheAgentsFileTools(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		mem := &sectionMemory{}
		m := &windowModel{window: 1_000_000}
		mode, sections := wire.ModeAgent, []string{"work"}
		h := memoryHarness(t, newHarness, mem, m, &mode, &sections)
		h.mem.AddInput("go", 1)
		if _, err := h.driveRun(t.Context(), "r1", false); err != nil {
			t.Fatal(err)
		}
		mode = wire.ModeChat
		userTurn(h, "u-chat", "as a chat")
		if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
			t.Fatal(err)
		}
		mode = wire.ModeAgent
		h.tool(toolsdomain.ToolWrite, idem, reply("written"))
		userTurn(h, "u-write", "with Write")
		if _, err := h.driveRun(t.Context(), "r3", false); err != nil {
			t.Fatal(err)
		}
		if got := mem.readOnlyTiers(); !slices.Equal(got, []bool{true, false}) {
			t.Fatalf("epochs opened read-only %v, want [true false]", got)
		}
	})
}

// The agent's sections changing on the branch opens a new epoch for them;
// the same set in another order does not.
func TestAnotherSectionSetRebakes(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		mem := &sectionMemory{}
		m := &windowModel{window: 1_000_000}
		mode, sections := wire.ModeAgent, []string{"work", "home"}
		h := memoryHarness(t, newHarness, mem, m, &mode, &sections)
		h.mem.AddInput("go", 1)
		if _, err := h.driveRun(t.Context(), "r1", false); err != nil {
			t.Fatal(err)
		}
		sections = []string{"home", "work"}
		userTurn(h, "u2", "reordered")
		if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
			t.Fatal(err)
		}
		sections = []string{"home"}
		userTurn(h, "u3", "another agent")
		if _, err := h.driveRun(t.Context(), "r3", false); err != nil {
			t.Fatal(err)
		}
		var reasons []string
		for _, e := range h.mem.RawEntries() {
			if ep, ok := e.Entry.(wire.ContextEpochEntry); ok {
				reasons = append(reasons, ep.Reason)
			}
		}
		if !slices.Equal(reasons, []string{wire.EpochReasonInitial, "memory_scope_changed"}) {
			t.Fatalf("epoch reasons = %v", reasons)
		}
		if got := mem.epochs(); len(got) != 2 || !slices.Equal(got[1], []string{"home"}) {
			t.Fatalf("epochs opened for %v", got)
		}
	})
}

// A chat run's summary requests carry no memory, whether the run compacts
// on its own (proactive) or is a manual compaction under chat settings;
// the epoch the compaction opens keeps the branch's sections.
func TestChatSummaryRequestsCarryNoMemory(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		for _, manual := range []bool{false, true} {
			name := "proactive"
			if manual {
				name = "manual"
			}
			t.Run(name, func(t *testing.T) {
				mem := &sectionMemory{}
				m := &windowModel{window: 1_000_000}
				mode, sections := wire.ModeAgent, []string{"work"}
				h := memoryHarness(t, newHarness, mem, m, &mode, &sections)
				h.mem.AddInput("go", 1)
				if _, err := h.driveRun(t.Context(), "r1", false); err != nil {
					t.Fatal(err)
				}
				h.mem.Seed(msg.Node{ID: "a-used", Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r0"},
					Usage: &wire.TokenUsage{Input: 1000, Output: 100}}, Msg: schema.AssistantMessage("earlier answer", nil)})
				userTurn(h, "u2", "turn two "+strings.Repeat("q", 400))
				mode, sections = wire.ModeChat, nil
				h.spec = func(s *app.AttemptSpec) {
					s.Config.Mode, s.Config.MemorySections = mode, sections
					if manual {
						s.Kind, s.CompactOnly = "compact", true
					} else {
						s.Config.CompactionThreshold = 50
					}
				}
				if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
					t.Fatal(err)
				}
				sums := m.summaryRequests()
				if len(sums) == 0 {
					t.Fatal("no summary request sent")
				}
				for _, s := range sums {
					if hasContent(s, pinnedMemory) {
						t.Fatalf("chat summary request carries memory: %v", short(s))
					}
				}
				for _, req := range m.requests()[1:] {
					if hasContent(req, pinnedMemory) {
						t.Fatalf("chat request carries memory: %v", short(req))
					}
				}
				for _, got := range mem.epochs() {
					if !slices.Equal(got, []string{"work"}) {
						t.Fatalf("epochs opened for %v, want the branch's [work]", mem.epochs())
					}
				}
			})
		}
	})
}

// gatedMemory implements app.EpochContributor to exercise per-owner memory
// enable/disable toggling, gate query errors, and transient load errors.
type gatedMemory struct {
	mu           sync.Mutex
	enabled      bool
	enabledErr   error
	contribErr   error
	calls        int
	gateVerified []bool
	reqs         []app.EpochReq
}

func (g *gatedMemory) EpochEnabled(_ context.Context, _ store.Snapshot, req app.EpochScopeReq) (app.EpochScopeState, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.enabledErr != nil {
		return app.EpochScopeState{}, g.enabledErr
	}
	if !g.enabled {
		return app.EpochScopeState{}, nil
	}
	readOnly := !slices.Contains(req.Tools, toolsdomain.ToolWrite) && !slices.Contains(req.Tools, toolsdomain.ToolEdit)
	return app.EpochScopeState{Enabled: true, ReadOnly: readOnly}, nil
}

func (g *gatedMemory) ContributeEpoch(_ context.Context, r app.EpochReq) ([]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls++
	g.gateVerified = append(g.gateVerified, r.GateVerified)
	g.reqs = append(g.reqs, r)
	if g.contribErr != nil {
		return nil, g.contribErr
	}
	if !g.enabled {
		return nil, nil
	}
	return []string{pinnedMemory}, nil
}

func (g *gatedMemory) AnchorEpochTx(context.Context, store.Tx, app.EpochAnchorReq) (bool, error) {
	return true, nil
}

func (g *gatedMemory) setEnabled(on bool) {
	g.mu.Lock()
	g.enabled = on
	g.mu.Unlock()
}

func (g *gatedMemory) setEnabledErr(err error) {
	g.mu.Lock()
	g.enabledErr = err
	g.mu.Unlock()
}

func (g *gatedMemory) setContribErr(err error) {
	g.mu.Lock()
	g.contribErr = err
	g.mu.Unlock()
}

func (g *gatedMemory) contribCalls() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls
}

func (g *gatedMemory) verifiedFlags() []bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.gateVerified)
}

// When EpochGate reports disabled, ContributeEpoch is skipped and switching
// file-writing tools or preset MemorySections opens zero extra Epochs; toggling
// the gate on rebakes and injects memory; toggling it off rebakes and drops it.
func TestEpochGateSkipsRebakeWhenMemoryOffAndRebakesOnToggle(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		gate := &gatedMemory{enabled: false}
		m := &windowModel{window: 1_000_000}
		mode, sections := wire.ModeAgent, []string(nil)
		h := newHarness(t)
		h.system = "SYS"
		h.epochContrib = []app.EpochContributor{gate}
		h.rebake = domain.ScopeRebakePolicy
		var purposes []string
		windowed(h, m, nil, &purposes)
		h.spec = func(s *app.AttemptSpec) {
			s.Config.Mode, s.Config.MemorySections = mode, sections
		}

		// Turn 1: memory off, read-only (no Write/Edit) -> 1 Epoch, 0 ContributeEpoch calls.
		h.mem.AddInput("turn 1", 1)
		if _, err := h.driveRun(t.Context(), "r1", false); err != nil {
			t.Fatal(err)
		}
		if epochCount(h) != 1 || gate.contribCalls() != 0 {
			t.Fatalf("turn 1 memory off: epochs=%d calls=%d, want 1, 0", epochCount(h), gate.contribCalls())
		}
		if hasContent(lastRequest(t, m), pinnedMemory) {
			t.Fatalf("turn 1 memory off leaked memory: %v", short(lastRequest(t, m)))
		}

		// Turn 2: memory still off, add Write tool and sections -> no rebake!
		h.tool(toolsdomain.ToolWrite, idem, reply("ok"))
		sections = []string{"work"}
		userTurn(h, "u2", "turn 2 writable")
		if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
			t.Fatal(err)
		}
		if epochCount(h) != 1 || gate.contribCalls() != 0 {
			t.Fatalf("turn 2 memory off preset switch: epochs=%d calls=%d, want 1, 0", epochCount(h), gate.contribCalls())
		}

		// Turn 3: enable memory -> rebakes once and injects memory.
		gate.setEnabled(true)
		userTurn(h, "u3", "turn 3 memory on")
		if _, err := h.driveRun(t.Context(), "r3", false); err != nil {
			t.Fatal(err)
		}
		if epochCount(h) != 2 || gate.contribCalls() != 1 {
			t.Fatalf("turn 3 memory on: epochs=%d calls=%d, want 2, 1", epochCount(h), gate.contribCalls())
		}
		if !hasContent(lastRequest(t, m), pinnedMemory) {
			t.Fatalf("turn 3 memory on missing memory: %v", short(lastRequest(t, m)))
		}

		// Turn 4: disable memory -> rebakes once and drops memory without calling ContributeEpoch.
		gate.setEnabled(false)
		userTurn(h, "u4", "turn 4 memory off again")
		if _, err := h.driveRun(t.Context(), "r4", false); err != nil {
			t.Fatal(err)
		}
		if epochCount(h) != 3 || gate.contribCalls() != 1 {
			t.Fatalf("turn 4 memory off: epochs=%d calls=%d, want 3, 1", epochCount(h), gate.contribCalls())
		}
		if hasContent(lastRequest(t, m), pinnedMemory) {
			t.Fatalf("turn 4 memory off still carried memory: %v", short(lastRequest(t, m)))
		}
		if got := gate.verifiedFlags(); !slices.Equal(got, []bool{true}) {
			t.Fatalf("GateVerified flags = %v, want [true]", got)
		}
	})
}

// Disabling memory while a tool executes during an Agent run takes effect on
// the very next model call inside the same attempt instead of leaking the old
// Epoch's memory until the run ends.
func TestEpochGateDetectsMidRunToggleWithinSameAttempt(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		gate := &gatedMemory{enabled: true}
		h := newHarness(t,
			turn{calls: []schema.ToolCall{call("c1", "toggle", `{}`)}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"},
		)
		h.system = "SYS"
		h.epochContrib = []app.EpochContributor{gate}
		h.rebake = domain.ScopeRebakePolicy
		h.tool("toggle", idem, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			gate.setEnabled(false)
			return reply("toggled")(ctx, inv)
		})
		h.mustDrive(app.Ended)

		if !hasContent(h.model.input(0), pinnedMemory) {
			t.Fatalf("round 1 missing memory: %v", short(h.model.input(0)))
		}
		if hasContent(h.model.input(1), pinnedMemory) {
			t.Fatalf("round 2 still carried memory after mid-run disable: %v", short(h.model.input(1)))
		}
		if epochCount(h) != 2 {
			t.Fatalf("epochs = %d, want 2 (initial + mid-run disable rebake)", epochCount(h))
		}
	})
}

// A transient ContributeEpoch error opens an Epoch with memory marked disabled
// so the next boundary automatically rebakes and injects memory once storage
// recovers.
func TestContributeEpochTransientFailureRetriesOnNextTurn(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		gate := &gatedMemory{enabled: true, contribErr: errors.New("temporary cloud outage")}
		m := &windowModel{window: 1_000_000}
		h := newHarness(t)
		h.system = "SYS"
		h.epochContrib = []app.EpochContributor{gate}
		h.rebake = domain.ScopeRebakePolicy
		var purposes []string
		windowed(h, m, nil, &purposes)

		h.mem.AddInput("turn 1", 1)
		if _, err := h.driveRun(t.Context(), "r1", false); err != nil {
			t.Fatal(err)
		}
		if hasContent(lastRequest(t, m), pinnedMemory) {
			t.Fatalf("turn 1 unexpectedly had memory during outage: %v", short(lastRequest(t, m)))
		}
		if epochCount(h) != 1 || gate.contribCalls() != 1 {
			t.Fatalf("turn 1: epochs=%d calls=%d, want 1, 1", epochCount(h), gate.contribCalls())
		}

		// Turn 2: outage persists -> must reuse Epoch 1 without rebaking every turn.
		userTurn(h, "u2", "turn 2 still down")
		if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
			t.Fatal(err)
		}
		if epochCount(h) != 1 || gate.contribCalls() != 2 {
			t.Fatalf("turn 2 sustained outage: epochs=%d calls=%d, want 1, 2", epochCount(h), gate.contribCalls())
		}
		if hasContent(lastRequest(t, m), pinnedMemory) {
			t.Fatalf("turn 2 unexpectedly had memory during outage: %v", short(lastRequest(t, m)))
		}

		// Storage recovers on turn 3 with identical scope: loop must rebake and inject memory.
		gate.setContribErr(nil)
		userTurn(h, "u3", "turn 3 recovered")
		if _, err := h.driveRun(t.Context(), "r3", false); err != nil {
			t.Fatal(err)
		}
		if epochCount(h) != 2 || gate.contribCalls() != 3 {
			t.Fatalf("turn 3 recovery: epochs=%d calls=%d, want 2, 3", epochCount(h), gate.contribCalls())
		}
		if !hasContent(lastRequest(t, m), pinnedMemory) {
			t.Fatalf("turn 3 recovery missing memory: %v", short(lastRequest(t, m)))
		}
	})
}

// Disabling memory on a compacted branch while reloading compacted skills fails
// transiently defers the rebake so recovered skill bodies are preserved, hides
// memory on the deferred request immediately, and commits the memory-free Epoch
// with recovered skills intact once skill storage recovers.
func TestMemoryDisableOnCompactedBranchHidesMemoryAndPreservesSkillsDuringSkillLoadError(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		gate := &gatedMemory{enabled: true}
		cat := &fakeLiveCatalog{
			skills: []wire.SkillSummary{{Name: "deploy", Description: "deploy app"}},
			loaded: map[string]fakeSkillContent{
				"deploy": {content: "step 1"},
			},
		}
		m := &windowModel{window: 1_000_000}
		h := newHarness(t)
		h.system = "SYS"
		h.catalog = cat
		h.epochContrib = []app.EpochContributor{gate}
		h.rebake = domain.ScopeRebakePolicy
		h.tool(toolsdomain.ToolActivateSkill, idem, reply("<skill_content name=\"deploy\">\nstep 1\n</skill_content>"))
		var purposes []string
		windowed(h, m, nil, &purposes)
		h.spec = func(s *app.AttemptSpec) {
			s.Config.Selection.Skills = []string{"deploy"}
		}

		// Turn 1: activate a skill with memory on.
		h.mem.AddInput("activate deploy", 1)
		h.mem.Seed(
			msg.Node{ID: "u-pre", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("run deploy")},
			msg.Node{ID: "a-pre", Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r0"}},
				Msg: schema.AssistantMessage("", []schema.ToolCall{call("sk1", toolsdomain.ToolActivateSkill, `{"name":"deploy"}`)})},
			msg.Node{ID: "t-pre", Meta: msg.NodeMeta{Kind: wire.RoleTool, Origin: wire.Origin{Run: "r0"}},
				Msg: schema.ToolMessage("<skill_content name=\"deploy\">\nstep 1\n</skill_content>", "sk1", schema.WithToolName(toolsdomain.ToolActivateSkill))},
			msg.Node{ID: "a-used", Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r0"},
				Usage: &wire.TokenUsage{Input: 1000, Output: 100}}, Msg: schema.AssistantMessage("deployed", nil)},
		)
		if _, err := h.driveRun(t.Context(), "r1", false); err != nil {
			t.Fatal(err)
		}

		// Compact manually so the branch has an active segment carrying the compacted skill.
		h.spec = func(s *app.AttemptSpec) {
			s.Config.Selection.Skills = []string{"deploy"}
			s.Kind, s.CompactOnly = "compact", true
		}
		if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
			t.Fatal(err)
		}

		// Turn 3: post-compaction run opens a memory-bearing Epoch under the segment.
		h.spec = func(s *app.AttemptSpec) {
			s.Config.Selection.Skills = []string{"deploy"}
		}
		userTurn(h, "u3", "post-compaction with memory")
		if _, err := h.driveRun(t.Context(), "r3", false); err != nil {
			t.Fatal(err)
		}
		if !hasContent(lastRequest(t, m), pinnedMemory) || !hasContent(lastRequest(t, m), "step 1") {
			t.Fatalf("turn 3 post-compaction missing memory or skill: %v", short(lastRequest(t, m)))
		}
		epochsBeforeDisable := epochCount(h)

		// Turn 4: disable memory while LoadSkills fails transiently -> defers Epoch
		// rebake so "step 1" is preserved, while immediately hiding pinnedMemory.
		gate.setEnabled(false)
		cat.mu.Lock()
		cat.loaded["deploy"] = fakeSkillContent{err: errors.New("skill store unavailable")}
		cat.mu.Unlock()
		userTurn(h, "u4", "turn 4 memory off during skill error")
		if _, err := h.driveRun(t.Context(), "r4", false); err != nil {
			t.Fatal(err)
		}
		if epochCount(h) != epochsBeforeDisable {
			t.Fatalf("epochs = %d, want %d (deferred while skill load fails)", epochCount(h), epochsBeforeDisable)
		}
		if hasContent(lastRequest(t, m), pinnedMemory) {
			t.Fatalf("turn 4 leaked old memory when skill load failed: %v", short(lastRequest(t, m)))
		}
		if !hasContent(lastRequest(t, m), "step 1") {
			t.Fatalf("turn 4 dropped compacted skill body during skill load error: %v", short(lastRequest(t, m)))
		}

		// Turn 5: LoadSkills recovers -> commits the memory-free Epoch with "step 1" intact.
		cat.mu.Lock()
		cat.loaded["deploy"] = fakeSkillContent{content: "step 1"}
		cat.mu.Unlock()
		userTurn(h, "u5", "turn 5 skill store recovered")
		if _, err := h.driveRun(t.Context(), "r5", false); err != nil {
			t.Fatal(err)
		}
		if epochCount(h) != epochsBeforeDisable+1 {
			t.Fatalf("epochs = %d, want %d (healed memory-free epoch)", epochCount(h), epochsBeforeDisable+1)
		}
		if hasContent(lastRequest(t, m), pinnedMemory) {
			t.Fatalf("turn 5 carried memory after disable: %v", short(lastRequest(t, m)))
		}
		if !hasContent(lastRequest(t, m), "step 1") {
			t.Fatalf("turn 5 missing compacted skill body after recovery: %v", short(lastRequest(t, m)))
		}

		// Turn 6: re-enable memory with section ["work"] (read-only guide, no Write/Edit).
		gate.setEnabled(true)
		sections := []string{"work"}
		h.spec = func(s *app.AttemptSpec) {
			s.Config.Selection.Skills = []string{"deploy"}
			s.Config.MemorySections = sections
		}
		userTurn(h, "u6", "turn 6 work read-only")
		if _, err := h.driveRun(t.Context(), "r6", false); err != nil {
			t.Fatal(err)
		}
		if !hasContent(lastRequest(t, m), pinnedMemory) || !hasContent(lastRequest(t, m), "step 1") {
			t.Fatalf("turn 6 missing memory or skill: %v", short(lastRequest(t, m)))
		}
		epochsWork := epochCount(h)

		// Turn 7: switch section work -> home while LoadSkills fails -> defers rebake,
		// hides stale work memory, preserves "step 1", then Turn 8 commits home Epoch.
		sections = []string{"home"}
		cat.mu.Lock()
		cat.loaded["deploy"] = fakeSkillContent{err: errors.New("skill store unavailable")}
		cat.mu.Unlock()
		userTurn(h, "u7", "turn 7 section switch during skill error")
		if _, err := h.driveRun(t.Context(), "r7", false); err != nil {
			t.Fatal(err)
		}
		if epochCount(h) != epochsWork || hasContent(lastRequest(t, m), pinnedMemory) || !hasContent(lastRequest(t, m), "step 1") {
			t.Fatalf("turn 7 deferred section switch: epochs=%d hasMem=%v hasSkill=%v",
				epochCount(h), hasContent(lastRequest(t, m), pinnedMemory), hasContent(lastRequest(t, m), "step 1"))
		}
		cat.mu.Lock()
		cat.loaded["deploy"] = fakeSkillContent{content: "step 1"}
		cat.mu.Unlock()
		userTurn(h, "u8", "turn 8 section switch recovered")
		if _, err := h.driveRun(t.Context(), "r8", false); err != nil {
			t.Fatal(err)
		}
		if epochCount(h) != epochsWork+1 || !hasContent(lastRequest(t, m), pinnedMemory) || !hasContent(lastRequest(t, m), "step 1") {
			t.Fatalf("turn 8 section switch recovery: epochs=%d hasMem=%v hasSkill=%v",
				epochCount(h), hasContent(lastRequest(t, m), pinnedMemory), hasContent(lastRequest(t, m), "step 1"))
		}

		// Turn 9: gain Write tool (read-only -> writable tier switch) while LoadSkills fails ->
		// defers rebake, hides stale read-only memory guide, preserves "step 1", then Turn 10 heals.
		h.tool(toolsdomain.ToolWrite, idem, reply("ok"))
		epochsHome := epochCount(h)
		cat.mu.Lock()
		cat.loaded["deploy"] = fakeSkillContent{err: errors.New("skill store unavailable")}
		cat.mu.Unlock()
		userTurn(h, "u9", "turn 9 tier switch during skill error")
		if _, err := h.driveRun(t.Context(), "r9", false); err != nil {
			t.Fatal(err)
		}
		if epochCount(h) != epochsHome || hasContent(lastRequest(t, m), pinnedMemory) || !hasContent(lastRequest(t, m), "step 1") {
			t.Fatalf("turn 9 deferred tier switch: epochs=%d hasMem=%v hasSkill=%v",
				epochCount(h), hasContent(lastRequest(t, m), pinnedMemory), hasContent(lastRequest(t, m), "step 1"))
		}
		cat.mu.Lock()
		cat.loaded["deploy"] = fakeSkillContent{content: "step 1"}
		cat.mu.Unlock()
		userTurn(h, "u10", "turn 10 tier switch recovered")
		if _, err := h.driveRun(t.Context(), "r10", false); err != nil {
			t.Fatal(err)
		}
		if epochCount(h) != epochsHome+1 || !hasContent(lastRequest(t, m), pinnedMemory) || !hasContent(lastRequest(t, m), "step 1") {
			t.Fatalf("turn 10 tier switch recovery: epochs=%d hasMem=%v hasSkill=%v",
				epochCount(h), hasContent(lastRequest(t, m), pinnedMemory), hasContent(lastRequest(t, m), "step 1"))
		}
	})
}

// When EpochEnabled fails transiently on turn 1 of a read-only agent with
// pinned sections, ContributeEpoch is skipped (never invoked with zeroed scope)
// and turn 2 rebakes with the exact read-only tier and sections once settings
// recover. When it fails on a steady-state turn or a post-compaction Epoch open,
// ContributeEpoch is skipped and memory is hidden until settings are readable.
func TestEpochEnabledErrorHidesMemoryAndSkipsUnverifiedContribute(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		t.Run("turn 1 error preserves scope until recovery", func(t *testing.T) {
			t.Parallel()
			gate := &gatedMemory{enabled: true, enabledErr: errors.New("transient settings error")}
			m := &windowModel{window: 1_000_000}
			h := newHarness(t)
			h.system = "SYS"
			h.epochContrib = []app.EpochContributor{gate}
			h.rebake = domain.ScopeRebakePolicy
			var purposes []string
			windowed(h, m, nil, &purposes)
			h.spec = func(s *app.AttemptSpec) {
				s.Config.MemorySections = []string{"work"}
			}

			h.mem.AddInput("turn 1", 1)
			if _, err := h.driveRun(t.Context(), "r1", false); err != nil {
				t.Fatal(err)
			}
			if gate.contribCalls() != 0 {
				t.Fatalf("turn 1 gate error called ContributeEpoch %d times, want 0", gate.contribCalls())
			}

			gate.setEnabledErr(nil)
			userTurn(h, "u2", "turn 2 recovered")
			if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
				t.Fatal(err)
			}
			if gate.contribCalls() != 1 || !hasContent(lastRequest(t, m), pinnedMemory) {
				t.Fatalf("turn 2 did not rebake and inject memory: calls=%d", gate.contribCalls())
			}
			gate.mu.Lock()
			gotReq := gate.reqs[0]
			gate.mu.Unlock()
			if !gotReq.MemoryReadOnly || !slices.Equal(gotReq.MemorySections, []string{"work"}) || !gotReq.GateVerified {
				t.Fatalf("turn 2 ContributeEpoch req = %+v, want readOnly=true sections=[work] gateVerified=true", gotReq)
			}
		})

		t.Run("steady-state gate error temporarily hides memory without rebake", func(t *testing.T) {
			t.Parallel()
			gate := &gatedMemory{enabled: true}
			m := &windowModel{window: 1_000_000}
			h := newHarness(t)
			h.system = "SYS"
			h.epochContrib = []app.EpochContributor{gate}
			h.rebake = domain.ScopeRebakePolicy
			var purposes []string
			windowed(h, m, nil, &purposes)

			h.mem.AddInput("turn 1", 1)
			if _, err := h.driveRun(t.Context(), "r1", false); err != nil {
				t.Fatal(err)
			}
			if !hasContent(lastRequest(t, m), pinnedMemory) || epochCount(h) != 1 {
				t.Fatalf("turn 1 missing memory or wrong epoch count: %d", epochCount(h))
			}

			// Transient EpochEnabled error hides memory on this request without rebaking.
			gate.setEnabledErr(errors.New("transient settings read error"))
			userTurn(h, "u2", "turn 2 gate error")
			if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
				t.Fatal(err)
			}
			if epochCount(h) != 1 {
				t.Fatalf("turn 2 gate error rebaked epoch: epochs=%d, want 1", epochCount(h))
			}
			if hasContent(lastRequest(t, m), pinnedMemory) {
				t.Fatalf("turn 2 gate error leaked memory: %v", short(lastRequest(t, m)))
			}

			// Recovery with memory still enabled restores memory on the same Epoch.
			gate.setEnabledErr(nil)
			userTurn(h, "u3", "turn 3 recovered")
			if _, err := h.driveRun(t.Context(), "r3", false); err != nil {
				t.Fatal(err)
			}
			if epochCount(h) != 1 || !hasContent(lastRequest(t, m), pinnedMemory) {
				t.Fatalf("turn 3 recovery: epochs=%d hasMem=%v", epochCount(h), hasContent(lastRequest(t, m), pinnedMemory))
			}
		})

		t.Run("post-compaction gate error skips ContributeEpoch and recovers later", func(t *testing.T) {
			t.Parallel()
			gate := &gatedMemory{enabled: true}
			m := &windowModel{window: 1_000_000}
			h := newHarness(t)
			h.system = "SYS"
			h.epochContrib = []app.EpochContributor{gate}
			h.rebake = domain.ScopeRebakePolicy
			var purposes []string
			windowed(h, m, nil, &purposes)

			h.mem.AddInput("turn 1", 1)
			h.mem.Seed(msg.Node{ID: "a-used", Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r0"},
				Usage: &wire.TokenUsage{Input: 1000, Output: 100}}, Msg: schema.AssistantMessage("earlier", nil)})
			if _, err := h.driveRun(t.Context(), "r1", false); err != nil {
				t.Fatal(err)
			}

			// Compact, then simulate EpochEnabled failing: post-compaction Epoch
			// opens without calling ContributeEpoch and omits memory.
			h.spec = func(s *app.AttemptSpec) { s.Kind, s.CompactOnly = "compact", true }
			if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
				t.Fatal(err)
			}
			gate.setEnabledErr(errors.New("transient settings read error"))
			h.spec = nil
			userTurn(h, "u3", "post-compaction with gate error")
			if _, err := h.driveRun(t.Context(), "r3", false); err != nil {
				t.Fatal(err)
			}
			if got := gate.verifiedFlags(); !slices.Equal(got, []bool{true}) {
				t.Fatalf("GateVerified flags = %v, want [true] (skipped during gate error)", got)
			}
			if hasContent(lastRequest(t, m), pinnedMemory) {
				t.Fatalf("post-compaction request leaked memory when gate check errored: %v", short(lastRequest(t, m)))
			}

			// Once settings recover with memory still enabled, next turn rebakes and injects memory.
			gate.setEnabledErr(nil)
			userTurn(h, "u4", "post-compaction recovered")
			if _, err := h.driveRun(t.Context(), "r4", false); err != nil {
				t.Fatal(err)
			}
			if got := gate.verifiedFlags(); !slices.Equal(got, []bool{true, true}) {
				t.Fatalf("GateVerified flags after recovery = %v, want [true true]", got)
			}
			if !hasContent(lastRequest(t, m), pinnedMemory) {
				t.Fatalf("post-compaction recovery missing memory: %v", short(lastRequest(t, m)))
			}
		})
	})
}

// Compaction summary requests in Agent mode omit memory when memory is disabled
// or its section scope changed before compaction (for both proactive and manual
// compaction) and carry live ModelInstructions updates/retractions right before
// the compaction prompt even when no Delta committed yet, without altering the
// cached header.
func TestSummaryRequestsRespectDisabledMemoryAndTailModelInstructions(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		for _, tc := range []struct {
			name            string
			manual          bool
			disableMemory   bool
			commitDeltaTurn bool
		}{
			{"proactive_disabled_committed_delta", false, true, true},
			{"manual_disabled_committed_delta", true, true, true},
			{"proactive_section_switch_live_instr", false, false, false},
			{"manual_section_switch_live_instr", true, false, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				gate := &gatedMemory{enabled: true}
				m := &windowModel{window: 1_000_000}
				modelInstr := "Initial model rule."
				sections := []string{"work"}
				h := newHarness(t)
				h.system = "SYS"
				h.epochContrib = []app.EpochContributor{gate}
				h.rebake = domain.ScopeRebakePolicy
				var purposes []string
				windowed(h, m, nil, &purposes)
				h.spec = func(s *app.AttemptSpec) {
					s.Config.ModelInstructions = modelInstr
					s.Config.MemorySections = sections
				}

				h.mem.AddInput("turn 1", 1)
				if _, err := h.driveRun(t.Context(), "r1", false); err != nil {
					t.Fatal(err)
				}
				h.mem.Seed(
					msg.Node{ID: "u-mid", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("mid " + strings.Repeat("a", 300))},
					msg.Node{ID: "a-mid", Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r0"},
						Usage: &wire.TokenUsage{Input: 1000, Output: 100}}, Msg: schema.AssistantMessage("mid answer", nil)},
				)

				modelInstr = ""
				if tc.commitDeltaTurn {
					userTurn(h, "u2", "turn two "+strings.Repeat("b", 200))
					if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
						t.Fatal(err)
					}
				}
				if tc.disableMemory {
					gate.setEnabled(false)
				} else {
					sections = []string{"home"}
				}
				userTurn(h, "u3", "turn three "+strings.Repeat("q", 400))
				h.spec = func(s *app.AttemptSpec) {
					s.Config.ModelInstructions = modelInstr
					s.Config.MemorySections = sections
					if tc.manual {
						s.Kind, s.CompactOnly = "compact", true
					} else {
						s.Config.CompactionThreshold = 50
					}
				}
				if _, err := h.driveRun(t.Context(), "r3", false); err != nil {
					t.Fatal(err)
				}
				sums := m.summaryRequests()
				if len(sums) == 0 {
					t.Fatal("no summary request sent")
				}
				for _, s := range sums {
					if hasContent(s, pinnedMemory) {
						t.Fatalf("summary request leaked memory: %v", short(s))
					}
					if !hasContent(s, "Previous supplemental model instructions no longer apply.") {
						t.Fatalf("summary request missing ModelInstructions retraction: %v", short(s))
					}
				}
			})
		}
	})
}
