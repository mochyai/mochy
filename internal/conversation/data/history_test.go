package data_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// randTree grows one tree by random steps: turns with hidden injections
// and closed tool calls, segments, forks of user and delegate branches
// (from the root, from ancestors' nodes) and deletes.
type randTree struct {
	f     *fixture
	rng   *rand.Rand
	tree  kernel.TreeID
	heads map[kernel.BranchID]kernel.Seq
	lease map[kernel.BranchID]kernel.LeaseRef
	users []kernel.BranchID // live user branches
	all   []kernel.BranchID // every branch not deleted, delegates too
	n     int
}

func growTree(t *testing.T, f *fixture, seed uint64, steps int) *randTree {
	t.Helper()
	g := &randTree{f: f, rng: rand.New(rand.NewPCG(seed, 0)), tree: f.tree(fmt.Sprint(seed)),
		heads: map[kernel.BranchID]kernel.Seq{}, lease: map[kernel.BranchID]kernel.LeaseRef{}}
	root := f.branch(fmt.Sprintf("%d-root", seed))
	f.openRoot(t, g.tree, root)
	g.added(t, root, true)
	for range steps {
		if len(g.users) == 0 {
			break // a delete climbed to the whole tree
		}
		switch k := g.rng.IntN(10); {
		case k < 5:
			g.turn(t)
		case k < 6:
			g.segment(t)
		case k < 9:
			g.fork(t)
		default:
			g.delete(t)
		}
	}
	return g
}

func (g *randTree) added(t *testing.T, b kernel.BranchID, user bool) {
	g.heads[b], g.lease[b] = 1, g.f.acquire(t, b)
	g.all = append(g.all, b)
	if user {
		g.users = append(g.users, b)
	}
}

func (g *randTree) id(s string) kernel.NodeID {
	g.n++
	return g.f.node(fmt.Sprintf("%s-%s%d", g.tree, s, g.n))
}

func (g *randTree) pick(bs []kernel.BranchID) kernel.BranchID { return bs[g.rng.IntN(len(bs))] }

func (g *randTree) append(t *testing.T, b kernel.BranchID, es ...wire.Entry) error {
	l := g.lease[b]
	head, err := g.f.append(b, g.heads[b], &l, es...)
	if err == nil {
		g.heads[b] = head
	}
	return err
}

// turn appends a user turn: maybe an injection, a user message, maybe a
// closed tool round, an answer whose size varies.
func (g *randTree) turn(t *testing.T) {
	var es []wire.Entry
	if g.rng.IntN(3) == 0 {
		es = append(es, wire.Node{ID: g.id("h"), Role: wire.RoleInjection, Parts: wire.Parts{wire.Text{Text: "<ctx>"}}})
	}
	es = append(es, user(g.id("u"), "q"))
	if g.rng.IntN(3) == 0 {
		c := fmt.Sprint("c", g.n)
		es = append(es, calls(g.id("c"), "r", c), results(g.id("t"), "r", c))
	}
	if g.rng.IntN(4) > 0 {
		es = append(es, assistant(g.id("a"), strings.Repeat("a", g.rng.IntN(64))))
	}
	if err := g.append(t, g.pick(g.all), es...); err != nil {
		t.Fatal(err)
	}
}

// closedNodes are the nodes on b's path a segment or fork may end at.
func (g *randTree) closedNodes(t *testing.T, b kernel.BranchID) []wire.PathEntry {
	var out []wire.PathEntry
	for _, n := range g.f.fold(t, b).Entries {
		if !slices.ContainsFunc(n.Entry.(wire.Node).Parts, func(p wire.Part) bool { _, ok := p.(wire.ToolCall); return ok }) {
			out = append(out, n)
		}
	}
	return out
}

// segment compacts a random branch through a random closed node; the
// writer refuses one that does not reach past the segment in effect.
func (g *randTree) segment(t *testing.T) {
	b := g.pick(g.all)
	ns := g.closedNodes(t, b)
	if len(ns) < 2 {
		return
	}
	n := ns[g.rng.IntN(len(ns)-1)]
	if err := g.append(t, b, wire.Segment{UpTo: n.Ref, Summary: "s"}); err != nil && !errors.Is(err, domain.ErrSegmentRange) {
		t.Fatal(err)
	}
}

func (g *randTree) fork(t *testing.T) {
	parent := g.pick(g.all)
	kind := wire.BranchUser
	if g.rng.IntN(5) == 0 {
		kind = wire.BranchDelegate
	}
	in := app.ForkInput{Owner: "owner", Parent: parent, Kind: kind, Child: g.f.branch(fmt.Sprintf("%s-b%d", g.tree, g.n)), Run: "run", Time: t0}
	g.n++
	ns := g.closedNodes(t, parent)
	switch {
	case kind == wire.BranchDelegate:
		// a delegate forks at its parent's last closed entry; a parent
		// closed nowhere past its genesis has none
		if v := g.f.fold(t, parent); v.LastClosed.Seq <= 1 {
			return
		}
	case len(ns) == 0 || g.rng.IntN(8) == 0:
		in.FromRoot = true
	default:
		in.At = ns[g.rng.IntN(len(ns))].Entry.(wire.Node).ID
	}
	g.f.do(t, func(r app.Repos) error {
		_, _, err := app.NewForkBranch().Do(context.Background(), r, in)
		return err
	})
	g.added(t, in.Child, kind == wire.BranchUser)
}

// delete deletes a live user branch other than the last one; the delete
// may still climb to every user branch and so the tree.
func (g *randTree) delete(t *testing.T) {
	if len(g.users) < 2 {
		return
	}
	b := g.pick(g.users)
	g.f.deleteBranch(t, b)
	m := g.read(t).m
	g.users, g.all = slices.DeleteFunc(g.users, func(x kernel.BranchID) bool { return m.Rows[x].Deleted }),
		slices.DeleteFunc(g.all, func(x kernel.BranchID) bool { return m.Rows[x].Deleted })
}

type treeRead struct {
	m    domain.TreeMap
	logs map[kernel.BranchID][]domain.LogEntry
}

// read is the tree's map and every branch's whole log, as the reads
// before the node index had them.
func (g *randTree) read(t *testing.T) treeRead {
	var x treeRead
	err := g.f.st.View(context.Background(), func(ctx context.Context, r app.Reads) (err error) {
		if x.m, _, err = r.Branches().Map(ctx, g.tree); err != nil {
			return err
		}
		x.logs = map[kernel.BranchID][]domain.LogEntry{}
		for b, row := range x.m.Rows {
			if x.logs[b], err = r.Branches().ReadLog(ctx, b, 1, row.Head); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// testHistoryMatchesWholeTreeRead: over random trees, every branch's
// history and the tree's rows read from the node index equal the
// algorithm that read every body of the tree.
func testHistoryMatchesWholeTreeRead(t *testing.T, f *fixture) {
	ctx := context.Background()
	var forks, hidden, segs, deleted, delegates int
	for seed := range uint64(10) {
		g := growTree(t, f, seed, 28)
		x := g.read(t)
		for b, row := range x.m.Rows {
			want, wantErr := oracleHistory(x.m, x.logs, b)
			got, err := f.st.BranchRows(ctx, "owner", b)
			if !errors.Is(err, wantErr) {
				t.Fatalf("seed %d %s: err %v, want %v", seed, b, err, wantErr)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("seed %d %s: history\n got %+v\nwant %+v", seed, b, got, want)
			}
			if row.Parent != "" {
				forks++
			}
			if row.Deleted {
				deleted++
			}
			if row.Kind == wire.BranchDelegate {
				delegates++
			}
			for _, le := range x.logs[b] {
				switch le.Raw.Type.Kind {
				case wire.KindSegment:
					segs++
				case wire.KindNode:
					if strings.Contains(string(le.Raw.Body), `"injection"`) {
						hidden++
					}
				}
			}
		}
		if len(g.users) == 0 {
			if _, err := f.st.TreeRows(ctx, "owner", g.tree); err == nil {
				t.Errorf("seed %d: a deleted tree read its rows", seed)
			}
			continue
		}
		want, err := oracleTreeRows(x.m, x.logs)
		if err != nil {
			t.Fatal(err)
		}
		got, err := f.st.TreeRows(ctx, "owner", g.tree)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("seed %d: tree rows %v\n got %+v\nwant %+v", seed, err, got, want)
		}
	}
	if forks == 0 || hidden == 0 || segs == 0 || deleted == 0 || delegates == 0 {
		t.Errorf("trees miss a shape: forks %d hidden %d segments %d deleted %d delegates %d", forks, hidden, segs, deleted, delegates)
	}
}

// bodyReads records the log ranges and body bytes a use case reads.
type bodyReads struct {
	app.BranchRepo
	ranges *[]domain.PrefixRef
	bytes  *int
}

func (r bodyReads) ReadLog(ctx context.Context, b kernel.BranchID, from, to kernel.Seq) ([]domain.LogEntry, error) {
	*r.ranges = append(*r.ranges, domain.PrefixRef{Branch: b, UpTo: to})
	es, err := r.BranchRepo.ReadLog(ctx, b, from, to)
	for _, e := range es {
		*r.bytes += len(e.Raw.Body)
	}
	return es, err
}

func (r bodyReads) ReadRange(ctx context.Context, b kernel.BranchID, from, to kernel.Seq) ([]wire.RawEntry, error) {
	*r.ranges = append(*r.ranges, domain.PrefixRef{Branch: b, UpTo: to})
	return r.BranchRepo.ReadRange(ctx, b, from, to)
}

// testHistoryReadsNoSiblingBodies: a branch's history reads the bodies of
// its own path's prefixes, each only up to where the path leaves it, and
// none of its siblings', which still get their options from the index.
func testHistoryReadsNoSiblingBodies(t *testing.T, f *fixture) {
	ctx := context.Background()
	tree, root, mid, leaf := f.tree("t"), f.branch("root"), f.branch("mid"), f.branch("leaf")
	big := strings.Repeat("x", 64<<10)
	f.openRoot(t, tree, root)
	lr := f.acquire(t, root)
	if _, err := f.append(root, 1, &lr, user(f.node("u"), "q"), assistant(f.node("a"), big)); err != nil {
		t.Fatal(err)
	}
	for i := range 4 {
		s := f.branch(fmt.Sprint("sib", i))
		f.fork(t, root, f.node("u"), s)
		ls := f.acquire(t, s)
		if _, err := f.append(s, 1, &ls, assistant(f.node(fmt.Sprint("sa", i)), big)); err != nil {
			t.Fatal(err)
		}
	}
	f.fork(t, root, f.node("u"), mid)
	lm := f.acquire(t, mid)
	if _, err := f.append(mid, 1, &lm, assistant(f.node("ma"), "m"), user(f.node("mu"), big)); err != nil {
		t.Fatal(err)
	}
	f.fork(t, mid, f.node("ma"), leaf)
	ll := f.acquire(t, leaf)
	if _, err := f.append(leaf, 1, &ll, user(f.node("lu"), "l")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		b    kernel.BranchID
		want []domain.PrefixRef
		rows int
	}{
		{root, []domain.PrefixRef{{Branch: root, UpTo: 3}}, 2},
		{leaf, []domain.PrefixRef{{Branch: root, UpTo: 2}, {Branch: mid, UpTo: 2}, {Branch: leaf, UpTo: 2}}, 3},
	} {
		var ranges []domain.PrefixRef
		var bytes int
		var h domain.History
		err := f.st.View(ctx, func(ctx context.Context, r app.Reads) (err error) {
			h, err = app.NewReadBranchRows(bodyReads{r.Branches(), &ranges, &bytes}).Do(ctx, "owner", c.b)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(ranges, c.want) {
			t.Errorf("%s read %v, want %v", c.b, ranges, c.want)
		}
		if limit := len(big) + 4<<10; bytes > limit {
			t.Errorf("%s read %d body bytes, want at most %d", c.b, bytes, limit)
		}
		if len(h.Rows) != c.rows || total(h.Rows[1]) != 6 {
			t.Errorf("%s: %d rows, second %+v", c.b, len(h.Rows), h.Rows[1].Siblings)
		}
	}
}

func total(r domain.Row) int {
	if r.Siblings == nil {
		return 0
	}
	return r.Siblings.Total
}

// testTreeReadsOnlyLiveCover: the whole-tree read reads each branch only
// as far as a live path shows it: a deleted branch up to where its live
// descendant forks, a deleted leaf and a delegate not at all.
func testTreeReadsOnlyLiveCover(t *testing.T, f *fixture) {
	ctx := context.Background()
	tree, root, live, mid, leaf := f.tree("t"), f.branch("root"), f.branch("live"), f.branch("mid"), f.branch("leaf")
	gone, sub := f.branch("gone"), f.branch("sub")
	big := strings.Repeat("x", 64<<10)
	f.openRoot(t, tree, root)
	lr := f.acquire(t, root)
	if _, err := f.append(root, 1, &lr, user(f.node("u"), "q"), assistant(f.node("a"), "a")); err != nil {
		t.Fatal(err)
	}
	f.fork(t, root, f.node("u"), live)
	ll := f.acquire(t, live)
	if _, err := f.append(live, 1, &ll, assistant(f.node("la"), "l")); err != nil {
		t.Fatal(err)
	}
	// mid is deleted under its live leaf: only its prefix up to m1 shows.
	f.fork(t, root, f.node("u"), mid)
	lm := f.acquire(t, mid)
	if _, err := f.append(mid, 1, &lm, assistant(f.node("m1"), "m"), user(f.node("m2"), big)); err != nil {
		t.Fatal(err)
	}
	f.fork(t, mid, f.node("m1"), leaf)
	lf := f.acquire(t, leaf)
	if _, err := f.append(leaf, 1, &lf, user(f.node("lu"), "l")); err != nil {
		t.Fatal(err)
	}
	f.fork(t, root, f.node("u"), gone)
	lg := f.acquire(t, gone)
	if _, err := f.append(gone, 1, &lg, assistant(f.node("ga"), big)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ctxDelegate(root, sub); err != nil {
		t.Fatal(err)
	}
	ls := f.acquire(t, sub)
	if _, err := f.append(sub, 1, &ls, user(f.node("su"), big)); err != nil {
		t.Fatal(err)
	}
	f.deleteBranch(t, mid)
	f.deleteBranch(t, gone)

	x := (&randTree{f: f, tree: tree}).read(t)
	for b, dead := range map[kernel.BranchID]bool{root: false, live: false, mid: true, leaf: false, gone: true} {
		if x.m.Rows[b].Deleted != dead {
			t.Fatalf("%s deleted %v, want %v", b, x.m.Rows[b].Deleted, dead)
		}
	}
	var ranges []domain.PrefixRef
	var bytes int
	var got []domain.Row
	err := f.st.View(ctx, func(ctx context.Context, r app.Reads) (err error) {
		got, err = app.NewReadTreeRows(r.Trees(), bodyReads{r.Branches(), &ranges, &bytes}).Do(ctx, "owner", tree)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(ranges, func(a, c domain.PrefixRef) int { return strings.Compare(string(a.Branch), string(c.Branch)) })
	want := []domain.PrefixRef{{Branch: leaf, UpTo: 2}, {Branch: live, UpTo: 2}, {Branch: mid, UpTo: 2}, {Branch: root, UpTo: 3}}
	if !reflect.DeepEqual(ranges, want) {
		t.Errorf("read %v, want %v", ranges, want)
	}
	if limit := 4 << 10; bytes > limit {
		t.Errorf("read %d body bytes, want at most %d", bytes, limit)
	}
	wantRows, err := oracleTreeRows(x.m, x.logs)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, wantRows) {
		t.Errorf("rows\n got %+v\nwant %+v", got, wantRows)
	}
}

// TestNodeRoleBackfill: the migration gives every node written before it
// the role of its log entry, a hidden injection included.
func TestNodeRoleBackfill(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{conversationdata.Migrations()}, func(t *testing.T, db store.DB) {
		f := newFixture(db, "bf")
		root := f.branch("r")
		f.openRoot(t, f.tree("t"), root)
		l := f.acquire(t, root)
		hidden := wire.Node{ID: f.node("h"), Role: wire.RoleInjection, Parts: wire.Parts{wire.Text{Text: "<ctx>"}}}
		if _, err := f.append(root, 1, &l, hidden, user(f.node("u"), "q\x00 \\u0000"), calls(f.node("c"), "r", "c1"),
			results(f.node("t"), "r", "c1"), assistant(f.node("a"), "a")); err != nil {
			t.Fatal(err)
		}
		mig, err := os.ReadFile("migrations/" + string(db.Engine()) + "/0004_node_role.sql")
		if err != nil {
			t.Fatal(err)
		}
		_, backfill, ok := strings.Cut(string(mig), ";\n")
		if !ok {
			t.Fatal("no backfill statement")
		}
		ctx := context.Background()
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			if _, err := query.Of(tx).Exec("UPDATE conv_nodes SET role = '' WHERE branch = ?", root); err != nil {
				return err
			}
			_, err := query.Of(tx).Exec(backfill)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		got := map[kernel.NodeID]wire.Role{}
		if err := db.Read(ctx, func(_ context.Context, s store.Snapshot) error {
			rs, err := query.Of(s).Query("SELECT id, role FROM conv_nodes WHERE branch = ?", root)
			if err != nil {
				return err
			}
			defer rs.Close()
			for rs.Next() {
				var id kernel.NodeID
				var r wire.Role
				if err := rs.Scan(&id, &r); err != nil {
					return err
				}
				got[id] = r
			}
			return rs.Err()
		}); err != nil {
			t.Fatal(err)
		}
		want := map[kernel.NodeID]wire.Role{f.node("h"): wire.RoleInjection, f.node("u"): wire.RoleUser,
			f.node("c"): wire.RoleAssistant, f.node("t"): wire.RoleTool, f.node("a"): wire.RoleAssistant}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("roles = %v, want %v", got, want)
		}
	})
}
