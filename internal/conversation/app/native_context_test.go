package app

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

func assistantNode(id, s string) wire.Node {
	return wire.Node{ID: kernel.NodeID(id), Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: s}}}
}

func openCallNode(id, callID string, run kernel.RunID) wire.Node {
	return wire.Node{ID: kernel.NodeID(id), Role: wire.RoleAssistant, Origin: wire.Origin{Run: run},
		Parts: wire.Parts{wire.ToolCall{CallID: callID, Name: "Agent", Args: "{}"}}}
}

func delegateOf(parent, child kernel.BranchID) ForkInput {
	return ForkInput{Owner: "o", Parent: parent, Kind: wire.BranchDelegate, Child: child, Run: "r", Time: t0}
}

// A delegate fork of a branch closed nowhere past its genesis is refused
// by the domain, and the fact's message lookup reads nothing for it: a
// fresh root, and a fork from the root that has no node yet.
func TestDelegateForkWithoutClosedPointReadsNothing(t *testing.T) {
	t.Parallel()
	f := newFake()
	openRoot(t, f, "t", "a")
	if _, _, err := fork(f, delegateOf("a", "d1")); !errors.Is(err, domain.ErrNoClosedForkPoint) {
		t.Errorf("delegate of a fresh root: %v, want %v", err, domain.ErrNoClosedForkPoint)
	}
	l := acquire(t, f, "a")
	if _, err := appendAs(f, "a", 1, &l, user("n1", "q"), assistantNode("n2", "a")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fork(f, ForkInput{Owner: "o", Parent: "a", FromRoot: true, Kind: wire.BranchUser, Child: "u", Time: t0}); err != nil {
		t.Fatal(err)
	}
	if v, err := f.read().Branches().WriteView(context.Background(), "u"); err != nil || v.LastClosed != (wire.NodeRef{Branch: "a", Seq: 1}) {
		t.Fatalf("root edit's view: %+v, %v; want it closed at the root's genesis", v, err)
	}
	if _, _, err := fork(f, delegateOf("u", "d2")); !errors.Is(err, domain.ErrNoClosedForkPoint) {
		t.Errorf("delegate of a root edit with no node: %v, want %v", err, domain.ErrNoClosedForkPoint)
	}
	if f.lastNodeAt != 0 {
		t.Errorf("LastNodeAt read %d times, want none", f.lastNodeAt)
	}
	for _, b := range []kernel.BranchID{"d1", "d2"} {
		if _, ok := f.st.branches[b]; ok {
			t.Errorf("refused delegate %s was written", b)
		}
	}
}

// A delegate fork at a closed node gives the fact it always gave: the node
// and its number, found with one index read.
func TestDelegateForkAtNodeFact(t *testing.T) {
	t.Parallel()
	f := newFake()
	openRoot(t, f, "t", "a")
	l := acquire(t, f, "a")
	if _, err := appendAs(f, "a", 1, &l, user("n1", "q"), assistantNode("n2", "a")); err != nil {
		t.Fatal(err)
	}
	no := f.st.nodes["n2"].no
	fact, _, err := fork(f, delegateOf("a", "d"))
	if err != nil {
		t.Fatal(err)
	}
	at := wire.NodeRef{Branch: "a", Seq: 3}
	want := wire.BranchForked{Owner: "o", Tree: "t", Branch: "d", Parent: "a", At: at, AtNo: no,
		Kind: wire.BranchDelegate, Origin: wire.ForkDelegation, Run: "r"}
	if fact != want {
		t.Errorf("fact = %+v, want %+v", fact, want)
	}
	if f.lastNodeAt != 1 {
		t.Errorf("LastNodeAt read %d times, want 1", f.lastNodeAt)
	}
	if got := f.st.branches["d"].row.ForkAt; got != at {
		t.Errorf("branch row fork point = %v, want %v", got, at)
	}
}

// A delegate fork whose parent last closed on a context entry, with no
// node of its own before it, forks the log at the entry while the fact
// names the ancestor's node the parent grew from.
func TestDelegateForkAtContextEntryFact(t *testing.T) {
	t.Parallel()
	f := newFake()
	openRoot(t, f, "t", "a")
	la := acquire(t, f, "a")
	if _, err := appendAs(f, "a", 1, &la, user("n1", "q"), assistantNode("n2", "a")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fork(f, ForkInput{Owner: "o", Parent: "a", At: "n1", Kind: wire.BranchUser, Child: "c", Time: t0}); err != nil {
		t.Fatal(err)
	}
	lc := acquire(t, f, "c")
	epoch := wire.ContextEpochEntry{ContextEpoch: wire.ContextEpoch{Instructions: "sys"}, Text: "env"}
	if _, err := appendAs(f, "c", 1, &lc, epoch, openCallNode("m1", "k1", "r")); err != nil {
		t.Fatal(err)
	}
	f.lastNodeAt = 0
	fact, _, err := fork(f, delegateOf("c", "d"))
	if err != nil {
		t.Fatal(err)
	}
	logAt := wire.NodeRef{Branch: "c", Seq: 2}
	want := wire.BranchForked{Owner: "o", Tree: "t", Branch: "d", Parent: "c", At: wire.NodeRef{Branch: "a", Seq: 2},
		AtNo: f.st.nodes["n1"].no, Kind: wire.BranchDelegate, Origin: wire.ForkDelegation, Run: "r"}
	if fact != want {
		t.Errorf("fact = %+v, want %+v", fact, want)
	}
	if f.lastNodeAt != 2 {
		t.Errorf("LastNodeAt read %d times, want one per prefix (2)", f.lastNodeAt)
	}
	d := f.st.branches["d"]
	g, err := wire.Upcast(d.log[0])
	if err != nil {
		t.Fatal(err)
	}
	if fk, ok := g.(wire.Forked); !ok || fk.At != logAt || d.row.ForkAt != logAt {
		t.Errorf("delegate genesis %+v, row fork point %v; want both at %v", g, d.row.ForkAt, logAt)
	}
	v, err := NewFoldBranch(f.read().Branches()).Do(context.Background(), "d")
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Entries) != 2 || v.Entries[1].Ref != logAt || v.LastClosed != logAt || len(v.OpenCalls) != 0 {
		t.Errorf("delegate path = %+v, want n1 then the epoch, closed at it", v)
	}
}

// A context entry writes no node, so the index and the leaf stay as the
// last message left them and no message fact is published.
func TestContextEntryWritesNoNode(t *testing.T) {
	t.Parallel()
	f := newFake()
	openRoot(t, f, "t", "a")
	l := acquire(t, f, "a")
	if _, err := appendAs(f, "a", 1, &l, user("n1", "q")); err != nil {
		t.Fatal(err)
	}
	nodes, facts := len(f.st.nodes), len(f.facts())
	delta := wire.ContextDeltaEntry{ContextDelta: wire.ContextDelta{DisableTools: []string{"Bash"}}}
	if head, err := appendAs(f, "a", 2, &l, delta); err != nil || head != 3 {
		t.Fatalf("append delta: head %d, %v", head, err)
	}
	if len(f.st.nodes) != nodes || len(f.facts()) != facts {
		t.Errorf("nodes %d (was %d), facts %d (was %d)", len(f.st.nodes), nodes, len(f.facts()), facts)
	}
	v := f.st.branches["a"].view
	if v.Leaf != "n1" || v.LastClosed != (wire.NodeRef{Branch: "a", Seq: 3}) {
		t.Errorf("view = %+v, want leaf n1 and last closed a:3", v)
	}
}
