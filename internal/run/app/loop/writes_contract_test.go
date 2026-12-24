package loop_test

import (
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/tool"
)

// The attempt's writes over the real stores (formerly the old agent-loop port suite,
// the Committer port's contract): fence and seq conflicts, inputs changed,
// the stream's gens, AdoptExecs, RecordResults' effects. Node and
// execution ids are global, so every case gets a database of its own.
func TestWritesContract(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		fn   func(*testing.T, *subject)
	}{
		{"EmitBeforeOpenStreamIsRejected", emitBeforeOpen},
		{"OldGenIsFenced", oldGenFenced},
		{"SeqConflict", seqConflict},
		{"InputsChanged", inputsChanged},
		{"NewGenDiscardsUncommittedChunks", newGenDiscards},
		{"FlushStreamKeepsShownChunks", flushKeeps},
		{"AdoptExecs", adoptExecs},
		{"RecordResultsIsAtomic", recordAtomic},
		{"BackgroundEnqueuedOnce", backgroundOnce},
		{"AskIdempotent", askIdempotent},
		{"CommitSegment", commitSegment},
	}
	matrix.Fresh(t, migrations, func(t *testing.T, fresh func(t *testing.T) store.DB) {
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) { c.fn(t, newSubject(t, fresh(t))) })
		}
	})
}

type cfix struct {
	t *testing.T
	s *subject
	l kernel.LeaseRef
	n int
}

// open takes a new gen and opens its stream at round 1.
func copen(t *testing.T, s *subject) *cfix { return copenAt(t, s, 1) }

// openAt takes a new gen and opens its stream at round, as the loop does
// at its committed rounds plus one.
func copenAt(t *testing.T, s *subject, round int) *cfix {
	f := &cfix{t: t, s: s, l: s.TakeLease()}
	if _, err := s.OpenStream(ctx, f.w(), round, loopapp.Resume{}); err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	return f
}

func (f *cfix) head() kernel.Seq {
	h, err := f.s.ReadMessages(ctx, f.s.Branch())
	if err != nil {
		f.t.Fatalf("ReadMessages: %v", err)
	}
	return h.View.Head
}

func (f *cfix) w() loopapp.Write {
	return loopapp.Write{Ref: loopdomain.AttemptRef{Run: subjectRun, Lease: f.l}, Owner: subjectOwner, Tree: subjectTree,
		Branch: f.s.Branch(), Exec: subjectExec, RootRun: subjectRun, RootBranch: subjectBranch, AdmitKey: "k",
		Expected: f.head()}
}

func (f *cfix) node(role wire.Role) wire.Node {
	f.n++
	id := kernel.NodeID("node" + strconv.Itoa(f.n))
	parts := wire.Parts{wire.Text{Text: "text " + string(id)}}
	if role == wire.RoleTool {
		parts = wire.Parts{wire.ToolResult{CallID: "call", Status: wire.ToolOK, Content: "result"}}
	}
	return wire.Node{ID: id, Role: role, Origin: wire.Origin{Run: "run"}, Parts: parts}
}

func (f *cfix) round() (kernel.Seq, error) {
	n := f.node(wire.RoleAssistant)
	res, err := f.s.CommitRound(ctx, f.w(), loopapp.RoundWrite{Round: 1, Facts: loopdomain.RoundFacts{Node: n.ID, Stop: loopdomain.StopEndTurn}, Node: n})
	return res.Head, err
}

func (f *cfix) emit(text string) kernel.Cursor {
	return f.s.Emit(loopdomain.AttemptRef{Run: "run", Lease: f.l}, runevent.NewTextMessageContent("m", text))
}

func wantIs(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

func cdeltas(cs []chunk) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Event.Delta)
	}
	return out
}

func emitBeforeOpen(t *testing.T, s *subject) {
	f := &cfix{t: t, s: s, l: s.TakeLease()}
	f.emit("early")
	if cs := s.Chunks(); len(cs) != 0 {
		t.Fatalf("chunks before OpenStream are visible: %v", cdeltas(cs))
	}
	if _, err := s.OpenStream(ctx, f.w(), 1, loopapp.Resume{}); err != nil {
		t.Fatal(err)
	}
	f.emit("late")
	if got := cdeltas(s.Chunks()); !slices.Equal(got, []string{"late"}) {
		t.Fatalf("chunks = %v", got)
	}
}

func oldGenFenced(t *testing.T, s *subject) {
	old := copen(t, s)
	copen(t, s)
	before := old.head()
	_, err := old.round()
	wantIs(t, err, loopapp.ErrFenced)
	_, err = s.OpenStream(ctx, old.w(), 1, loopapp.Resume{})
	wantIs(t, err, loopapp.ErrFenced)
	_, err = s.ClaimInputs(ctx, old.w(), loopdomain.ClaimPlan{}, nil)
	wantIs(t, err, loopapp.ErrFenced)
	_, err = s.RecordResults(ctx, old.w(), nil)
	wantIs(t, err, loopapp.ErrFenced)
	if old.head() != before {
		t.Fatal("a fenced write moved the head")
	}
}

func seqConflict(t *testing.T, s *subject) {
	f := copen(t, s)
	w := f.w()
	if _, err := f.round(); err != nil {
		t.Fatal(err)
	}
	n := f.node(wire.RoleAssistant)
	_, err := s.CommitRound(ctx, w, loopapp.RoundWrite{Round: 2, Facts: loopdomain.RoundFacts{Node: n.ID}, Node: n})
	wantIs(t, err, loopapp.ErrSeqConflict)
}

func inputsChanged(t *testing.T, s *subject) {
	f := copen(t, s)
	s.AddInput("a", 1)
	s.AddInput("b", 2)
	s.WithdrawInput("b")
	plan := loopdomain.ClaimPlan{Items: []loopdomain.InputItem{{ID: "a", Seq: 1}, {ID: "b", Seq: 2}}}
	before := f.head()
	_, err := s.ClaimInputs(ctx, f.w(), plan, nil)
	wantIs(t, err, loopapp.ErrInputsChanged)
	if f.head() != before {
		t.Fatal("a refused claim appended nodes")
	}
	got, err := s.ClaimInputs(ctx, f.w(), loopdomain.ClaimPlan{Items: plan.Items[:1]}, []wire.Node{f.node(wire.RoleInjection)})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Entries) != 2 || got.Head != f.head() {
		t.Fatalf("claimed = %+v, head %d", got, f.head())
	}
	_, err = s.ClaimInputs(ctx, f.w(), loopdomain.ClaimPlan{Items: plan.Items[:1]}, nil)
	wantIs(t, err, loopapp.ErrInputsChanged)
}

func newGenDiscards(t *testing.T, s *subject) {
	f := copen(t, s)
	c := f.emit("committed")
	w := f.w()
	w.StreamUpTo = c
	n := f.node(wire.RoleAssistant)
	if _, err := s.CommitRound(ctx, w, loopapp.RoundWrite{Round: 1, Facts: loopdomain.RoundFacts{Node: n.ID}, Node: n}); err != nil {
		t.Fatal(err)
	}
	// As the loop does: chunks after a commit belong to the next round, so
	// the new gen voids them even when they were flushed before the crash.
	s.OpenRound(w.Ref, 2, n.ID)
	f.emit("lost")
	copenAt(t, s, 2)
	f.emit("zombie")
	if got := cdeltas(s.Chunks()); !slices.Equal(got, []string{"committed"}) {
		t.Fatalf("chunks after takeover = %v, want only the committed round's", got)
	}
}

// flushKeeps: a chunk shown after the last commit and then flushed
// survives the next gen; the old gen cannot flush once replaced.
func flushKeeps(t *testing.T, s *subject) {
	f := copen(t, s)
	if _, err := f.round(); err != nil {
		t.Fatal(err)
	}
	w := f.w()
	w.StreamUpTo = f.emit("shown after commit")
	if err := s.FlushStream(ctx, w); err != nil {
		t.Fatalf("FlushStream: %v", err)
	}
	copenAt(t, s, 2)
	if got := cdeltas(s.Chunks()); !slices.Equal(got, []string{"shown after commit"}) {
		t.Fatalf("chunks after handover = %v", got)
	}
	wantIs(t, s.FlushStream(ctx, w), loopapp.ErrFenced)
}

func adoptExecs(t *testing.T, s *subject) {
	f := copen(t, s)
	s.HoldExec("held")
	_, err := s.AdoptExecs(ctx, f.w(), []loopapp.ExecStart{{Exec: "x1"}, {Exec: "held"}})
	wantIs(t, err, loopapp.ErrLeaseHeld)
	got, err := s.AdoptExecs(ctx, f.w(), []loopapp.ExecStart{{Exec: "x1"}})
	if err != nil {
		t.Fatalf("adopt after a refused batch: %v", err)
	}
	again, err := s.AdoptExecs(ctx, f.w(), []loopapp.ExecStart{{Exec: "x1"}})
	if err != nil || again["x1"] != got["x1"] {
		t.Fatalf("adopt is not idempotent in one gen: %v %v %v", got, again, err)
	}
	if err := s.HoldsExec(ctx, got["x1"]); err != nil {
		t.Fatalf("held: %v", err)
	}
	next := copen(t, s)
	if _, err := s.AdoptExecs(ctx, next.w(), []loopapp.ExecStart{{Exec: "x1"}}); err != nil {
		t.Fatalf("a new gen cannot take over: %v", err)
	}
	wantIs(t, s.HoldsExec(ctx, got["x1"]), loopapp.ErrFenced)
}

func (f *cfix) adopt(e kernel.ExecID) kernel.LeaseRef {
	got, err := f.s.AdoptExecs(ctx, f.w(), []loopapp.ExecStart{{Exec: e}})
	if err != nil {
		f.t.Fatalf("adopt %s: %v", e, err)
	}
	return got[e]
}

// calls commits assistant node "a" with one tool call per exec, the call
// id being the exec id, so each result pairs with an open call.
func (f *cfix) calls(es ...kernel.ExecID) {
	n := f.node(wire.RoleAssistant)
	n.ID = "a"
	for _, e := range es {
		n.Parts = append(n.Parts, wire.ToolCall{CallID: string(e), Name: "t", Args: "{}"})
	}
	if _, err := f.s.CommitRound(ctx, f.w(), loopapp.RoundWrite{Round: 1, Facts: loopdomain.RoundFacts{Node: n.ID}, Node: n}); err != nil {
		f.t.Fatalf("calls: %v", err)
	}
}

func (f *cfix) result(e kernel.ExecID, l kernel.LeaseRef, eff loopapp.Effect) loopapp.ResultWrite {
	n := f.node(wire.RoleTool)
	n.Parts = wire.Parts{wire.ToolResult{CallID: string(e), Status: wire.ToolOK, Content: "result"}}
	return loopapp.ResultWrite{Key: loopdomain.CallKey{Node: "a", Ordinal: f.n}, Exec: e, ExecLease: l, Effect: eff, Node: &n}
}

func recordAtomic(t *testing.T, s *subject) {
	f := copen(t, s)
	f.calls("x1", "x2")
	l := f.adopt("x1")
	bogus := kernel.LeaseRef{Key: kernel.ExecFenceKey("x2"), Gen: 999}
	before := f.head()
	_, err := s.RecordResults(ctx, f.w(), []loopapp.ResultWrite{f.result("x1", l, loopapp.EffectEnd), f.result("x2", bogus, loopapp.EffectEnd)})
	wantIs(t, err, loopapp.ErrFenced)
	if f.head() != before {
		t.Fatal("a refused RecordResults appended a node")
	}
	if err := s.HoldsExec(ctx, l); err != nil {
		t.Fatalf("a refused RecordResults released x1: %v", err)
	}
	rec, err := s.RecordResults(ctx, f.w(), []loopapp.ResultWrite{f.result("x1", l, loopapp.EffectEnd)})
	if err != nil || rec.Head != before+1 || len(rec.Refs) != 1 || rec.Refs[0].Seq != rec.Head {
		t.Fatalf("record = %+v, %v", rec, err)
	}
	wantIs(t, s.HoldsExec(ctx, l), loopapp.ErrFenced)
}

func backgroundOnce(t *testing.T, s *subject) {
	f := copen(t, s)
	f.calls("bg")
	l := f.adopt("bg")
	w := f.w()
	r := f.result("bg", l, loopapp.EffectBackground)
	r.Deferred = &tool.Deferred{Kind: tool.DeferBackground, Exec: "bg"}
	if _, err := s.RecordResults(ctx, w, []loopapp.ResultWrite{r}); err != nil {
		t.Fatal(err)
	}
	_, err := s.RecordResults(ctx, w, []loopapp.ResultWrite{r})
	wantIs(t, err, loopapp.ErrSeqConflict)
	if got := s.Enqueued(); !slices.Equal(got, []kernel.ExecID{"bg"}) {
		t.Fatalf("enqueued = %v, want one continuation", got)
	}
	wantIs(t, s.HoldsExec(ctx, l), loopapp.ErrFenced)
}

func askIdempotent(t *testing.T, s *subject) {
	f := copen(t, s)
	k := loopdomain.CallKey{Node: "a", Ordinal: 0}
	ask := loopapp.ResultWrite{Key: k, Exec: "q", Effect: loopapp.EffectAsk, Deferred: &tool.Deferred{Kind: tool.DeferQuestion,
		Intent: []byte(`{"kind":"question","prompts":[{"text":"pick","options":[{"label":"a"},{"label":"b"}]}]}`)}}
	before := f.head()
	for range 2 {
		if _, err := s.RecordResults(ctx, f.w(), []loopapp.ResultWrite{ask}); err != nil {
			t.Fatal(err)
		}
	}
	if s.Asks(k) != 1 {
		t.Fatalf("asks = %d, want 1", s.Asks(k))
	}
	if f.head() != before {
		t.Fatal("an ask appended a node")
	}
}

// Old TestCompactionConcurrentCommits and the conflict cases of
// TestCompactionRejectsInvalidAndFailedWork: a segment commits under the
// attempt's fence after the head its summary was planned at; a write
// since (a new message, another compaction) or a stale gen with the same
// head writes nothing. It returns where the kept node is numbered.
func commitSegment(t *testing.T, s *subject) {
	f := copen(t, s)
	for range 2 {
		if _, err := f.round(); err != nil {
			t.Fatal(err)
		}
	}
	planned := f.w()
	before, err := s.ReadMessages(ctx, s.Branch())
	if err != nil {
		t.Fatal(err)
	}
	node1, node2 := refOf(before.View.Entries, "node1"), refOf(before.View.Entries, "node2")
	head, no, err := s.CommitSegment(ctx, planned, wire.Segment{UpTo: node1, Summary: "sum"}, "node2")
	h, rerr := s.ReadMessages(ctx, s.Branch())
	if err != nil || rerr != nil || head != planned.Expected+1 || h.View.Head != head {
		t.Fatalf("commit: head %d, %v; read %v", head, err, rerr)
	}
	if h.Segment == nil || h.Segment.UpTo != node1 || h.Segment.Summary != "sum" || no != h.View.Entries[len(h.View.Entries)-1].No {
		t.Fatalf("segment %+v, keep no %d, nodes %+v", h.Segment, no, h.View.Entries)
	}
	// The same summary again, planned at the head before the first.
	_, _, err = s.CommitSegment(ctx, planned, wire.Segment{UpTo: node2, Summary: "late"}, "node2")
	wantIs(t, err, loopapp.ErrSeqConflict)
	stale := f.w()
	copen(t, s)
	_, _, err = s.CommitSegment(ctx, stale, wire.Segment{UpTo: node2, Summary: "late"}, "node2")
	wantIs(t, err, loopapp.ErrFenced)
	if h2, _ := s.ReadMessages(ctx, s.Branch()); h2.View.Head != head || h2.Segment.Summary != "sum" {
		t.Fatalf("a refused segment was written: %+v", h2.Segment)
	}
}
