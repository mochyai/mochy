package app

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

type running map[kernel.BranchID]bool

func mustAppendAs(t *testing.T, f *fake, b kernel.BranchID, expected kernel.Seq, es ...wire.Entry) kernel.Seq {
	t.Helper()
	l := acquire(t, f, b)
	head, err := appendAs(f, b, expected, &l, es...)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Do(context.Background(), func(r Repos) error { return r.Leases().Release(context.Background(), l) }); err != nil {
		t.Fatal(err)
	}
	return head
}

func rowsByID(rows []domain.Row) map[kernel.NodeID]domain.Row {
	out := map[kernel.NodeID]domain.Row{}
	for _, r := range rows {
		out[r.Node.ID] = r
	}
	return out
}

// A root edit (FromRoot) forks before the first node: both first users get
// <1/2>, and BranchForked carries AtNo 0.
func TestForkFromRoot(t *testing.T) {
	t.Parallel()
	f := newFake()
	openRoot(t, f, "t", "a")
	mustAppendAs(t, f, "a", 1, user("u1", "first"), answer("a1", "ok", false))
	fact, _, err := fork(f, ForkInput{Owner: "o", Parent: "a", FromRoot: true, Kind: wire.BranchUser, Child: "b", Time: t0})
	if err != nil {
		t.Fatal(err)
	}
	if fact.At != (wire.NodeRef{Branch: "a", Seq: 1}) || fact.AtNo != 0 {
		t.Errorf("fact = %+v", fact)
	}
	mustAppendAs(t, f, "b", 1, user("u2", "edited"))
	rows, err := NewReadTreeRows(f.read().Trees(), f.read().Branches()).Do(context.Background(), "o", "t")
	if err != nil {
		t.Fatal(err)
	}
	byID := rowsByID(rows)
	for _, id := range []kernel.NodeID{"u1", "u2"} {
		if r := byID[id]; r.Siblings == nil || r.Siblings.Total != 2 || r.ParentNo != 0 {
			t.Errorf("%s: %+v", id, r)
		}
	}
	if byID["a1"].ParentNo != byID["u1"].No {
		t.Errorf("a1 parent %d, want %d", byID["a1"].ParentNo, byID["u1"].No)
	}
}

// Forking at a node with an open call keeps the call open on the child.
func TestForkAtOpenNode(t *testing.T) {
	t.Parallel()
	f := newFake()
	openRoot(t, f, "t", "a")
	mustAppendAs(t, f, "a", 1, user("u1", "q"), answer("a1", "", false, "c1"), toolResult("t1", "c1"))
	fact, _, err := fork(f, ForkInput{Owner: "o", Parent: "a", At: "a1", Kind: wire.BranchUser, Child: "b", Time: t0})
	if err != nil {
		t.Fatal(err)
	}
	if fact.AtNo != 2 {
		t.Errorf("AtNo = %d, want 2", fact.AtNo)
	}
	v, _ := f.read().Branches().WriteView(context.Background(), "b")
	if len(v.OpenCalls) != 1 || v.LastClosed != (wire.NodeRef{Branch: "a", Seq: 2}) {
		t.Errorf("child view = %+v", v)
	}
	if fv, _ := NewFoldBranch(f.read().Branches()).Do(context.Background(), "b"); len(fv.OpenCalls) != 1 || fv.LastClosed != v.LastClosed {
		t.Errorf("child fold = %+v", fv)
	}
}

func titleOf(t *testing.T, f *fake, b kernel.BranchID) *domain.Title {
	t.Helper()
	m, err := f.read().Metas().Get(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	return m.Title()
}

// The first visible user turn names an untitled tree once, as a TitleSet
// fact; a hidden first message does not; an explicit title stays. How the
// title is cut is domain's TestAutoTitle.
func TestAppendNamesAnUntitledTreeOnce(t *testing.T) {
	t.Parallel()
	f := newFake()
	openRoot(t, f, "t", "a")
	head := mustAppendAs(t, f, "a", 1, hidden("h1"))
	if got := titleOf(t, f, "a"); got != nil {
		t.Fatalf("hidden message named the tree: %+v", got)
	}
	head = mustAppendAs(t, f, "a", head, user("u1", "plan the trip"))
	want := domain.Title{Text: "plan the trip", Source: wire.TitleAuto}
	if got := titleOf(t, f, "a"); got == nil || *got != want {
		t.Fatalf("title = %+v, want %+v", got, want)
	}
	mustAppendAs(t, f, "a", head, user("u2", "another"))
	if got := titleOf(t, f, "a"); *got != want {
		t.Errorf("second user retitled: %+v", got)
	}
	var sets int
	for _, fc := range f.facts() {
		if _, ok := fc.(wire.TitleSet); ok {
			sets++
		}
	}
	if sets != 1 {
		t.Errorf("TitleSet facts = %d, want 1", sets)
	}
	g := newFake()
	explicit := domain.Title{Text: "Explore auth", Source: wire.TitleUser}
	it := item("k", "", exported(t, 2))
	it.Title = explicit.Text
	r := importOne(t, importer(g, newHolds()), kernel.Principal{Owner: "o"}, it)
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	if got := titleOf(t, g, r.Branch); got == nil || *got != explicit {
		t.Errorf("explicit title = %+v", got)
	}
}

// Conversation row 46: leaf(main) is the newest entry below main's tail;
// a tree id is ErrBranchNotFound.
func TestResolveLeafUseCase(t *testing.T) {
	t.Parallel()
	f := newFake()
	openRoot(t, f, "t", "main")
	mustAppendAs(t, f, "main", 1, user("q", "q"), answer("a", "a", false))
	for _, c := range []struct{ child, parent, at kernel.BranchID }{{"older", "main", "a"}, {"newer", "older", "o1"}} {
		if _, _, err := fork(f, ForkInput{Owner: "o", Parent: c.parent, At: kernel.NodeID(c.at), Kind: wire.BranchUser,
			Child: c.child, Time: t0}); err != nil {
			t.Fatal(err)
		}
		mustAppendAs(t, f, c.child, 1, user(string(c.child[:1])+"1", "x"))
	}
	if _, _, err := fork(f, ForkInput{Owner: "o", Parent: "main", At: "q", Kind: wire.BranchUser, Child: "beside", Time: t0}); err != nil {
		t.Fatal(err)
	}
	u := NewResolveLeaf(f.read().Branches())
	if got, err := u.Do(context.Background(), "o", "main", nil); err != nil || got != "newer" {
		t.Errorf("leaf(main) = %q, %v", got, err)
	}
	if got, err := u.Do(context.Background(), "o", "main", running{"main": true}); err != nil || got != "main" {
		t.Errorf("leaf(running main) = %q, %v", got, err)
	}
	if _, err := u.Do(context.Background(), "o", "t", nil); !errors.Is(err, domain.ErrBranchNotFound) {
		t.Errorf("leaf(tree id) = %v", err)
	}
	if _, err := u.Do(context.Background(), "intruder", "main", nil); !errors.Is(err, domain.ErrTreeNotFound) {
		t.Errorf("leaf(other owner) = %v", err)
	}
}

// The old /tree addresses a tree by one of its branches: any live branch
// of it reads the whole tree's rows, as ReadTreeRows does; another owner's
// branch is ErrTreeNotFound, a deleted or unknown one ErrBranchDeleted.
func TestReadBranchTreeRows(t *testing.T) {
	t.Parallel()
	f, _ := deleteFixture(t)
	want, err := NewReadTreeRows(f.read().Trees(), f.read().Branches()).Do(context.Background(), "o", "t")
	if err != nil {
		t.Fatal(err)
	}
	u := NewReadBranchTreeRows(f.read().Branches())
	for _, b := range []kernel.BranchID{"a", "b", "d"} {
		got, err := u.Do(context.Background(), "o", b)
		if err != nil || len(got) != len(want) || len(got) == 0 {
			t.Errorf("rows by %s = %d rows, %v; want %d", b, len(got), err, len(want))
		}
	}
	if _, err := u.Do(context.Background(), "x", "b"); !errors.Is(err, domain.ErrTreeNotFound) {
		t.Errorf("other owner: %v, want ErrTreeNotFound", err)
	}
	if _, err := u.Do(context.Background(), "o", "zz"); !errors.Is(err, domain.ErrBranchDeleted) {
		t.Errorf("unknown: %v, want ErrBranchDeleted", err)
	}
	if _, err := deleteIn(f, running{"a": true}, "o", "b"); err != nil {
		t.Fatal(err)
	}
	u = NewReadBranchTreeRows(f.read().Branches())
	if _, err := u.Do(context.Background(), "o", "b"); !errors.Is(err, domain.ErrBranchDeleted) {
		t.Errorf("deleted: %v, want ErrBranchDeleted", err)
	}
	if _, err := u.Do(context.Background(), "o", "a"); err != nil {
		t.Errorf("live branch after a sibling's delete: %v", err)
	}
}

func TestReadTreeMapRows(t *testing.T) {
	t.Parallel()
	f, _ := deleteFixture(t)
	u := NewReadTreeMapRows(f.read().Trees(), f.read().Branches())

	byTree, treeRowsGot, err := u.Do(context.Background(), "o", "t")
	if err != nil || byTree.Tree != "t" || len(treeRowsGot) == 0 {
		t.Fatalf("by tree = %v %d %v", byTree.Tree, len(treeRowsGot), err)
	}
	byBranch, branchRowsGot, err := u.Do(context.Background(), "o", "b")
	if err != nil || byBranch.Tree != "t" || len(branchRowsGot) != len(treeRowsGot) {
		t.Fatalf("by branch = %v %d %v", byBranch.Tree, len(branchRowsGot), err)
	}
	if _, _, err := u.Do(context.Background(), "x", "b"); !errors.Is(err, domain.ErrTreeNotFound) {
		t.Errorf("foreign branch = %v, want ErrTreeNotFound", err)
	}
	if _, _, err := u.Do(context.Background(), "o", "zz"); !errors.Is(err, domain.ErrTreeNotFound) {
		t.Errorf("unknown id = %v, want ErrTreeNotFound", err)
	}
	if _, err := deleteIn(f, running{"a": true}, "o", "b"); err != nil {
		t.Fatal(err)
	}
	u = NewReadTreeMapRows(f.read().Trees(), f.read().Branches())
	if _, _, err := u.Do(context.Background(), "o", "b"); !errors.Is(err, domain.ErrTreeNotFound) {
		t.Errorf("deleted branch = %v, want ErrTreeNotFound", err)
	}
	if m, _, err := u.Do(context.Background(), "o", "a"); err != nil || m.Tree != "t" {
		t.Errorf("live branch after sibling delete = %v, %v", m.Tree, err)
	}
}
