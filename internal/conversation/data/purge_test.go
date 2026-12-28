package data_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// purgeAll runs purge rounds at now until one finds nothing due, as one
// pass of the purge kind does.
func (f *fixture) purgeAll(t *testing.T, now time.Time) app.Purged {
	t.Helper()
	var all app.Purged
	for range 1000 {
		var p app.Purged
		f.do(t, func(r app.Repos) (err error) {
			p, err = app.PurgeDeletedIn(context.Background(), r, now)
			return err
		})
		if !p.Progress() {
			return all
		}
		all.Dropped = append(all.Dropped, p.Dropped...)
		if len(p.DroppedTrees) > 0 {
			if all.DroppedTrees == nil {
				all.DroppedTrees = map[kernel.TreeID]kernel.OwnerID{}
			}
			for tid, owner := range p.DroppedTrees {
				all.DroppedTrees[tid] = owner
			}
		}
		all.Entries += p.Entries
		all.Trees += p.Trees
		all.Snapshots += p.Snapshots
	}
	t.Fatal("the purge never settled")
	return all
}

// rows counts what is stored of branches bs and tree: log entries and
// their bodies' bytes, log heads, node index, metas, branch rows, writer
// keys and the tree row.
func (f *fixture) rows(t *testing.T, tree kernel.TreeID, bs ...kernel.BranchID) map[string]int {
	t.Helper()
	out := map[string]int{}
	err := f.db.Read(context.Background(), func(_ context.Context, h store.Snapshot) error {
		q := query.Of(h)
		for _, b := range bs {
			for name, s := range map[string]string{
				"log":      "SELECT COUNT(*) FROM conv_log WHERE key = ?",
				"bytes":    "SELECT COALESCE(SUM(LENGTH(data)), 0) FROM conv_log WHERE key = ?",
				"heads":    "SELECT COUNT(*) FROM conv_log_heads WHERE key = ?",
				"nodes":    "SELECT COUNT(*) FROM conv_nodes WHERE branch = ?",
				"metas":    "SELECT COUNT(*) FROM conv_metas WHERE branch = ?",
				"branches": "SELECT COUNT(*) FROM conv_branches WHERE id = ?",
			} {
				var n int
				if err := q.QueryRow(s, b).Scan(&n); err != nil {
					return err
				}
				out[name] += n
			}
			var n int
			if err := q.QueryRow("SELECT COUNT(*) FROM store_leases WHERE key = ?", kernel.WriterKey(b)).Scan(&n); err != nil {
				return err
			}
			out["leases"] += n
		}
		var n int
		if err := q.QueryRow("SELECT COUNT(*) FROM conv_trees WHERE id = ?", tree).Scan(&n); err != nil {
			return err
		}
		out["tree"] = n
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func gone(m map[string]int) bool {
	for _, n := range m {
		if n != 0 {
			return false
		}
	}
	return true
}

// testPurgeAfterRetention: a deleted leaf branch and a deleted tree keep
// every row through their retention; past it, every row of theirs goes,
// the bodies' bytes included, the writer keys and the tree row with them.
func testPurgeAfterRetention(t *testing.T, f *fixture) {
	tree, root, child := f.tree("t"), f.branch("r"), f.branch("c")
	f.openRoot(t, tree, root)
	lr := f.acquire(t, root)
	if _, err := f.append(root, 1, &lr, user(f.node("u1"), "a"), assistant(f.node("a1"), "b")); err != nil {
		t.Fatal(err)
	}
	f.release(t, lr)
	f.fork(t, root, f.node("u1"), child) // below the root's tail, so the delete does not climb
	lc := f.acquire(t, child)
	if _, err := f.append(child, 1, &lc, assistant(f.node("c1"), "c")); err != nil {
		t.Fatal(err)
	}
	f.release(t, lc)
	f.deleteBranch(t, child)
	before := f.rows(t, tree, child)
	f.purgeAll(t, domain.PurgeDue(t0).Add(-time.Second))
	if got := f.rows(t, tree, child); fmt.Sprint(got) != fmt.Sprint(before) || got["log"] == 0 || got["bytes"] == 0 {
		t.Fatalf("rows before the retention: %v, want them kept %v", got, before)
	}
	p := f.purgeAll(t, domain.PurgeDue(t0))
	if !slices.Contains(p.Dropped, child) || slices.Contains(p.Dropped, root) {
		t.Fatalf("dropped %v, want %s and not the live root", p.Dropped, child)
	}
	got := f.rows(t, tree, child)
	if got["tree"] != 1 {
		t.Fatalf("the live tree's row went: %v", got)
	}
	if delete(got, "tree"); !gone(got) {
		t.Fatalf("rows of the purged child: %v", got)
	}
	f.do(t, func(r app.Repos) error {
		if _, err := r.Branches().WriteView(context.Background(), child); !errors.Is(err, domain.ErrBranchDeleted) {
			t.Errorf("purged child reads %v, want ErrBranchDeleted", err)
		}
		return nil
	})
	if h := f.fold(t, root); len(h.Entries) != 2 {
		t.Errorf("the live root lost its history: %+v", h)
	}
	f.deleteBranch(t, root)
	f.purgeAll(t, domain.PurgeDue(t0).Add(-time.Second))
	if got := f.rows(t, tree, root); got["tree"] != 1 || got["log"] == 0 {
		t.Fatalf("deleted tree before its retention: %v", got)
	}
	f.purgeAll(t, domain.PurgeDue(t0))
	if got := f.rows(t, tree, root, child); !gone(got) {
		t.Fatalf("rows of the purged tree: %v", got)
	}
}

// testPurgeKeepsSharedPrefix: a deleted branch a live branch forks from
// keeps the messages up to the fork point, which the live branch reads,
// and loses the rest; once the live branch goes too, the whole tree goes.
func testPurgeKeepsSharedPrefix(t *testing.T, f *fixture) {
	tree, root, child := f.tree("t"), f.branch("r"), f.branch("c")
	f.openRoot(t, tree, root)
	lr := f.acquire(t, root)
	if _, err := f.append(root, 1, &lr, user(f.node("u1"), "a"), assistant(f.node("a1"), "b"),
		user(f.node("u2"), "c"), assistant(f.node("a2"), "d")); err != nil {
		t.Fatal(err)
	}
	f.release(t, lr)
	f.fork(t, root, f.node("u1"), child) // the edit of a1
	lc := f.acquire(t, child)
	if _, err := f.append(child, 1, &lc, assistant(f.node("c1"), "e")); err != nil {
		t.Fatal(err)
	}
	f.release(t, lc)
	want := f.fold(t, child)
	f.deleteBranch(t, root)
	if p := f.purgeAll(t, domain.PurgeDue(t0)); slices.Contains(p.Dropped, root) {
		t.Fatalf("dropped %v, want the root kept", p.Dropped)
	}
	if got := f.rows(t, tree, root); got["log"] != 2 || got["nodes"] != 1 || got["branches"] != 1 || got["metas"] != 1 {
		t.Fatalf("root after its purge: %v, want genesis and u1 of its log", got)
	}
	if got := f.fold(t, child); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("live child after the purge\n got %+v\nwant %+v", got, want)
	}
	if at := f.purgeAt(t, root); at != nil {
		t.Fatalf("a settled root is still scheduled at %v", at)
	}
	f.deleteBranch(t, child)
	f.purgeAll(t, domain.PurgeDue(t0))
	if got := f.rows(t, tree, root, child); !gone(got) {
		t.Fatalf("rows once the last branch went: %v", got)
	}
}

// testPurgeBatches: a branch longer than one round's budget goes over
// several rounds, each within PurgeEntries, and what stays between rounds
// is a prefix of the log with the heads at its end.
func testPurgeBatches(t *testing.T, f *fixture) {
	tree, root := f.tree("t"), f.branch("r")
	f.openRoot(t, tree, root)
	lr := f.acquire(t, root)
	n := app.PurgeEntries + app.PurgeEntries/2
	es := make([]wire.Entry, n)
	for i := range es {
		es[i] = user(f.node(fmt.Sprint("u", i)), "x")
	}
	if _, err := f.append(root, 1, &lr, es...); err != nil {
		t.Fatal(err)
	}
	f.release(t, lr)
	f.deleteBranch(t, root)
	rounds := 0
	for {
		var p app.Purged
		f.do(t, func(r app.Repos) (err error) {
			p, err = app.PurgeDeletedIn(context.Background(), r, domain.PurgeDue(t0))
			return err
		})
		if !p.Progress() {
			break
		}
		rounds++
		if p.Entries > app.PurgeEntries {
			t.Fatalf("a round cut %d entries, over %d", p.Entries, app.PurgeEntries)
		}
		if got := f.rows(t, tree, root); got["branches"] == 1 {
			var head int
			if err := f.db.Read(context.Background(), func(_ context.Context, h store.Snapshot) error {
				return query.Of(h).QueryRow("SELECT head FROM conv_log_heads WHERE key = ?", root).Scan(&head)
			}); err != nil {
				t.Fatal(err)
			}
			if head != got["log"] {
				t.Fatalf("between rounds the head is %d over %d entries", head, got["log"])
			}
		}
	}
	if rounds < 2 {
		t.Fatalf("%d entries went in %d rounds, want at least 2", n+1, rounds)
	}
	if got := f.rows(t, tree, root); !gone(got) {
		t.Fatalf("rows after the purge: %v", got)
	}
}

// testPurgeStampsUndated: a branch the previous version deleted carries no
// deleted_at; the purge's first look at its tree stamps it, and it then
// waits its whole retention from then.
func testPurgeStampsUndated(t *testing.T, f *fixture) {
	tree, root, child := f.tree("t"), f.branch("r"), f.branch("c")
	f.openRoot(t, tree, root)
	lr := f.acquire(t, root)
	if _, err := f.append(root, 1, &lr, user(f.node("u1"), "a")); err != nil {
		t.Fatal(err)
	}
	f.release(t, lr)
	f.fork(t, root, f.node("u1"), child)
	f.deleteBranch(t, child)
	look := t0.Add(time.Hour)
	if err := f.db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec("UPDATE conv_branches SET deleted_at = NULL, purge_at = ? WHERE id = ?", look, child)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.purgeAll(t, look)
	if got := f.rows(t, tree, child); got["branches"] != 1 {
		t.Fatalf("an undated delete went at its first look: %v", got)
	}
	f.purgeAll(t, domain.PurgeDue(look).Add(-time.Second))
	if got := f.rows(t, tree, child); got["branches"] != 1 {
		t.Fatalf("a stamped delete went before its retention: %v", got)
	}
	f.purgeAll(t, domain.PurgeDue(look))
	if got := f.rows(t, tree, child); got["branches"] != 0 {
		t.Fatalf("a stamped delete stayed past its retention: %v", got)
	}
}

// purgeAt reads b's purge_at; nil when unset.
func (f *fixture) purgeAt(t *testing.T, b kernel.BranchID) *time.Time {
	t.Helper()
	var at *time.Time
	if err := f.db.Read(context.Background(), func(_ context.Context, h store.Snapshot) error {
		return query.Of(h).QueryRow("SELECT purge_at FROM conv_branches WHERE id = ?", b).Scan(&at)
	}); err != nil {
		t.Fatal(err)
	}
	return at
}
