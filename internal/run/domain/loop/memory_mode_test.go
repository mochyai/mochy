package loop

import (
	"slices"
	"testing"

	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
)

func compileIn(t *testing.T, es []wire.PathEntry, seg *convdomain.SegmentView, cut int, mode string) CompiledPlan {
	t.Helper()
	p, err := CompileContext(CompileInput{Entries: es, Segment: seg, Snapshots: map[string]wire.ToolSnapshot{}, Cut: cut, Mode: mode})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A chat run's snapshot leaves out the epoch's memory, whatever kind of
// epoch holds it and whichever request (a round or a summary) shows it;
// an agent run, mode unset included, shows it.
func TestChatSnapshotShowsNoMemory(t *testing.T) {
	legacy := wire.Node{ID: "le", Role: wire.RoleInjection, Parts: wire.Parts{wire.Text{Text: envText("legacy env")}},
		ContextEpoch: &wire.ContextEpoch{MemoryFragments: []string{"m1"}}}
	for _, tc := range []struct {
		name      string
		epoch     wire.Entry
		withMem   []string
		withoutMe []string
	}{
		{"native", wire.ContextEpochEntry{ContextEpoch: wire.ContextEpoch{MemoryFragments: []string{"m1"}}, Text: envText("env")},
			[]string{envText("env\n\nm1")}, []string{envText("env")}},
		{"older node", legacy, []string{envText("legacy env\n\nm1")}, []string{envText("legacy env")}},
		{"memory alone", wire.ContextEpochEntry{ContextEpoch: wire.ContextEpoch{MemoryFragments: []string{"m1"}}},
			[]string{envText("m1")}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			es := push(timeline(wUser("u1", "hi")), tc.epoch)
			es = push(es, wAsst("a1", "ok"))
			cut := len(es)
			es = push(es, wUser("u2", "more"))
			for _, mode := range []string{"", wire.ModeAgent} {
				if got := snapshotTexts(t, compileIn(t, es, nil, 0, mode).Snapshot); !slices.Equal(got, tc.withMem) {
					t.Fatalf("mode %q snapshot = %q, want %q", mode, got, tc.withMem)
				}
			}
			for _, cutAt := range []int{0, cut} {
				if got := snapshotTexts(t, compileIn(t, es, nil, cutAt, wire.ModeChat).Snapshot); !slices.Equal(got, tc.withoutMe) {
					t.Fatalf("chat snapshot (cut %d) = %q, want %q", cutAt, got, tc.withoutMe)
				}
			}
		})
	}
}

// The memory sections an epoch opens for are stored as a set and folded
// back; another set opens a new epoch, the same set in another order does
// not, and an epoch from before the sections loaded none.
func TestMemorySectionsRebakeOnAnotherSet(t *testing.T) {
	snaps := map[string]wire.ToolSnapshot{}
	in := func(es []wire.PathEntry, sections ...string) ReconcileInput {
		return ReconcileInput{Entries: es, Snapshots: snaps, Env: wire.EnvState{MemoryEnabled: true, MemorySections: sections}, Policy: ScopeRebakePolicy}
	}
	es := timeline(wUser("u1", "hi"))
	first := reconcile(in(es, "work", "home", "work"))
	if first.Kind != ReconcileEpoch || !slices.Equal(epochOf(t, first).Env.MemorySections, []string{"home", "work"}) {
		t.Fatalf("first epoch sections = %v", epochOf(t, first).Env.MemorySections)
	}
	if !slices.Equal(first.Folded.Memory.Sections, []string{"home", "work"}) {
		t.Fatalf("folded with next = %v", first.Folded.Memory.Sections)
	}
	es = commitReconcile(t, es, snaps, first)
	if got := FoldContext(es).Memory.Sections; !slices.Equal(got, []string{"home", "work"}) {
		t.Fatalf("folded sections = %v", got)
	}
	es = push(es, wAsst("a1", "ok"), wUser("u2", "more"))
	if r := reconcile(in(es, "work", "home")); r.Kind == ReconcileEpoch {
		t.Fatalf("same set in another order re-baked: %q", r.Reason)
	}
	r := reconcile(in(es, "home"))
	if r.Kind != ReconcileEpoch || r.Reason != scopeChanged || !slices.Equal(epochOf(t, r).Env.MemorySections, []string{"home"}) {
		t.Fatalf("another set = kind %v reason %q", r.Kind, r.Reason)
	}
	es = commitReconcile(t, es, snaps, r)
	es = push(es, wAsst("a2", "ok"), wUser("u3", "again"))
	if r := reconcile(in(es)); r.Kind != ReconcileEpoch || r.Reason != scopeChanged || len(epochOf(t, r).Env.MemorySections) != 0 {
		t.Fatalf("clearing the set = kind %v reason %q", r.Kind, r.Reason)
	}

	// Legacy memory-on epoch (no Env.MemoryEnabled field, non-empty MemoryFragments).
	old := push(timeline(wUser("u1", "hi")), wire.ContextEpochEntry{
		ContextEpoch: wire.ContextEpoch{Layout: ContextLayout, MemoryFragments: []string{"m1"}},
		Text:         envText("env"),
	})
	old = push(old, wAsst("a1", "ok"), wUser("u2", "more"))
	if r := reconcile(in(old)); r.Kind == ReconcileEpoch {
		t.Fatalf("older memory-on epoch without sections re-baked: %q", r.Reason)
	}
	if r := reconcile(in(old, "work")); r.Kind != ReconcileEpoch || r.Reason != scopeChanged {
		t.Fatalf("older memory-on epoch with a set = kind %v reason %q", r.Kind, r.Reason)
	}
}

func TestScopeRebakePolicyComparesSectionSets(t *testing.T) {
	for _, tc := range []struct {
		name       string
		prev, live []string
		want       bool
	}{
		{"none", nil, nil, false},
		{"none and empty", nil, []string{}, false},
		{"same", []string{"home", "work"}, []string{"home", "work"}, false},
		{"same reordered", []string{"home", "work"}, []string{"work", "home"}, false},
		{"added", []string{"home"}, []string{"home", "work"}, true},
		{"removed", []string{"home", "work"}, []string{"work"}, true},
		{"replaced", []string{"home"}, []string{"work"}, true},
		{"first set", nil, []string{"work"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reason, ok := ScopeRebakePolicy(RebakeInput{
				Folded: FoldedState{Memory: NewMemoryScope(true, tc.prev, false)},
				Env:    wire.EnvState{MemoryEnabled: true, MemorySections: tc.live, MemoryGuideVersion: CurrentMemoryGuideVersion},
			})
			if ok != tc.want || ok && reason != scopeChanged {
				t.Fatalf("ScopeRebakePolicy = (%q, %v), want ok=%v", reason, ok, tc.want)
			}
		})
	}
}

// When memory is disabled, switching between writable and read-only tools or
// changing preset MemorySections never triggers a re-bake; toggling memory on
// or off in agent mode does, while steady-state chat preserves the epoch.
func TestMemoryOffIgnoresToolTierAndSectionsAndDetectsToggle(t *testing.T) {
	snaps := map[string]wire.ToolSnapshot{}
	in := func(es []wire.PathEntry, mode string, enabled, readOnly bool, own ...string) ReconcileInput {
		var env wire.EnvState
		ResolveMemoryScope(mode, FoldContext(es), enabled, own, readOnly).ApplyTo(&env)
		return ReconcileInput{Entries: es, Mode: mode, Snapshots: snaps, Env: env, Policy: ScopeRebakePolicy}
	}

	// 1. Memory off: writable -> read-only -> preset with sections -> no rebake.
	es := timeline(wUser("u1", "hi"))
	first := reconcile(in(es, wire.ModeAgent, false, false))
	ep1 := epochOf(t, first)
	if ep1.Env.MemoryEnabled || ep1.Env.MemoryReadOnly || len(ep1.Env.MemorySections) != 0 {
		t.Fatalf("memory-off epoch recorded memory fields: %+v", ep1.Env)
	}
	es = commitReconcile(t, es, snaps, first)
	es = push(es, wAsst("a1", "ok"), wUser("u2", "read-only preset"))
	if r := reconcile(in(es, wire.ModeAgent, false, true, "work")); r.Kind == ReconcileEpoch {
		t.Fatalf("memory-off switch to read-only preset with sections re-baked: %q", r.Reason)
	}

	// 2. Toggling memory on while in chat does not rebake an existing epoch.
	if r := reconcile(in(es, wire.ModeChat, true, true)); r.Kind == ReconcileEpoch {
		t.Fatalf("steady-state chat re-baked on memory toggle: %q", r.Reason)
	}

	// 3. Toggling memory on in agent mode rebakes and enables memory scope.
	onRes := reconcile(in(es, wire.ModeAgent, true, true, "work"))
	if onRes.Kind != ReconcileEpoch || onRes.Reason != scopeChanged {
		t.Fatalf("memory off->on = kind %v reason %q, want Epoch %q", onRes.Kind, onRes.Reason, scopeChanged)
	}
	ep2 := epochOf(t, onRes)
	if !ep2.Env.MemoryEnabled || !ep2.Env.MemoryReadOnly || !slices.Equal(ep2.Env.MemorySections, []string{"work"}) {
		t.Fatalf("memory-on epoch env = %+v", ep2.Env)
	}
	es = commitReconcile(t, es, snaps, onRes)
	es = push(es, wAsst("a2", "ok"), wUser("u3", "turn memory off"))

	// 4. Toggling memory off in agent mode rebakes and clears memory scope.
	offRes := reconcile(in(es, wire.ModeAgent, false, true, "work"))
	if offRes.Kind != ReconcileEpoch || offRes.Reason != scopeChanged {
		t.Fatalf("memory on->off = kind %v reason %q, want Epoch %q", offRes.Kind, offRes.Reason, scopeChanged)
	}
	if ep3 := epochOf(t, offRes); ep3.Env.MemoryEnabled || ep3.Env.MemoryReadOnly || len(ep3.Env.MemorySections) != 0 {
		t.Fatalf("memory-off rebaked epoch env = %+v", ep3.Env)
	}

	// 5. Legacy pre-field epoch with no MemoryFragments and MemoryReadOnly=true
	// (written by older server with memory off on a read-only preset) folds as
	// memory-off and does not rebake when memory stays off.
	legacyOff := push(timeline(wUser("u1", "hi")), wire.ContextEpochEntry{
		ContextEpoch: wire.ContextEpoch{
			Layout: ContextLayout,
			Env:    wire.EnvState{MemoryReadOnly: true, MemorySections: []string{"stale"}},
		},
		Text: envText("env"),
	})
	legacyOff = push(legacyOff, wAsst("a1", "ok"), wUser("u2", "writable preset"))
	if got := FoldContext(legacyOff).Memory; got.Enabled || got.ReadOnly || len(got.Sections) != 0 {
		t.Fatalf("legacy memory-off folded = %+v", got)
	}
	if r := reconcile(in(legacyOff, wire.ModeAgent, false, false)); r.Kind == ReconcileEpoch {
		t.Fatalf("legacy memory-off epoch re-baked when memory stayed off: %q", r.Reason)
	}
	if r := reconcile(in(legacyOff, wire.ModeAgent, true, false)); r.Kind != ReconcileEpoch || r.Reason != scopeChanged {
		t.Fatalf("legacy memory-off epoch did not rebake when memory enabled: kind=%v reason=%q", r.Kind, r.Reason)
	}
}

// A chat run keeps the epoch's memory, sections and guide alike, so
// switching an agent's branch to chat and back opens no new epoch; an
// agent run with another set, or that can write files where the epoch's
// agent could not, does.
func TestChatRunKeepsTheEpochsMemory(t *testing.T) {
	snaps := map[string]wire.ToolSnapshot{}
	in := func(es []wire.PathEntry, mode string, readOnly bool, own ...string) ReconcileInput {
		var env wire.EnvState
		ResolveMemoryScope(mode, FoldContext(es), true, own, readOnly).ApplyTo(&env)
		return ReconcileInput{Entries: es, Mode: mode, Snapshots: snaps, Env: env, Policy: ScopeRebakePolicy}
	}
	es := timeline(wUser("u1", "hi"))
	es = commitReconcile(t, es, snaps, reconcile(in(es, wire.ModeAgent, false, "work")))
	es = push(es, wAsst("a1", "ok"), wUser("u2", "as a chat"))
	if r := reconcile(in(es, wire.ModeChat, true)); r.Kind == ReconcileEpoch {
		t.Fatalf("switch to chat re-baked: %q", r.Reason)
	}
	es = push(es, wAsst("a2", "ok"), wUser("u3", "as the agent"))
	if r := reconcile(in(es, wire.ModeAgent, false, "work")); r.Kind == ReconcileEpoch {
		t.Fatalf("switch back to the agent re-baked: %q", r.Reason)
	}
	if r := reconcile(in(es, "", false, "home")); r.Kind != ReconcileEpoch || r.Reason != scopeChanged {
		t.Fatalf("another agent's set = kind %v reason %q", r.Kind, r.Reason)
	}
	if r := reconcile(in(es, wire.ModeAgent, true, "work")); r.Kind != ReconcileEpoch || r.Reason != scopeChanged {
		t.Fatalf("an agent without file tools over a writable guide = kind %v reason %q", r.Kind, r.Reason)
	}
	if got := ResolveMemoryScope(wire.ModeChat, FoldedState{}, true, []string{"x"}, true); !got.Enabled || len(got.Sections) != 0 || got.ReadOnly {
		t.Fatalf("chat turn 1 with memory on = %+v, want enabled writable with no sections", got)
	}
	if got := ResolveMemoryScope(wire.ModeChat, FoldedState{}, false, []string{"x"}, true); got.Enabled || len(got.Sections) != 0 || got.ReadOnly {
		t.Fatalf("chat turn 1 with memory off = %+v, want zero", got)
	}
}

// An epoch a chat run opens holds the guide of the agent before it, so
// the agent coming back keeps it; over a read-only guide, an agent that
// can write files opens a new epoch for its own.
func TestChatOpenedEpochHoldsTheAgentsGuide(t *testing.T) {
	snaps := map[string]wire.ToolSnapshot{}
	in := func(es []wire.PathEntry, mode string, readOnly bool, own ...string) ReconcileInput {
		var env wire.EnvState
		ResolveMemoryScope(mode, FoldContext(es), true, own, readOnly).ApplyTo(&env)
		return ReconcileInput{Entries: es, Mode: mode, Snapshots: snaps, Env: env, Policy: ScopeRebakePolicy}
	}
	es := timeline(wUser("u1", "hi"))
	es = commitReconcile(t, es, snaps, reconcile(in(es, wire.ModeAgent, true)))
	if got := FoldContext(es).Memory; !got.ReadOnly {
		t.Fatalf("read-only guide not folded back: %+v", got)
	}
	es = push(es, wAsst("a1", "ok"), wUser("u2", "as a chat"))
	if r := reconcile(in(es, wire.ModeChat, true)); r.Kind == ReconcileEpoch {
		t.Fatalf("switch to chat re-baked: %q", r.Reason)
	}
	es = push(es, wAsst("a2", "ok"), wUser("u3", "with file tools"))
	if r := reconcile(in(es, wire.ModeAgent, false)); r.Kind != ReconcileEpoch || r.Reason != scopeChanged {
		t.Fatalf("an agent that can write over a read-only guide = kind %v reason %q", r.Kind, r.Reason)
	}
}
