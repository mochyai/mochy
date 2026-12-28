package app

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

func exported(t *testing.T, n int) []wire.RawEntry {
	t.Helper()
	out := make([]wire.RawEntry, n)
	for i := range n {
		r, err := wire.Encode(user(fmt.Sprintf("s%d", i), fmt.Sprintf("m%d", i)))
		if err != nil {
			t.Fatal(err)
		}
		out[i] = r
	}
	return out
}

func item(key string, target kernel.BranchID, raw []wire.RawEntry) ImportItem {
	return ImportItem{Key: key, ImportContent: domain.ImportContent{Target: target, Raw: raw}}
}

// doItems imports items as one request.
func doItems(ctx context.Context, imp *Import, p kernel.Principal, source string, items []ImportItem) ([]ImportResult, error) {
	return imp.Do(ctx, p, source, len(items), func(_ context.Context, i int) (ImportItem, error) { return items[i], nil })
}

// importer is an Import over f with a limit no case reaches.
func importer(f *fake, hs *holds) *Import {
	return NewImport(f.deps(logicalclock.New(t0)), hs, 1000)
}

func importOne(t *testing.T, imp *Import, p kernel.Principal, it ImportItem) ImportResult {
	t.Helper()
	rs, err := doItems(context.Background(), imp, p, "src", []ImportItem{it})
	if err != nil {
		t.Fatal(err)
	}
	return rs[0]
}

// A new import is a new titled tree whose nodes the receipt numbers; a
// repeat returns the same outcome and writes nothing; the same key with
// other content conflicts; another source or owner is another import.
func TestImportNewTree(t *testing.T) {
	t.Parallel()
	f, hs := newFake(), newHolds()
	imp := importer(f, hs)
	p := kernel.Principal{Owner: "o"}
	raw := exported(t, 3)
	it := item("k", "", raw)
	it.Title = "imported"
	first := importOne(t, imp, p, it)
	if first.Err != nil || first.Duplicate || len(first.Nos) != 3 {
		t.Fatalf("first = %+v", first)
	}
	pv, err := NewFoldBranch(f.read().Branches()).Do(context.Background(), first.Branch)
	if err != nil || len(pv.Entries) != 3 {
		t.Fatalf("folded %d nodes, %v", len(pv.Entries), err)
	}
	if m := f.st.metas[first.Branch]; m.Title == nil || *m.Title != (domain.Title{Text: "imported", Source: wire.TitleUser}) {
		t.Errorf("meta = %+v", m)
	}
	if f.st.leases[kernel.WriterKey(first.Branch)].held || hs.open[kernel.WriterKey(first.Branch)] != 0 {
		t.Error("the writer key is still held")
	}
	again := importOne(t, imp, p, it)
	if again.Err != nil || !again.Duplicate || again.Tree != first.Tree || again.Branch != first.Branch ||
		fmt.Sprint(again.Nos) != fmt.Sprint(first.Nos) {
		t.Fatalf("repeat = %+v, want the first outcome %+v", again, first)
	}
	if r := importOne(t, imp, p, item("k", "", raw[:1])); !errors.Is(r.Err, domain.ErrImportKeyConflict) {
		t.Errorf("same key, other content: %+v", r)
	}
	if r, err := doItems(context.Background(), imp, p, "other", []ImportItem{item("k", "", raw[:1])}); err != nil || r[0].Err != nil || r[0].Duplicate {
		t.Errorf("same key, other source: %+v %v", r, err)
	}
	if r := importOne(t, imp, kernel.Principal{Owner: "o2"}, item("k", "", raw[:1])); r.Err != nil || r.Duplicate {
		t.Errorf("same key, other owner: %+v", r)
	}
	if len(f.st.trees) != 3 {
		t.Errorf("trees = %d, want 3", len(f.st.trees))
	}
}

// A malformed item fails alone; the items after it are imported, each
// result in its item's place (old
// TestConversationImportUsecaseContinuesAfterPerConversationFailure).
func TestImportItemFailsAlone(t *testing.T) {
	t.Parallel()
	f := newFake()
	imp := importer(f, newHolds())
	open, _ := wire.Encode(wire.Node{ID: "c", Role: wire.RoleAssistant, Parts: wire.Parts{wire.ToolCall{CallID: "x"}}})
	rs, err := doItems(context.Background(), imp, kernel.Principal{Owner: "o"}, "src", []ImportItem{item("bad", "", []wire.RawEntry{open}), item("good", "", exported(t, 1)),
		item("gone", "missing", exported(t, 1))})
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(rs[0].Err, domain.ErrImportMalformed) || rs[1].Err != nil || !errors.Is(rs[2].Err, domain.ErrBranchNotFound) {
		t.Fatalf("results = %+v", rs)
	}
	errBuild := errors.New("unbuildable")
	rs, err = imp.Do(context.Background(), kernel.Principal{Owner: "o"}, "src", 2, func(_ context.Context, i int) (ImportItem, error) {
		if i == 0 {
			return ImportItem{}, errBuild
		}
		return item("after", "", exported(t, 1)), nil
	})
	if err != nil || !errors.Is(rs[0].Err, errBuild) || rs[1].Err != nil {
		t.Fatalf("build failure: %+v, %v", rs, err)
	}
	if len(f.st.trees) != 2 {
		t.Errorf("trees = %d, a failed item must write nothing", len(f.st.trees))
	}
}

// An import with a target appends to the owner's live branch after its
// tail; another owner's branch is forbidden, and a branch being written
// is busy and left as it was.
func TestImportAppend(t *testing.T) {
	t.Parallel()
	f, hs := newFake(), newHolds()
	imp := importer(f, hs)
	p := kernel.Principal{Owner: "o"}
	openRoot(t, f, "t", "b")
	base := importOne(t, imp, p, item("seed", "b", exported(t, 1)))
	if base.Err != nil || base.Tree != "t" || base.Branch != "b" {
		t.Fatalf("seed = %+v", base)
	}
	r := importOne(t, imp, p, item("more", "b", exported(t, 2)))
	if r.Err != nil || len(r.Nos) != 2 || r.Nos[0] <= base.Nos[0] {
		t.Fatalf("append = %+v", r)
	}
	pv, err := NewFoldBranch(f.read().Branches()).Do(context.Background(), "b")
	if err != nil || len(pv.Entries) != 3 {
		t.Fatalf("folded %d nodes, %v", len(pv.Entries), err)
	}
	if r := importOne(t, imp, kernel.Principal{Owner: "o2"}, item("x", "b", exported(t, 1))); !errors.Is(r.Err, domain.ErrForbidden) {
		t.Errorf("other owner: %+v", r)
	}
	f.st.leases[kernel.WriterKey("b")] = flease{gen: 9, held: true}
	if r := importOne(t, imp, p, item("busy", "b", exported(t, 1))); !errors.Is(r.Err, ErrImportBusy) {
		t.Errorf("held branch: %+v", r)
	}
	if v := f.st.branches["b"].view; v.Head != 4 {
		t.Errorf("head = %d after a refused import, want 4", v.Head)
	}
	delete(f.st.leases, kernel.WriterKey("b"))
	f.failAppends[f.appends+1] = domain.ErrBranchDeleted
	if r := importOne(t, imp, p, item("raced", "b", exported(t, 1))); !errors.Is(r.Err, domain.ErrBranchNotFound) {
		t.Errorf("deleted under the import: %+v", r)
	}
}

// The limit counts requests per owner, not conversations, and frees once
// the window is over; zero is the default limit (old
// TestConversationImportServiceRateLimitsPerUser and the old limiter's
// TestLimiterIsPerUserAndResetsAfterWindow).
func TestImportRateLimit(t *testing.T) {
	t.Parallel()
	f := newFake()
	clk := logicalclock.New(t0)
	imp := NewImport(f.deps(clk), newHolds(), 2)
	ctx := context.Background()
	p := kernel.Principal{Owner: "o"}
	for i := range 2 {
		items := []ImportItem{item(fmt.Sprintf("a%d", i), "", exported(t, 1)), item(fmt.Sprintf("b%d", i), "", exported(t, 1))}
		if _, err := doItems(ctx, imp, p, "src", items); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
	}
	built := 0
	_, err := imp.Do(ctx, p, "src", 1, func(context.Context, int) (ImportItem, error) {
		built++
		return item("c", "", exported(t, 1)), nil
	})
	if !errors.Is(err, ErrImportRateLimited) || built != 0 {
		t.Fatalf("third request: %v, %d items built; want refused before any", err, built)
	}
	if len(f.st.trees) != 4 {
		t.Errorf("trees = %d, the refused request must import nothing", len(f.st.trees))
	}
	if _, err := doItems(ctx, imp, kernel.Principal{Owner: "o2"}, "src", []ImportItem{item("c", "", exported(t, 1))}); err != nil {
		t.Errorf("another owner: %v", err)
	}
	clk.AdvanceTo(t0.Add(domain.ImportWindow))
	if _, err := doItems(ctx, imp, p, "src", []ImportItem{item("c", "", exported(t, 1))}); err != nil {
		t.Errorf("after the window: %v", err)
	}
	if NewImport(f.deps(clk), newHolds(), 0).limit != domain.DefaultImportsPerMinute {
		t.Error("zero is not the default limit")
	}
}
