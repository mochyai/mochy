package data_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// commitFault is one way the first COMMIT of a Tx can fail, and whether the
// caller of a standalone command is told so.
type commitFault struct {
	name string
	// scope puts the fault on the Txs run under ctx.
	scope func(f *storetest.CommitFault, ctx context.Context) context.Context
	// surfaced: an unfenced Tx whose COMMIT outcome is unknown is not
	// redone, so its caller gets ErrCommitUnknown and decides.
	surfaced bool
	// lost: the faulted COMMIT rolled back and nothing redid it, so the
	// first request left no trace, not even a slot of the import quota.
	lost bool
}

var commitFaults = []commitFault{
	{"redo after a rolled-back commit", func(f *storetest.CommitFault, ctx context.Context) context.Context { return f.Every(ctx) }, false, false},
	{"commit unknown, written", func(f *storetest.CommitFault, ctx context.Context) context.Context {
		return f.Once(ctx, fmt.Errorf("%w: connection lost at COMMIT", store.ErrCommitUnknown), true, nil)
	}, true, false},
	{"commit unknown, lost", func(f *storetest.CommitFault, ctx context.Context) context.Context {
		return f.Once(ctx, fmt.Errorf("%w: connection lost at COMMIT", store.ErrCommitUnknown), false, nil)
	}, true, true},
}

// A COMMIT that fails, whether it rolled back or reports an unknown outcome
// while the writes landed, leaves every effect of the write once and only
// once: the node and the title the first user turn gives, the tree's version
// in the list, the imported tree and the import quota. A fenced append is
// finished by InTx itself, which finds its earlier run committed; a
// standalone command tells its caller the outcome is unknown, and the retry
// finds what landed.
func TestWritesSurviveCommitUnknown(t *testing.T) {
	t.Parallel()
	f := &storetest.CommitFault{}
	matrix.Run(t, withActivity(), func(t *testing.T, db store.DB) {
		for i, cf := range commitFaults {
			t.Run(cf.name, func(t *testing.T) {
				g := newListedRig(db, fmt.Sprintf("cu%d", i))
				t.Run("append", func(t *testing.T) { appendSurvives(t, g, f, cf) })
				t.Run("set title", func(t *testing.T) { setTitleSurvives(t, g, f, cf) })
				t.Run("import", func(t *testing.T) { importSurvives(t, g, f, cf) })
			})
		}
	}, matrix.Fault(f))
}

func appendSurvives(t *testing.T, g *listedRig, f *storetest.CommitFault, cf commitFault) {
	tree, b := g.tree("append"), g.branch("append")
	g.open(t, tree, b)
	lease := g.acquire(t, b)
	before, failed := g.state(t, tree, b), f.Failed()
	err := g.inTx(cf.scope(f, t.Context()), func(r app.Repos) error {
		_, _, err := app.NewAppendEntries().Do(t.Context(), r, b, before.head, &lease, []wire.Entry{user(g.node("a1"), "hello there")})
		return err
	}, store.Fenced(lease))
	if err != nil {
		t.Fatalf("fenced append: %v", err)
	}
	if f.Failed() == failed {
		t.Fatal("no COMMIT was faulted")
	}
	after := g.state(t, tree, b)
	if !after.appendedOnce(before, "hello there") {
		t.Fatalf("after: %+v, want one node, the title, and one version step from %+v", after, before)
	}
}

func setTitleSurvives(t *testing.T, g *listedRig, f *storetest.CommitFault, cf commitFault) {
	tree, b := g.tree("title"), g.branch("title")
	g.open(t, tree, b)
	lease := g.acquire(t, b)
	if err := g.inTx(t.Context(), func(r app.Repos) error {
		_, _, err := app.NewAppendEntries().Do(t.Context(), r, b, 1, &lease, []wire.Entry{user(g.node("t1"), "first words")})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	g.release(t, lease)
	before, failed := g.state(t, tree, b), f.Failed()
	title := domain.Title{Text: "My title", Source: wire.TitleUser}
	err := app.NewSetTitle(g.deps()).Do(cf.scope(f, t.Context()), "owner", b, title)
	if cf.surfaced != errors.Is(err, store.ErrCommitUnknown) || (!cf.surfaced && err != nil) {
		t.Fatalf("set title: err = %v, surfaced %v", err, cf.surfaced)
	}
	if f.Failed() == failed {
		t.Fatal("no COMMIT was faulted")
	}
	if cf.surfaced {
		if err := app.NewSetTitle(g.deps()).Do(t.Context(), "owner", b, title); err != nil {
			t.Fatalf("set title again: %v", err)
		}
	}
	after := g.state(t, tree, b)
	if after.title != title.Text || after.version != before.version+1 || after.nodes != before.nodes || after.head != before.head {
		t.Fatalf("after: %+v, want the title and one version step from %+v", after, before)
	}
}

func importSurvives(t *testing.T, g *listedRig, f *storetest.CommitFault, cf commitFault) {
	const window = 4
	owner := kernel.OwnerID(g.id) // the quota is the owner's, so each fault has its own
	p := kernel.Principal{Owner: owner}
	imp := app.NewImport(g.deps(), g.db.Process(), window)
	item := func(context.Context, int) (app.ImportItem, error) {
		return g.importItem("cu", "", encodeAll(t, user("x1", "hi"), assistant("x2", "hello"))), nil
	}
	failed := f.Failed()
	requests := 1
	rs, err := imp.Do(cf.scope(f, t.Context()), p, "src", 1, item)
	if err == nil && len(rs) == 1 && errors.Is(rs[0].Err, store.ErrCommitUnknown) {
		err = rs[0].Err
	}
	if cf.surfaced != errors.Is(err, store.ErrCommitUnknown) {
		t.Fatalf("import: err = %v, results %+v, surfaced %v", err, rs, cf.surfaced)
	}
	if f.Failed() == failed {
		t.Fatal("no COMMIT was faulted")
	}
	// The caller asks again. Whatever the faulted request wrote, the import
	// is in the store once, under its key.
	rs, err = imp.Do(t.Context(), p, "src", 1, item)
	requests++
	if err != nil || len(rs) != 1 || rs[0].Err != nil {
		t.Fatalf("import again: %+v, %v", rs, err)
	}
	if cf.surfaced {
		again, err := imp.Do(t.Context(), p, "src", 1, item)
		requests++
		if err != nil || len(again) != 1 || !again[0].Duplicate || again[0].Branch != rs[0].Branch {
			t.Fatalf("a repeat of the import: %+v, %v; want the same branch as a duplicate", again, err)
		}
	}
	st := g.stateOf(t, owner, rs[0].Tree, rs[0].Branch)
	if !st.listed || st.nodes != 2 || st.version != 1 {
		t.Fatalf("imported branch: %+v, want listed once with its two nodes", st)
	}
	// The quota counts a request once however its Tx was redone, and a
	// request whose COMMIT was lost took nothing.
	slots := requests
	if cf.lost {
		slots--
	}
	left := 0
	for ; ; left++ {
		_, err := imp.Do(t.Context(), p, "src", 0, item)
		if errors.Is(err, app.ErrImportRateLimited) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if left > window {
			t.Fatal("the import quota never ran out")
		}
	}
	if want := window - slots; left != want {
		t.Fatalf("%d requests left in the window after %d requests, want %d", left, requests, want)
	}
}
