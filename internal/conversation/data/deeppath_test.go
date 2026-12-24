package data_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// countedSnap is a read snapshot whose query surface counts statements.
type countedSnap struct {
	store.Snapshot
	query.Q
	n *int
}

func (c countedSnap) Exec(s string, args ...any) (query.Result, error) {
	*c.n++
	return c.Q.Exec(s, args...)
}

func (c countedSnap) Query(s string, args ...any) (query.Rows, error) {
	*c.n++
	return c.Q.Query(s, args...)
}

func (c countedSnap) QueryRow(s string, args ...any) query.Row {
	*c.n++
	return c.Q.QueryRow(s, args...)
}

// chain is a path of depth branches in one tree: the first holds perLevel
// user nodes, and each next one forks at the tail of the one before and adds
// perLevel of its own. It returns the branches, shallowest first.
func (f *fixture) chain(t *testing.T, tree kernel.TreeID, name string, depth, perLevel int) []kernel.BranchID {
	t.Helper()
	bs := make([]kernel.BranchID, depth)
	var tail kernel.NodeID // the last node of the level before
	for i := range bs {
		bs[i] = f.branch(fmt.Sprintf("%s-%d", name, i))
		if i == 0 {
			f.openRoot(t, tree, bs[i])
		} else {
			f.fork(t, bs[i-1], tail, bs[i])
		}
		es := make([]wire.Entry, perLevel)
		for j := range es {
			id := f.node(fmt.Sprintf("%s-%d-%d", name, i, j))
			es[j], tail = user(id, "x"), id
		}
		l := f.acquire(t, bs[i])
		if _, err := f.append(bs[i], 1, &l, es...); err != nil {
			t.Fatal(err)
		}
		f.release(t, l)
	}
	return bs
}

// A branch's history costs statements by how deep its path forks, not by how
// many nodes it holds: one read of each branch the path passes through and
// three around them (the branch's view, the tree's map, the node index). A
// path of 5000 nodes over 20 forks takes as many statements as one of 20
// nodes over 20 forks, 23, and each fork level adds exactly one.
func TestBranchRowsStatementsFollowDepthNotNodes(t *testing.T) {
	t.Parallel()
	const depth, perLevel = 20, 250
	matrix.Run(t, []store.Migrations{conversationdata.Migrations()}, func(t *testing.T, db store.DB) {
		f := newFixture(db, "deep")
		big := f.chain(t, f.tree("big"), "big", depth, perLevel)
		thin := f.chain(t, f.tree("thin"), "thin", depth, 1)

		read := func(b kernel.BranchID) (rows, statements int) {
			t.Helper()
			var n int
			err := f.db.Read(t.Context(), func(ctx context.Context, h store.Snapshot) error {
				r := f.st.ReadBind(countedSnap{h, query.Of(h), &n})
				hist, err := app.NewReadBranchRows(r.Branches()).Do(ctx, "owner", b)
				rows = len(hist.Rows)
				return err
			})
			if err != nil {
				t.Fatalf("read %s: %v", b, err)
			}
			return rows, n
		}

		rows, deep := read(big[depth-1])
		if rows != depth*perLevel {
			t.Fatalf("the deepest path reads %d rows, want %d: part of it was left unread", rows, depth*perLevel)
		}
		_, mid := read(big[depth/2-1])
		_, top := read(big[0])
		t.Logf("statements: depth 1 %d, depth %d %d, depth %d %d", top, depth/2, mid, depth, deep)
		if deep != depth+3 {
			t.Errorf("a path %d forks deep took %d statements, want %d: one read per level and three around them", depth, deep, depth+3)
		}
		if deep-mid != depth/2 || mid-top != depth/2-1 {
			t.Errorf("statements at depth 1, %d, %d: %d, %d, %d; want one more for each fork level", depth/2, depth, top, mid, deep)
		}
		if _, thinDeep := read(thin[depth-1]); thinDeep != deep {
			t.Errorf("%d nodes over %d forks took %d statements, %d nodes took %d: the count follows the nodes", depth, depth, thinDeep, depth*perLevel, deep)
		}
	})
}
