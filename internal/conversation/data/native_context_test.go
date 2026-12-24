package data_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// TestNativeContextEntries runs the cases of context entries stored as
// entries of their own kind on both engines; cases share one instance, so
// each uses IDs of its own.
func TestNativeContextEntries(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{conversationdata.Migrations()}, func(t *testing.T, db store.DB) {
		for _, c := range []struct {
			name string
			fn   func(*testing.T, *fixture)
		}{
			{"EntryAtClosedPoint", testContextEntryAtClosedPoint},
			{"SegmentEndsOnCommittedEntry", testSegmentEndsOnCommittedContextEntry},
			{"SegmentEndsOnEntryInBatch", testSegmentEndsOnContextEntryInBatch},
			{"DelegateFork", testDelegateForkAtContextEntry},
			{"InstructionsHash", testInstructionsHashAcrossKinds},
			{"RowsKeepNumbers", testRowsKeepNumbersAroundContextEntries},
			{"Import", testImportContextEntries},
			{"SnapshotsOfSupersededNodes", testSnapshotsOfSupersededNodes},
		} {
			t.Run(c.name, func(t *testing.T) { c.fn(t, newFixture(db, "ctx"+c.name)) })
		}
	})
}

func ctxEpoch(instructions string, tools ...wire.ToolRef) wire.ContextEpochEntry {
	return wire.ContextEpochEntry{ContextEpoch: wire.ContextEpoch{Instructions: instructions, Tools: tools,
		Reason: wire.EpochReasonInitial}, Text: "env"}
}

func ctxDelta(set *string, tools ...wire.ToolRef) wire.ContextDeltaEntry {
	return wire.ContextDeltaEntry{ContextDelta: wire.ContextDelta{SetInstructions: set, AddTools: tools}, Text: "changed"}
}

func legacyEpoch(id kernel.NodeID, instructions string, tools ...wire.ToolRef) wire.Node {
	return wire.Node{ID: id, Role: wire.RoleInjection, Parts: wire.Parts{wire.Text{Text: "env"}},
		ContextEpoch: &wire.ContextEpoch{Instructions: instructions, Tools: tools, Reason: wire.EpochReasonInitial}}
}

func legacyDelta(id kernel.NodeID, set *string, tools ...wire.ToolRef) wire.Node {
	return wire.Node{ID: id, Role: wire.RoleInjection, ContextDelta: &wire.ContextDelta{SetInstructions: set, AddTools: tools}}
}

func superseded(n wire.Node) wire.Node { n.Superseded = true; return n }

func strPtr(s string) *string { return &s }

// noOf is the No of node id on v's timeline, 0 when it is not there.
func noOf(v wire.PathView, id kernel.NodeID) int64 {
	for _, e := range v.Entries {
		if n, ok := e.Entry.(wire.Node); ok && n.ID == id {
			return e.No
		}
	}
	return 0
}

func (f *fixture) ctxDelegate(parent, child kernel.BranchID) (wire.BranchForked, error) {
	var fact wire.BranchForked
	err := f.atomic().Do(context.Background(), func(r app.Repos) (err error) {
		fact, _, err = app.NewForkBranch().Do(context.Background(), r, app.ForkInput{Owner: "owner", Parent: parent,
			Kind: wire.BranchDelegate, Child: child, Run: "run", Time: t0})
		return err
	})
	return fact, err
}

func (f *fixture) ctxMap(t *testing.T, tree kernel.TreeID) domain.TreeMap {
	t.Helper()
	var m domain.TreeMap
	if err := f.st.View(context.Background(), func(ctx context.Context, r app.Reads) (err error) {
		m, _, err = r.Branches().Map(ctx, tree)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return m
}

func (f *fixture) ctxRows(t *testing.T, owner kernel.OwnerID, b kernel.BranchID) domain.History {
	t.Helper()
	h, err := f.conv.BranchRows(context.Background(), owner, b)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// ctxCursorHash is the instructions hash of b's raw history as /history
// resolves it, reading pages of limit entries.
func (f *fixture) ctxCursorHash(t *testing.T, b kernel.BranchID, limit int) string {
	t.Helper()
	var h string
	if err := f.st.View(context.Background(), func(ctx context.Context, r app.Reads) error {
		c, err := app.NewReadHistory(r.Branches()).From(ctx, "owner", b, wire.NodeRef{})
		if err != nil {
			return err
		}
		page, next, err := c.Read(ctx, limit)
		if err != nil {
			return err
		}
		h, _, err = c.ContextState(ctx, page, next != nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return h
}

// testContextEntryAtClosedPoint: a context entry appended at a closed
// point moves the head but takes no number, writes no node row, leaves the
// leaf on the last message, publishes no message fact and becomes the last
// closed point; raw history returns it as stored. While a call is open it
// is refused.
func testContextEntryAtClosedPoint(t *testing.T, f *fixture) {
	ctx := context.Background()
	tree, root := f.tree("t"), f.branch("r")
	f.openRoot(t, tree, root)
	l := f.acquire(t, root)
	if _, err := f.append(root, 1, &l, user(f.node("u1"), "q"), assistant(f.node("a1"), "a")); err != nil {
		t.Fatal(err)
	}
	nodeRows := func() int { return f.count(t, "SELECT COUNT(*) FROM conv_nodes WHERE branch = ?", root) }
	nodeIndexLen := func() int {
		var idx []domain.IndexNode
		if err := f.st.View(ctx, func(ctx context.Context, r app.Reads) (err error) {
			idx, err = r.Branches().NodeIndex(ctx, tree)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return len(idx)
	}
	factsBefore := len(f.rec.all())
	epoch := ctxEpoch("sys")
	if head, err := f.append(root, 3, &l, epoch); err != nil || head != 4 {
		t.Fatalf("append epoch: head %d, %v", head, err)
	}
	at := wire.NodeRef{Branch: root, Seq: 4}
	v := f.fold(t, root)
	if len(v.Entries) != 3 || v.Entries[2].Ref != at || v.Entries[2].No != 0 || v.Entries[1].No == 0 {
		t.Fatalf("timeline = %+v, want u1, a1 numbered and the epoch at %v without a number", v.Entries, at)
	}
	if !reflect.DeepEqual(v.Entries[2].Entry, epoch) {
		t.Errorf("folded epoch = %#v, want %#v", v.Entries[2].Entry, epoch)
	}
	if v.LastClosed != at || v.Head != 4 {
		t.Errorf("head %d, last closed %v; want 4, %v", v.Head, v.LastClosed, at)
	}
	if n, idxLen := nodeRows(), nodeIndexLen(); n != 2 || idxLen != 2 {
		t.Errorf("node rows = %d, NodeIndex len = %d; want 2, 2", n, idxLen)
	}
	if leaf, err := f.conv.Leaf(ctx, root); err != nil || leaf != f.node("a1") {
		t.Errorf("leaf = %q, %v; want a1", leaf, err)
	}
	for _, fact := range f.rec.all()[factsBefore:] {
		if _, ok := fact.(wire.MessageCommitted); ok {
			t.Errorf("context entry published %+v", fact)
		}
	}
	var page []wire.PathEntry
	if err := f.st.View(ctx, func(ctx context.Context, r app.Reads) (err error) {
		page, _, err = app.NewReadHistory(r.Branches()).Do(ctx, "owner", root, wire.NodeRef{}, 0)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(page) != 3 || page[2].Ref != at || !reflect.DeepEqual(page[2].Entry, epoch) {
		t.Errorf("raw history = %+v, want the epoch last as stored", page)
	}

	if _, err := f.append(root, 4, &l, calls(f.node("c1"), "run", "k1")); err != nil {
		t.Fatal(err)
	}
	for _, e := range []wire.Entry{ctxDelta(nil), ctxEpoch("other")} {
		if _, err := f.append(root, 5, &l, e); !errors.Is(err, domain.ErrToolCallOpen) {
			t.Errorf("%s over an open call: %v, want %v", e.Type().Kind, err, domain.ErrToolCallOpen)
		}
	}
	delta := ctxDelta(strPtr("x"))
	if head, err := f.append(root, 5, &l, results(f.node("t1"), "run", "k1"), delta); err != nil || head != 7 {
		t.Fatalf("delta after the result: head %d, %v", head, err)
	}
	if v := f.fold(t, root); v.LastClosed != (wire.NodeRef{Branch: root, Seq: 7}) || nodeRows() != 4 || nodeIndexLen() != 4 {
		t.Errorf("last closed %v, %d node rows, %d index rows; want %s:7 and 4", v.LastClosed, nodeRows(), nodeIndexLen(), root)
	}
	if err := f.st.View(ctx, func(ctx context.Context, r app.Reads) (err error) {
		page, _, err = app.NewReadHistory(r.Branches()).Do(ctx, "owner", root, wire.NodeRef{}, 0)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(page) != 6 || page[5].Ref != (wire.NodeRef{Branch: root, Seq: 7}) || !reflect.DeepEqual(page[5].Entry, delta) {
		t.Errorf("raw history after delta = %+v, want the delta last as stored", page)
	}
}

// checkSegmentOnEntry: b's segment in effect, at seg, ends on the context
// entry at end, and the context starts at keep, the first message after it.
func (f *fixture) checkSegmentOnEntry(t *testing.T, b kernel.BranchID, seg, end wire.NodeRef, keep kernel.NodeID) {
	t.Helper()
	v := f.fold(t, b)
	if v.Segment == nil || v.Segment.Ref != seg || v.Segment.Segment.UpTo != end {
		t.Fatalf("folded segment = %+v, want at %v up to %v", v.Segment, seg, end)
	}
	want := &domain.SegmentView{ID: wire.FormatRef(seg), UpTo: end, Summary: "sum"}
	if got := app.SegmentOf(v); !reflect.DeepEqual(got, want) {
		t.Errorf("SegmentOf = %+v, want %+v", got, want)
	}
	h, err := f.conv.ReadMessages(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(h.Segment, want) {
		t.Errorf("ReadMessages segment = %+v, want %+v", h.Segment, want)
	}
	if got, no := f.ctxRows(t, "owner", b).ContextStart, noOf(v, keep); no == 0 || got != no {
		t.Errorf("ContextStart = %d, want %s's No %d", got, keep, no)
	}
}

// testSegmentEndsOnCommittedContextEntry: a compaction may end on a
// committed context entry.
func testSegmentEndsOnCommittedContextEntry(t *testing.T, f *fixture) {
	root := f.branch("r")
	f.openRoot(t, f.tree("t"), root)
	l := f.acquire(t, root)
	if _, err := f.append(root, 1, &l, user(f.node("u1"), "q"), assistant(f.node("a1"), "a"), ctxDelta(nil),
		user(f.node("u2"), "q2"), assistant(f.node("a2"), "a2")); err != nil {
		t.Fatal(err)
	}
	end := wire.NodeRef{Branch: root, Seq: 4}
	var head kernel.Seq
	var keptNo int64
	f.do(t, func(r app.Repos) (err error) {
		head, keptNo, err = app.AppendSegment(context.Background(), r, root, 6, &l, wire.Segment{UpTo: end, Summary: "sum"}, f.node("u2"))
		return err
	})
	if head != 7 || keptNo != noOf(f.fold(t, root), f.node("u2")) {
		t.Fatalf("AppendSegment = head %d, kept No %d", head, keptNo)
	}
	f.checkSegmentOnEntry(t, root, wire.NodeRef{Branch: root, Seq: 7}, end, f.node("u2"))
}

// testSegmentEndsOnContextEntryInBatch: a compaction may end on a context
// entry committed in the same batch.
func testSegmentEndsOnContextEntryInBatch(t *testing.T, f *fixture) {
	root := f.branch("r")
	f.openRoot(t, f.tree("t"), root)
	l := f.acquire(t, root)
	if _, err := f.append(root, 1, &l, user(f.node("u1"), "q"), assistant(f.node("a1"), "a")); err != nil {
		t.Fatal(err)
	}
	end := wire.NodeRef{Branch: root, Seq: 4}
	if head, err := f.append(root, 3, &l, ctxDelta(nil), user(f.node("u2"), "q2"), assistant(f.node("a2"), "a2"),
		wire.Segment{UpTo: end, Summary: "sum"}); err != nil || head != 7 {
		t.Fatalf("batch: head %d, %v", head, err)
	}
	f.checkSegmentOnEntry(t, root, wire.NodeRef{Branch: root, Seq: 7}, end, f.node("u2"))
}

// testDelegateForkAtContextEntry: a delegate fork of a branch closed
// nowhere past its genesis is ErrNoClosedForkPoint and writes no branch;
// at a closed node the fact names that node; at a context entry the log
// and the branch row fork at the entry while the fact names the last node
// before it on the parent's path.
func testDelegateForkAtContextEntry(t *testing.T, f *fixture) {
	tree, root := f.tree("t"), f.branch("r")
	branchRows := func(b kernel.BranchID) int { return f.count(t, "SELECT COUNT(*) FROM conv_branches WHERE id = ?", b) }
	f.openRoot(t, tree, root)
	if _, err := f.ctxDelegate(root, f.branch("d0")); !errors.Is(err, domain.ErrNoClosedForkPoint) || branchRows(f.branch("d0")) != 0 {
		t.Errorf("delegate of a fresh root: %v, %d rows; want %v and none", err, branchRows(f.branch("d0")), domain.ErrNoClosedForkPoint)
	}
	l := f.acquire(t, root)
	if _, err := f.append(root, 1, &l, user(f.node("u1"), "q"), assistant(f.node("a1"), "a")); err != nil {
		t.Fatal(err)
	}
	edit := f.branch("edit")
	f.do(t, func(r app.Repos) error {
		_, _, err := app.NewForkBranch().Do(context.Background(), r, app.ForkInput{Owner: "owner", Parent: root,
			FromRoot: true, Kind: wire.BranchUser, Child: edit, Run: "run", Time: t0})
		return err
	})
	if _, err := f.ctxDelegate(edit, f.branch("d1")); !errors.Is(err, domain.ErrNoClosedForkPoint) || branchRows(f.branch("d1")) != 0 {
		t.Errorf("delegate of a root edit with no node: %v, %d rows; want %v and none", err, branchRows(f.branch("d1")), domain.ErrNoClosedForkPoint)
	}

	rv := f.fold(t, root)
	atNode := wire.NodeRef{Branch: root, Seq: 3}
	fact, err := f.ctxDelegate(root, f.branch("d2"))
	if err != nil {
		t.Fatal(err)
	}
	want := wire.BranchForked{Owner: "owner", Tree: tree, Branch: f.branch("d2"), Parent: root, At: atNode,
		AtNo: noOf(rv, f.node("a1")), Kind: wire.BranchDelegate, Origin: wire.ForkDelegation, Run: "run"}
	if fact != want {
		t.Errorf("fact at a node = %+v, want %+v", fact, want)
	}

	c := f.branch("c")
	f.fork(t, root, f.node("u1"), c)
	lc := f.acquire(t, c)
	if _, err := f.append(c, 1, &lc, ctxEpoch("sys"), calls(f.node("m1"), "run", "k1")); err != nil {
		t.Fatal(err)
	}
	d := f.branch("d3")
	fact, err = f.ctxDelegate(c, d)
	if err != nil {
		t.Fatal(err)
	}
	want = wire.BranchForked{Owner: "owner", Tree: tree, Branch: d, Parent: c, At: wire.NodeRef{Branch: root, Seq: 2},
		AtNo: noOf(rv, f.node("u1")), Kind: wire.BranchDelegate, Origin: wire.ForkDelegation, Run: "run"}
	if fact != want {
		t.Errorf("fact at a context entry = %+v, want %+v", fact, want)
	}
	logAt := wire.NodeRef{Branch: c, Seq: 2}
	m := f.ctxMap(t, tree)
	if got := m.Rows[f.branch("d2")].ForkAt; got != atNode {
		t.Errorf("node delegate's row fork point = %v, want %v", got, atNode)
	}
	if got := m.Rows[d].ForkAt; got != logAt {
		t.Errorf("row fork point = %v, want %v", got, logAt)
	}
	g, err := wire.Upcast(f.log(t, d)[0].Raw)
	if err != nil {
		t.Fatal(err)
	}
	if fk, ok := g.(wire.Forked); !ok || fk.At != logAt || fk.Parent != c {
		t.Errorf("genesis = %+v, want a fork of %s at %v", g, c, logAt)
	}
	dv := f.fold(t, d)
	if len(dv.Entries) != 2 || dv.Entries[1].Ref != logAt || dv.LastClosed != logAt || len(dv.OpenCalls) != 0 {
		t.Errorf("delegate path = %+v, want u1 then the epoch, closed at it", dv)
	}
}

// testInstructionsHashAcrossKinds: /messages and /history resolve the same
// instructions hash over native entries, legacy nodes and both mixed;
// superseded legacy nodes are skipped and empty instructions hash to
// sha256(""). The cursor keeps its state across pages.
func testInstructionsHashAcrossKinds(t *testing.T, f *fixture) {
	ha, hb := wire.InstructionsHash("a"), wire.InstructionsHash("b")
	for i, c := range []struct {
		name string
		es   func(id func(string) kernel.NodeID) []wire.Entry
		want string
	}{
		{"native only", func(func(string) kernel.NodeID) []wire.Entry {
			return []wire.Entry{ctxEpoch("a"), ctxDelta(strPtr("b"))}
		}, hb},
		{"legacy only", func(id func(string) kernel.NodeID) []wire.Entry {
			return []wire.Entry{legacyEpoch(id("e"), "a"), legacyDelta(id("d"), strPtr("b"))}
		}, hb},
		{"legacy epoch then native delta", func(id func(string) kernel.NodeID) []wire.Entry {
			return []wire.Entry{legacyEpoch(id("e"), "a"), ctxDelta(strPtr("b"))}
		}, hb},
		{"native epoch then legacy delta", func(id func(string) kernel.NodeID) []wire.Entry {
			return []wire.Entry{ctxEpoch("a"), legacyDelta(id("d"), strPtr("b"))}
		}, hb},
		{"native epoch replaces legacy", func(id func(string) kernel.NodeID) []wire.Entry {
			return []wire.Entry{legacyEpoch(id("e"), "x"), legacyDelta(id("d"), strPtr("y")), ctxEpoch("a")}
		}, ha},
		{"superseded legacy delta", func(id func(string) kernel.NodeID) []wire.Entry {
			return []wire.Entry{ctxEpoch("a"), superseded(legacyDelta(id("d"), strPtr("b")))}
		}, ha},
		{"empty instructions", func(func(string) kernel.NodeID) []wire.Entry {
			return []wire.Entry{ctxEpoch("a"), ctxDelta(strPtr(""))}
		}, wire.InstructionsHash("")},
		{"no epoch", func(func(string) kernel.NodeID) []wire.Entry {
			return []wire.Entry{ctxDelta(strPtr("b"))}
		}, ""},
	} {
		id := func(s string) kernel.NodeID { return f.node(fmt.Sprintf("%d-%s", i, s)) }
		b := f.branch(fmt.Sprint("b", i))
		f.openRoot(t, f.tree(fmt.Sprint("t", i)), b)
		l := f.acquire(t, b)
		es := append([]wire.Entry{user(id("u"), "q")}, c.es(id)...)
		es = append(es, assistant(id("a1"), "r"), user(id("u2"), "q2"), assistant(id("a2"), "r2"))
		if _, err := f.append(b, 1, &l, es...); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := f.ctxRows(t, "owner", b).InstructionsHash; got != c.want {
			t.Errorf("%s: /messages hash %q, want %q", c.name, got, c.want)
		}
		for _, limit := range []int{1, 2, 100} {
			if got := f.ctxCursorHash(t, b, limit); got != c.want {
				t.Errorf("%s: /history hash in pages of %d %q, want %q", c.name, limit, got, c.want)
			}
		}
	}

	// Delta on the newest page and epoch on an older page: the cursor keeps the
	// delta's hash across the page boundary until the epoch resolves it.
	b := f.branch("cross-page")
	f.openRoot(t, f.tree("t-cross-page"), b)
	l := f.acquire(t, b)
	if _, err := f.append(b, 1, &l, user(f.node("cp-u1"), "q1"), ctxEpoch("a"), assistant(f.node("cp-a1"), "r1"),
		user(f.node("cp-u2"), "q2"), ctxDelta(strPtr("b")), assistant(f.node("cp-a2"), "r2")); err != nil {
		t.Fatal(err)
	}
	if got := f.ctxCursorHash(t, b, 2); got != hb {
		t.Errorf("cross-page /history hash = %q, want %q", got, hb)
	}
}

// testRowsKeepNumbersAroundContextEntries: context entries take no message
// number, so /messages rows number and parent the messages as stored, the
// message after a context entry parented on the one before it, and PointByNo
// still resolves every message number to its node.
func testRowsKeepNumbersAroundContextEntries(t *testing.T, f *fixture) {
	root := f.branch("r")
	f.openRoot(t, f.tree("t"), root)
	l := f.acquire(t, root)
	ids := []kernel.NodeID{f.node("u1"), f.node("a1"), f.node("u2"), f.node("a2")}
	if _, err := f.append(root, 1, &l, user(ids[0], "q"), ctxEpoch("a"), assistant(ids[1], "r"),
		ctxDelta(strPtr("b")), user(ids[2], "q2"), assistant(ids[3], "r2")); err != nil {
		t.Fatal(err)
	}
	v := f.fold(t, root)
	rows := f.ctxRows(t, "owner", root).Rows
	if len(rows) != len(ids) {
		t.Fatalf("%d rows, want %d", len(rows), len(ids))
	}
	var parent int64
	for i, r := range rows {
		if r.Node.ID != ids[i] || r.No != noOf(v, ids[i]) || r.No == 0 || r.ParentNo != parent {
			t.Errorf("row %d = %s No %d parent %d; want %s No %d parent %d", i, r.Node.ID, r.No, r.ParentNo,
				ids[i], noOf(v, ids[i]), parent)
		}
		var pt app.NodePoint
		if err := f.st.View(context.Background(), func(ctx context.Context, rd app.Reads) (err error) {
			pt, err = rd.Branches().PointByNo(ctx, r.No)
			return err
		}); err != nil || pt.ID != ids[i] || pt.Ref != r.Ref {
			t.Errorf("PointByNo(%d) = %+v, %v; want %s at %v", r.No, pt, err, ids[i], r.Ref)
		}
		parent = r.No
	}
}

// testImportContextEntries: legacy context nodes and native context entries
// both import verbatim (validating tool refs and CAS snapshots, remapping
// SegmentID, assigning Nos only to Node entries, and returning Duplicate+Nos on
// retry); receipts are checked before first-write validation and conflicts
// return ErrImportKeyConflict.
func testImportContextEntries(t *testing.T, f *fixture) {
	ctx := context.Background()
	owner := kernel.OwnerID(f.id + "-o")
	trees := func() int { return f.count(t, "SELECT COUNT(*) FROM conv_trees WHERE owner = ?", owner) }
	receipts := func() int { return f.count(t, "SELECT COUNT(*) FROM conv_imports WHERE owner = ?", owner) }

	legacy := f.importItem("legacy", "", encodeAll(t, user("x1", "q"), legacyEpoch("x2", "a"),
		assistant("x3", "r"), legacyDelta("x4", strPtr("b"))))
	first := f.importAs(owner, legacy)
	if first.Err != nil || first.Duplicate || len(first.Nos) != 4 {
		t.Fatalf("legacy import: %+v", first)
	}
	v := f.fold(t, first.Branch)
	if len(v.Entries) != 4 {
		t.Fatalf("imported timeline = %+v", v.Entries)
	}
	if n, ok := v.Entries[1].Entry.(wire.Node); !ok || n.Role != wire.RoleInjection || n.ContextEpoch == nil || n.ContextEpoch.Instructions != "a" {
		t.Errorf("imported epoch = %#v, want the legacy node kept", v.Entries[1].Entry)
	}
	if got := f.ctxRows(t, owner, first.Branch).InstructionsHash; got != wire.InstructionsHash("b") {
		t.Errorf("imported hash = %q", got)
	}
	if again := f.importAs(owner, legacy); again.Err != nil || !again.Duplicate || !slices.Equal(again.Nos, first.Nos) {
		t.Errorf("legacy repeat = %+v, want %v", again, first.Nos)
	}

	// An unknown "text" field inside an embedded legacy payload is ignored on
	// decode so the key hash matches the clean payload and retries duplicate.
	withText := append([]wire.RawEntry(nil), legacy.Raw...)
	var body map[string]any
	if err := json.Unmarshal(withText[1].Body, &body); err != nil {
		t.Fatal(err)
	}
	body["context_epoch"].(map[string]any)["text"] = "smuggled"
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	withText[1].Body = b
	if again := f.importAs(owner, f.importItem("legacy", "", withText)); again.Err != nil || !again.Duplicate || !slices.Equal(again.Nos, first.Nos) {
		t.Errorf("legacy repeat with extra embedded text = %+v, want duplicate %v", again, first.Nos)
	}

	// First-write import of a legacy payload carrying an extra "text" field
	// succeeds (unknown field ignored on decode) and retries as Duplicate with
	// the same Nos under both the raw-with-text and clean payloads.
	firstExtra := f.importAs(owner, f.importItem("legacy-extra-text", "", withText))
	if firstExtra.Err != nil || firstExtra.Duplicate || len(firstExtra.Nos) != 4 {
		t.Fatalf("first-write legacy with extra embedded text = %+v, want 4 Nos", firstExtra)
	}
	if again := f.importAs(owner, f.importItem("legacy-extra-text", "", withText)); again.Err != nil || !again.Duplicate || !slices.Equal(again.Nos, firstExtra.Nos) {
		t.Errorf("retry with extra embedded text = %+v, want duplicate %v", again, firstExtra.Nos)
	}
	if again := f.importAs(owner, f.importItem("legacy-extra-text", "", legacy.Raw)); again.Err != nil || !again.Duplicate || !slices.Equal(again.Nos, firstExtra.Nos) {
		t.Errorf("retry with clean payload after extra-text first write = %+v, want duplicate %v", again, firstExtra.Nos)
	}

	// Native import with missing CAS snapshot or malformed ToolRef is refused
	// and writes no tree or receipt.
	snapRead := wire.ToolSnapshot{Hash: f.id + "-imp-read", Name: "Read", Desc: "read", ParamsJSON: json.RawMessage(`{}`), CompatVersion: 1}
	snapWrite := wire.ToolSnapshot{Hash: f.id + "-imp-write", Name: "Write", Desc: "write", ParamsJSON: json.RawMessage(`{}`), CompatVersion: 1}
	readRef := wire.ToolRef{Name: snapRead.Name, Hash: snapRead.Hash}
	writeRef := wire.ToolRef{Name: snapWrite.Name, Hash: snapWrite.Hash}
	nt, nr := trees(), receipts()
	for name, raw := range map[string][]wire.RawEntry{
		"missing-cas-epoch": encodeAll(t, user("m1", "q"), ctxEpoch("a", readRef), assistant("m2", "r")),
		"missing-cas-delta": encodeAll(t, user("m3", "q"), ctxDelta(strPtr("b"), writeRef), assistant("m4", "r")),
		"bad-epoch-ref":     encodeAll(t, user("m5", "q"), ctxEpoch("a", wire.ToolRef{Name: "Read"})),
		"bad-delta-ref":     encodeAll(t, user("m6", "q"), ctxDelta(nil, wire.ToolRef{Hash: "h1"})),
	} {
		if r := f.importAs(owner, f.importItem("bad-"+name, "", raw)); !errors.Is(r.Err, domain.ErrImportMalformed) {
			t.Errorf("%s: %+v, want %v", name, r, domain.ErrImportMalformed)
		}
	}
	if trees() != nt || receipts() != nr {
		t.Errorf("refused native imports wrote: %d trees (was %d), %d receipts (was %d)", trees(), nt, receipts(), nr)
	}

	// Native import verbatim onto a new tree: bundled CAS snapshots persist,
	// SegmentID remaps after Segment (empty stays empty, missing-segment
	// non-empty stays as-is), only Node entries consume Nos, and retry returns
	// Duplicate + identical Nos.
	nativeEntries := encodeAll(t,
		user("y1", "q1"),
		wire.ContextEpochEntry{
			ContextEpoch: wire.ContextEpoch{
				SegmentID:        "missing-src:9",
				Tools:            []wire.ToolRef{readRef},
				Instructions:     "a",
				InstructionsHash: wire.InstructionsHash("a"),
				Reason:           wire.EpochReasonCompaction,
			},
			Text: "env-a",
		},
		assistant("y2", "r1"),
		ctxDelta(strPtr("b"), writeRef),
		user("y3", "q2"),
		wire.Segment{UpTo: wire.NodeRef{Branch: "src", Seq: 5}, Summary: "sum"},
		wire.ContextEpochEntry{
			ContextEpoch: wire.ContextEpoch{
				SegmentID:        "src:7",
				Tools:            []wire.ToolRef{readRef},
				Instructions:     "c",
				InstructionsHash: wire.InstructionsHash("c"),
				Reason:           wire.EpochReasonCompaction,
			},
			Text: "env-c",
		},
		wire.ContextEpochEntry{
			ContextEpoch: wire.ContextEpoch{
				Instructions:     "d",
				InstructionsHash: wire.InstructionsHash("d"),
				Reason:           wire.EpochReasonCompatVersion,
			},
			Text: "env-d",
		},
		assistant("y4", "r2"),
	)
	nativeItem := f.importItem("native-tree", "", nativeEntries)
	nativeItem.ToolSnapshots = []wire.ToolSnapshot{snapRead, snapWrite}
	gotNative := f.importAs(owner, nativeItem)
	if gotNative.Err != nil || gotNative.Duplicate || len(gotNative.Nos) != 4 {
		t.Fatalf("native import = %+v, want 4 Nos for 4 Node entries", gotNative)
	}
	nv := f.fold(t, gotNative.Branch)
	if len(nv.Entries) != 8 {
		t.Fatalf("native imported timeline len = %d, want 8 (4 nodes + 4 context entries)", len(nv.Entries))
	}
	if ep0, ok := nv.Entries[1].Entry.(wire.ContextEpochEntry); !ok || ep0.SegmentID != "missing-src:9" || ep0.Text != "env-a" || nv.Entries[1].No != 0 {
		t.Errorf("native entry 1 = %+v, want verbatim epoch preserving missing-src:9 with No=0", nv.Entries[1])
	}
	if d1, ok := nv.Entries[3].Entry.(wire.ContextDeltaEntry); !ok || d1.Text != "changed" || nv.Entries[3].No != 0 {
		t.Errorf("native entry 3 = %+v, want verbatim delta with No=0", nv.Entries[3])
	}
	wantSegRef := wire.NodeRef{Branch: gotNative.Branch, Seq: 7}
	if nv.Segment == nil || nv.Segment.Ref != wantSegRef || nv.Segment.Segment.UpTo != (wire.NodeRef{Branch: gotNative.Branch, Seq: 5}) {
		t.Errorf("native imported segment = %+v, want ref=%v upTo=%s:5", nv.Segment, wantSegRef, gotNative.Branch)
	}
	if ep2, ok := nv.Entries[5].Entry.(wire.ContextEpochEntry); !ok || ep2.SegmentID != wire.FormatRef(wantSegRef) || ep2.Text != "env-c" {
		t.Errorf("native entry 5 = %+v, want SegmentID remapped to %s", nv.Entries[5], wire.FormatRef(wantSegRef))
	}
	if ep3, ok := nv.Entries[6].Entry.(wire.ContextEpochEntry); !ok || ep3.SegmentID != "" || ep3.Text != "env-d" {
		t.Errorf("native entry 6 = %+v, want empty SegmentID preserved", nv.Entries[6])
	}
	if got := f.ctxRows(t, owner, gotNative.Branch).InstructionsHash; got != wire.InstructionsHash("d") {
		t.Errorf("native imported hash = %q, want %q", got, wire.InstructionsHash("d"))
	}
	if again := f.importAs(owner, nativeItem); again.Err != nil || !again.Duplicate || !slices.Equal(again.Nos, gotNative.Nos) {
		t.Errorf("native repeat = %+v, want duplicate %v", again, gotNative.Nos)
	}
	if conflict := f.importAs(owner, f.importItem("native-tree", "", encodeAll(t, user("z", "different")))); !errors.Is(conflict.Err, domain.ErrImportKeyConflict) {
		t.Errorf("native key conflict = %+v, want %v", conflict, domain.ErrImportKeyConflict)
	}

	// Native import appended onto an existing branch shifts Segment.UpTo and
	// SegmentID past the target's head.
	target := first.Branch
	headBefore := f.fold(t, target).Head
	appendItem := f.importItem("native-onto-branch", target, encodeAll(t,
		user("a1", "more"),
		ctxDelta(strPtr("e"), writeRef),
		user("a2", "kept"),
		wire.Segment{UpTo: wire.NodeRef{Branch: "src", Seq: 3}, Summary: "sum2"},
		wire.ContextEpochEntry{
			ContextEpoch: wire.ContextEpoch{
				SegmentID:        "src:5",
				Tools:            []wire.ToolRef{readRef},
				Instructions:     "f",
				InstructionsHash: wire.InstructionsHash("f"),
				Reason:           wire.EpochReasonCompaction,
			},
			Text: "env-f",
		},
		assistant("a3", "reply"),
	))
	gotAppend := f.importAs(owner, appendItem)
	if gotAppend.Err != nil || gotAppend.Duplicate || len(gotAppend.Nos) != 3 {
		t.Fatalf("native append onto branch = %+v, want 3 Nos", gotAppend)
	}
	av := f.fold(t, target)
	wantAppendSeg := wire.NodeRef{Branch: target, Seq: headBefore + 4}
	if av.Segment == nil || av.Segment.Ref != wantAppendSeg || av.Segment.Segment.UpTo != (wire.NodeRef{Branch: target, Seq: headBefore + 2}) {
		t.Errorf("appended segment = %+v, want ref=%v upTo=%s:%d", av.Segment, wantAppendSeg, target, headBefore+2)
	}
	if ep, ok := av.Entries[len(av.Entries)-2].Entry.(wire.ContextEpochEntry); !ok || ep.SegmentID != wire.FormatRef(wantAppendSeg) {
		t.Errorf("appended epoch = %+v, want SegmentID %s", av.Entries[len(av.Entries)-2], wire.FormatRef(wantAppendSeg))
	}

	// Receipt lookup runs before first-write format validation: a stored receipt
	// answers an identical retry with Duplicate+Nos even if the content would be
	// rejected on first write, and mismatched content returns ErrImportKeyConflict.
	badRaw := encodeAll(t, user("r1", "q"), ctxEpoch("a", wire.ToolRef{Name: "Read"}))
	later := f.importItem("later", "", badRaw)
	ik, _, err := domain.NewImportKey("src", later.Key, later.ImportContent)
	if err != nil {
		t.Fatal(err)
	}
	tree, root := f.tree("later"), f.branch("later")
	f.openRoot(t, tree, root)
	nos := []int64{41}
	f.do(t, func(r app.Repos) error {
		_, err := r.Imports().Insert(ctx, domain.ImportReceipt{Key: ik, Owner: owner, Tree: tree, Branch: root, Nos: nos})
		return err
	})
	got := f.importAs(owner, later)
	if got.Err != nil || !got.Duplicate || got.Tree != tree || got.Branch != root || !slices.Equal(got.Nos, nos) {
		t.Errorf("retry of a receipt's content = %+v, want a repeat of %s/%s %v", got, tree, root, nos)
	}
	other := f.importItem("later", "", encodeAll(t, ctxDelta(nil)))
	if r := f.importAs(owner, other); !errors.Is(r.Err, domain.ErrImportKeyConflict) {
		t.Errorf("other content under the receipt's key: %+v, want %v", r, domain.ErrImportKeyConflict)
	}
}

// testSnapshotsOfSupersededNodes: ReadMessages loads the tool snapshots
// every stored context entry references, a superseded legacy node's and
// native entries' included.
func testSnapshotsOfSupersededNodes(t *testing.T, f *fixture) {
	ctx := context.Background()
	var snaps []wire.ToolSnapshot
	refs := map[string]wire.ToolRef{}
	for _, s := range []string{"old-epoch", "old-delta", "epoch", "legacy-delta", "delta"} {
		snap := wire.ToolSnapshot{Hash: f.id + "-h-" + s, Name: "T" + s, Desc: s, CompatVersion: 1}
		snaps = append(snaps, snap)
		refs[s] = wire.ToolRef{Name: snap.Name, Hash: snap.Hash}
	}
	f.do(t, func(r app.Repos) error { return app.PutSnapshots(ctx, r, snaps, t0) })
	root := f.branch("r")
	f.openRoot(t, f.tree("t"), root)
	l := f.acquire(t, root)
	if _, err := f.append(root, 1, &l, user(f.node("u1"), "q"),
		superseded(legacyEpoch(f.node("e0"), "x", refs["old-epoch"])),
		superseded(legacyDelta(f.node("d0"), nil, refs["old-delta"])),
		assistant(f.node("a1"), "r"), ctxEpoch("a", refs["epoch"]), legacyDelta(f.node("d1"), nil, refs["legacy-delta"]),
		ctxDelta(nil, refs["delta"]), user(f.node("u2"), "q2")); err != nil {
		t.Fatal(err)
	}
	h, err := f.conv.ReadMessages(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]wire.ToolSnapshot{}
	for _, s := range snaps {
		want[s.Hash] = s
	}
	if !reflect.DeepEqual(h.Snapshots, want) {
		t.Errorf("snapshots = %v, want %v", h.Snapshots, want)
	}
}
