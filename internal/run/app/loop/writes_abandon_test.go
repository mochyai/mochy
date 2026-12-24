package loop_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	msgwire "github.com/mochyai/mochy/internal/msg/wire"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/tool"
)

// gen is one attempt's writer on the subject's branch.
type gen struct {
	t *testing.T
	s *subject
	l kernel.LeaseRef
}

func (g gen) w() loopapp.Write {
	h, err := g.s.ReadMessages(g.t.Context(), subjectBranch)
	if err != nil {
		g.t.Fatal(err)
	}
	return loopapp.Write{Ref: loopdomain.AttemptRef{Run: subjectRun, Lease: g.l}, Owner: subjectOwner, Tree: subjectTree,
		Branch: subjectBranch, Exec: subjectExec, RootRun: subjectRun, RootBranch: subjectBranch, AdmitKey: "k", Expected: h.View.Head}
}

func genAssistant(_ *testing.T, id kernel.NodeID, text string, calls ...string) msgwire.Node {
	parts := msgwire.Parts{msgwire.Text{Text: text}}
	for _, c := range calls {
		parts = append(parts, msgwire.ToolCall{CallID: c, Name: "t", Args: "{}"})
	}
	return msgwire.Node{ID: id, Role: msgwire.RoleAssistant, Origin: msgwire.Origin{Run: subjectRun}, Parts: parts}
}

func toolNode(_ *testing.T, id kernel.NodeID, call string) *msgwire.Node {
	n := loopapp.ResultNode(id, subjectRun, call, "t", "result", false)
	return &n
}

func (g gen) round(n int, nd msgwire.Node) (kernel.Seq, error) {
	res, err := g.s.CommitRound(g.t.Context(), g.w(), loopapp.RoundWrite{Round: n,
		Facts: loopdomain.RoundFacts{Node: nd.ID, Stop: loopdomain.StopEndTurn}, Node: nd})
	return res.Head, err
}

// durableChunks counts the run's stream chunks in the store.
func (s *subject) durableChunks() int {
	var n int
	s.inTx(func(ctx context.Context, tx store.Tx) error {
		cs, err := s.d.ExecStore.Bind(tx).Stream().ReadRange(ctx, subjectExec, 1, 1000)
		n = len(cs)
		return err
	})
	return n
}

// TestAbandonedAttemptWritesNothing (port of TestAbandonedAttemptWritesNothing
// and TestAbandonedAttemptAsksMountsAndMovesNothing): an attempt holds a
// round mid-stream with a call adopted, then another process takes its
// writer and subjectExec keys over while it still runs (the old system's
// in-process release is gone, D-r2-1: the gen is the fence). Every later
// write of that attempt is fenced and moves no history, stream, question
// or delivery; a new gen finishes and the final reply appears once.
func TestAbandonedAttemptWritesNothing(t *testing.T) {
	t.Parallel()
	matrix.Fresh(t, migrations, func(t *testing.T, fresh func(t *testing.T) store.DB) {
		abandoned(t, newSubject(t, fresh(t)))
	})
}

func abandoned(t *testing.T, s *subject) {
	ctx := t.Context()
	a := gen{t: t, s: s, l: s.TakeLease()}
	if _, err := s.OpenStream(ctx, a.w(), 1, loopapp.Resume{}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.round(1, genAssistant(t, "a", "working", "x1", "bg")); err != nil {
		t.Fatal(err)
	}
	execs, err := s.AdoptExecs(ctx, a.w(), []loopapp.ExecStart{{Key: loopdomain.CallKey{Node: "a"}, Exec: "x1"}})
	if err != nil {
		t.Fatal(err)
	}
	x1 := execs["x1"]
	// Round 2 streams; it is cut when the process lets the attempt go.
	w := a.w()
	w.StreamUpTo = s.Emit(w.Ref, runevent.NewTextMessageContent("m", "shown"))
	if err := s.FlushStream(ctx, w); err != nil {
		t.Fatal(err)
	}
	before, chunks := w.Expected, s.durableChunks()

	storetest.TakeOver(t, s.d.DB, a.l.Key, true)
	storetest.TakeOver(t, s.d.DB, x1.Key, true)
	clear(s.adopted)

	fenced := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, loopapp.ErrFenced) {
			t.Errorf("%s after the release = %v, want ErrFenced", what, err)
		}
	}
	w = a.w()
	_, err = a.round(2, genAssistant(t, "p", "partial"))
	fenced("CommitRound", err)
	_, err = s.RecordResults(ctx, w, []loopapp.ResultWrite{{Key: loopdomain.CallKey{Node: "a"}, Exec: "x1",
		ExecLease: x1, Effect: loopapp.EffectEnd, Node: toolNode(t, "r1", "x1")}})
	fenced("RecordResults", err)
	ask := loopapp.ResultWrite{Key: loopdomain.CallKey{Node: "a", Ordinal: 1}, Exec: "q", Effect: loopapp.EffectAsk,
		Deferred: &tool.Deferred{Kind: tool.DeferQuestion,
			Intent: []byte(`{"kind":"question","prompts":[{"text":"pick","options":[{"label":"a"},{"label":"b"}]}]}`)}}
	_, err = s.RecordResults(ctx, w, []loopapp.ResultWrite{ask})
	fenced("EffectAsk", err)
	bg := loopapp.ResultWrite{Key: loopdomain.CallKey{Node: "a", Ordinal: 1}, Exec: "bg", Effect: loopapp.EffectBackground,
		Node: toolNode(t, "r2", "bg"), Deferred: &tool.Deferred{Kind: tool.DeferBackground, Exec: "bg"}}
	_, err = s.RecordResults(ctx, w, []loopapp.ResultWrite{bg})
	fenced("EffectBackground", err)
	_, err = s.AdoptExecs(ctx, w, []loopapp.ExecStart{{Key: loopdomain.CallKey{Node: "a", Ordinal: 1}, Exec: "bg"}})
	fenced("AdoptExecs", err)
	fenced("x1", s.HoldsExec(ctx, x1))
	_, err = s.OpenStream(ctx, w, 2, loopapp.Resume{})
	fenced("OpenStream", err)
	w.StreamUpTo = s.Emit(w.Ref, runevent.NewTextMessageContent("m", " cut"))
	fenced("FlushStream", s.FlushStream(ctx, w))

	// Run any queued chunk now; a fenced stream fails its writers, not the Tx.
	if err := s.d.ExecStore.Batcher().Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if h := a.w().Expected; h != before {
		t.Errorf("history head %d, want %d: an abandoned write landed", h, before)
	}
	if n := s.durableChunks(); n != chunks {
		t.Errorf("durable chunks %d, want %d", n, chunks)
	}
	if n := s.Asks(ask.Key); n != 0 {
		t.Errorf("questions %d, want none", n)
	}
	if got := s.Enqueued(); len(got) != 0 {
		t.Errorf("background deliveries %v, want none", got)
	}
	// A new gen takes over, the other process having died, and finishes.
	b := gen{t: t, s: s, l: s.TakeLease()}
	if _, err := s.OpenStream(ctx, b.w(), 2, loopapp.Resume{}); err != nil {
		t.Fatal(err)
	}
	execs, err = s.AdoptExecs(ctx, b.w(), []loopapp.ExecStart{{Key: loopdomain.CallKey{Node: "a"}, Exec: "x1"},
		{Key: loopdomain.CallKey{Node: "a", Ordinal: 1}, Exec: "bg"}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.RecordResults(ctx, b.w(), []loopapp.ResultWrite{
		{Key: loopdomain.CallKey{Node: "a"}, Exec: "x1", ExecLease: execs["x1"], Effect: loopapp.EffectEnd, Node: toolNode(t, "r1", "x1")},
		{Key: loopdomain.CallKey{Node: "a", Ordinal: 1}, Exec: "bg", ExecLease: execs["bg"], Effect: loopapp.EffectEnd, Node: toolNode(t, "r2", "bg")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.round(2, genAssistant(t, "f", "final reply")); err != nil {
		t.Fatal(err)
	}
	h, err := s.ReadMessages(ctx, subjectBranch)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, n := range messagesOf(t, h) {
		texts = append(texts, n.Msg.Content)
	}
	if got := strings.Join(texts, "|"); strings.Count(got, "final reply") != 1 || strings.Contains(got, "partial") {
		t.Fatalf("history %q, want the final reply once and no partial", got)
	}
}

// TestEventLogTakenOverMidDrainStopsStale: once B has taken the subjectBranch over,
// whatever A still emits during its drain writes nothing to the stream.
func TestEventLogTakenOverMidDrainStopsStale(t *testing.T) {
	t.Parallel()
	matrix.Fresh(t, migrations, func(t *testing.T, fresh func(t *testing.T) store.DB) {
		s := newSubject(t, fresh(t))
		ctx := t.Context()
		a := gen{t: t, s: s, l: s.TakeLease()}
		if _, err := s.OpenStream(ctx, a.w(), 1, loopapp.Resume{}); err != nil {
			t.Fatal(err)
		}
		wa := a.w()
		b := gen{t: t, s: s, l: s.TakeLease()}
		if _, err := s.OpenStream(ctx, b.w(), 1, loopapp.Resume{}); err != nil {
			t.Fatal(err)
		}
		before := s.durableChunks()
		wa.StreamUpTo = s.Emit(wa.Ref, runevent.NewTextMessageContent("m", "stale"))
		if err := s.FlushStream(ctx, wa); !errors.Is(err, loopapp.ErrFenced) {
			t.Fatalf("A's FlushStream = %v, want ErrFenced", err)
		}
		if err := s.d.ExecStore.Batcher().Flush(ctx); err != nil {
			t.Fatal(err)
		}
		if n := s.durableChunks(); n != before {
			t.Fatalf("durable chunks %d, want %d: A's emit landed", n, before)
		}
		for _, c := range s.Chunks() {
			if strings.Contains(c.Event.Delta, "stale") {
				t.Fatalf("follower reads A's chunk %+v", c)
			}
		}
	})
}
