package data_test

import (
	"context"
	"errors"
	"testing"
	"time"

	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestBranchEpisodesAndPhysicalRange(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{conversationdata.Migrations()}, func(t *testing.T, db store.DB) {
		t.Run("DeleteCascadeDropsLegacyEpisodes", func(t *testing.T) {
			testEpisodeDeleteCascade(t, newFixture(db, "ep-del"))
		})
		t.Run("ForkDoesNotInheritLegacyEpisode", func(t *testing.T) {
			testForkDoesNotInheritEpisode(t, newFixture(db, "ep-fork"))
		})
		t.Run("PurgeDropsLegacyEpisodes", func(t *testing.T) {
			testEpisodePurgeCascade(t, newFixture(db, "ep-purge"))
		})
		t.Run("PhysicalRangeSlice", func(t *testing.T) {
			testPhysicalRangeSlice(t, newFixture(db, "phys-range"))
		})
	})
}

func seedEpisodeRow(t *testing.T, f *fixture, branch kernel.BranchID, seq kernel.Seq, text string, at time.Time) {
	t.Helper()
	if err := f.db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(
			`INSERT INTO branch_episodes (branch_id, covered_up_to_seq, summary_text, updated_at) VALUES (?, ?, ?, ?)`,
			branch, seq, text, at,
		)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func episodeRowExists(t *testing.T, f *fixture, branch kernel.BranchID) bool {
	t.Helper()
	var count int
	if err := f.db.Read(t.Context(), func(_ context.Context, sn store.Snapshot) error {
		return query.Of(sn).QueryRow(`SELECT COUNT(*) FROM branch_episodes WHERE branch_id = ?`, branch).Scan(&count)
	}); err != nil {
		t.Fatal(err)
	}
	return count > 0
}

func testEpisodeDeleteCascade(t *testing.T, f *fixture) {
	tree, root, sibling := f.tree("t"), f.branch("root"), f.branch("sib")
	f.openRoot(t, tree, root)
	l := f.acquire(t, root)
	u1, u2 := f.node("u1"), f.node("u2")
	if _, err := f.append(root, 1, &l, user(u1, "one"), user(u2, "two")); err != nil {
		t.Fatal(err)
	}
	f.release(t, l)
	f.fork(t, root, u1, sibling)
	ls := f.acquire(t, sibling)
	if _, err := f.append(sibling, 1, &ls, user(f.node("s1"), "sibling-msg")); err != nil {
		t.Fatal(err)
	}
	f.release(t, ls)

	at1 := t0.Add(time.Minute)
	seedEpisodeRow(t, f, root, 3, "summary v1", at1)
	seedEpisodeRow(t, f, sibling, 1, "sibling summary", at1)

	// Soft-deleting root cascades immediately to root's legacy branch_episodes row, leaving sibling intact.
	f.deleteBranch(t, root)
	if episodeRowExists(t, f, root) {
		t.Fatal("deleted branch episode row still present")
	}
	if !episodeRowExists(t, f, sibling) {
		t.Fatal("sibling episode row affected by root delete")
	}
}

func testForkDoesNotInheritEpisode(t *testing.T, f *fixture) {
	tree, root := f.tree("t"), f.branch("root")
	f.openRoot(t, tree, root)
	l := f.acquire(t, root)
	u1, u2, u3 := f.node("u1"), f.node("u2"), f.node("u3")
	if _, err := f.append(root, 1, &l, user(u1, "m1"), user(u2, "m2"), user(u3, "m3")); err != nil {
		t.Fatal(err)
	}
	f.release(t, l)
	seedEpisodeRow(t, f, root, 3, "legacy summary", t0.Add(time.Minute))

	child := f.branch("child")
	f.fork(t, root, u3, child)
	if episodeRowExists(t, f, child) {
		t.Fatal("fork unexpectedly inherited retired branch_episodes row")
	}
}

func testEpisodePurgeCascade(t *testing.T, f *fixture) {
	ctx := t.Context()
	tree, root := f.tree("t"), f.branch("root")
	f.openRoot(t, tree, root)
	l := f.acquire(t, root)
	if _, err := f.append(root, 1, &l, user(f.node("u1"), "hello")); err != nil {
		t.Fatal(err)
	}
	f.release(t, l)

	seedEpisodeRow(t, f, root, 2, "ephemeral", t0)
	if err := f.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		return f.st.Bind(tx, f.rec).Purges().Drop(ctx, tree, []kernel.BranchID{root})
	}); err != nil {
		t.Fatal(err)
	}
	if episodeRowExists(t, f, root) {
		t.Fatal("episode row survived purge Drop")
	}
}

func testPhysicalRangeSlice(t *testing.T, f *fixture) {
	ctx := t.Context()
	tree, root, child := f.tree("t"), f.branch("root"), f.branch("child")
	f.openRoot(t, tree, root)
	l := f.acquire(t, root)
	u1, u2, u3 := f.node("u1"), f.node("u2"), f.node("u3")
	if _, err := f.append(root, 1, &l, user(u1, "first"), user(u2, "second"), user(u3, "third")); err != nil {
		t.Fatal(err)
	}
	f.release(t, l)

	// Read full range starting at 1: skips structural genesis (seq 1) and returns seq 2..4.
	sl, err := f.st.ReadPhysicalRange(ctx, "owner", root, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if sl.TreeID != tree || sl.BranchID != root || sl.Head != 4 || sl.FromSeq != 2 || sl.ToSeq != 4 {
		t.Fatalf("unexpected slice metadata: %+v", sl)
	}
	if len(sl.Entries) != 3 {
		t.Fatalf("entries len = %d, want 3", len(sl.Entries))
	}
	wantIDs := []kernel.NodeID{u1, u2, u3}
	for i, e := range sl.Entries {
		n, ok := e.Entry.(wire.Node)
		if !ok || n.ID != wantIDs[i] || e.Ref != (wire.NodeRef{Branch: root, Seq: kernel.Seq(i + 2)}) {
			t.Fatalf("entry[%d] = %+v, want id=%s seq=%d", i, e, wantIDs[i], i+2)
		}
	}

	// Sub-range [3, 3] returns only u2.
	mid, err := f.st.ReadPhysicalRange(ctx, "owner", root, 3, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(mid.Entries) != 1 || mid.Entries[0].Ref.Seq != 3 || mid.Entries[0].Entry.(wire.Node).ID != u2 {
		t.Fatalf("mid slice = %+v", mid)
	}

	// Empty / genesis-only / past-head ranges return empty without error.
	for _, r := range [][2]kernel.Seq{{1, 1}, {5, 10}, {4, 2}, {2, 0}} {
		empty, err := f.st.ReadPhysicalRange(ctx, "owner", root, r[0], r[1])
		if err != nil || len(empty.Entries) != 0 {
			t.Fatalf("range %v = %+v, %v, want empty", r, empty, err)
		}
	}

	// Child branch's own physical seqs restart at 2 (seq 1 is Forked genesis).
	f.fork(t, root, u2, child)
	lc := f.acquire(t, child)
	c1, c2 := f.node("c1"), f.node("c2")
	if _, err := f.append(child, 1, &lc, user(c1, "c-one"), user(c2, "c-two")); err != nil {
		t.Fatal(err)
	}
	f.release(t, lc)

	csl, err := f.st.ReadPhysicalRange(ctx, "owner", child, 1, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(csl.Entries) != 2 || csl.Entries[0].Ref != (wire.NodeRef{Branch: child, Seq: 2}) ||
		csl.Entries[1].Ref != (wire.NodeRef{Branch: child, Seq: 3}) {
		t.Fatalf("child physical slice = %+v", csl)
	}

	// Foreign owner gets ErrTreeNotFound.
	if _, err := f.st.ReadPhysicalRange(ctx, "intruder", root, 2, 4); !errors.Is(err, domain.ErrTreeNotFound) {
		t.Fatalf("foreign owner err = %v, want ErrTreeNotFound", err)
	}

	// Deleted branch gets ErrBranchDeleted.
	f.deleteBranch(t, child)
	if _, err := f.st.ReadPhysicalRange(ctx, "owner", child, 2, 3); !errors.Is(err, domain.ErrBranchDeleted) {
		t.Fatalf("deleted branch err = %v, want ErrBranchDeleted", err)
	}
}
