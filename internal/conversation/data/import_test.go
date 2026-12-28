package data_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

func encodeAll(t *testing.T, es ...wire.Entry) []wire.RawEntry {
	t.Helper()
	raw := make([]wire.RawEntry, len(es))
	for i, e := range es {
		r, err := wire.Encode(e)
		if err != nil {
			t.Fatal(err)
		}
		raw[i] = r
	}
	return raw
}

// importAs imports one item for owner from source "src" at t0.
func (f *fixture) importAs(owner kernel.OwnerID, it app.ImportItem) app.ImportResult {
	imp := app.NewImport(f.deps(logicalclock.New(t0)), f.db.Process(), 1000)
	rs, err := imp.Do(context.Background(), kernel.Principal{Owner: owner}, "src", 1,
		func(context.Context, int) (app.ImportItem, error) { return it, nil })
	if err != nil {
		return app.ImportResult{Err: err}
	}
	return rs[0]
}

func (f *fixture) importItem(key string, target kernel.BranchID, raw []wire.RawEntry) app.ImportItem {
	return app.ImportItem{Key: f.id + key, ImportContent: domain.ImportContent{Target: target, Raw: raw}}
}

func (f *fixture) log(t *testing.T, b kernel.BranchID) []domain.LogEntry {
	t.Helper()
	var out []domain.LogEntry
	if err := f.st.View(context.Background(), func(ctx context.Context, r app.Reads) (err error) {
		out, err = r.Branches().ReadLog(ctx, b, 1, 100)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// testImportTree: a new import is a linear chain that keeps the time the
// client gave, numbers its nodes and indexes their roles; a repeat returns
// the receipt and writes nothing, other content under the key conflicts,
// and the stored entries carry nothing of the import (old
// TestConversationImportRepoNewTreeDuplicateAndConflict).
func testImportTree(t *testing.T, f *fixture) {
	given := time.Date(2024, 3, 4, 5, 6, 7, 0, time.UTC)
	it := f.importItem("k1", "", encodeAll(t, user("x1", "hi"), assistant("x2", "hello")))
	it.Title, it.At = "Imported title", []time.Time{given, {}}
	first := f.importAs("owner", it)
	if first.Err != nil || first.Duplicate || len(first.Nos) != 2 || first.Nos[1] <= first.Nos[0] {
		t.Fatalf("first import: %+v", first)
	}
	v := f.fold(t, first.Branch)
	if v.Head != 3 || len(v.Entries) != 2 || v.Entries[1].Entry.(wire.Node).Parts[0] != (wire.Text{Text: "hello"}) {
		t.Fatalf("imported path: %+v", v)
	}
	log := f.log(t, first.Branch)
	if !log[1].At.Equal(given) || !log[2].At.Equal(t0.Add(time.Microsecond)) {
		t.Errorf("times %v, %v; want the given one, then the import's plus 1µs", log[1].At, log[2].At)
	}
	for _, e := range log {
		if body := string(e.Raw.Body); strings.Contains(body, "src") || strings.Contains(body, "import") {
			t.Errorf("entry %d holds import metadata: %s", e.Seq, body)
		}
	}
	var index []domain.IndexNode
	if err := f.st.View(context.Background(), func(ctx context.Context, r app.Reads) (err error) {
		index, err = r.Branches().NodeIndex(ctx, first.Tree)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	roles := map[int64]wire.Role{}
	for _, n := range index {
		roles[n.No] = n.Role
	}
	if roles[first.Nos[0]] != wire.RoleUser || roles[first.Nos[1]] != wire.RoleAssistant {
		t.Errorf("node index roles = %v", roles)
	}
	again := f.importAs("owner", it)
	if again.Err != nil || !again.Duplicate || again.Branch != first.Branch || fmt.Sprint(again.Nos) != fmt.Sprint(first.Nos) {
		t.Fatalf("repeated import: %+v; want the first outcome %+v", again, first)
	}
	other := f.importItem("k1", "", encodeAll(t, user("x1", "other")))
	if r := f.importAs("owner", other); !errors.Is(r.Err, domain.ErrImportKeyConflict) {
		t.Fatalf("same key, other content: %+v", r)
	}
	if got := f.fold(t, first.Branch); got.Head != 3 {
		t.Fatalf("a repeat or a conflict wrote: head %d", got.Head)
	}
}

// testImportAfterDelete: deleting the tree an import made frees its key.
func testImportAfterDelete(t *testing.T, f *fixture) {
	it := f.importItem("k", "", encodeAll(t, user("x1", "hi")))
	first := f.importAs("owner", it)
	if first.Err != nil {
		t.Fatal(first.Err)
	}
	f.deleteBranch(t, first.Branch)
	again := f.importAs("owner", it)
	if again.Err != nil || again.Duplicate || again.Tree == first.Tree {
		t.Fatalf("import after delete: %+v, want a new tree", again)
	}
}

// testConcurrentImport: two imports of the same content at once end in one
// tree; the other answers with its receipt.
func testConcurrentImport(t *testing.T, f *fixture) {
	it := f.importItem("k", "", encodeAll(t, user("x1", "hi"), assistant("x2", "hello")))
	var wg sync.WaitGroup
	res := make([]app.ImportResult, 2)
	for i := range res {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res[i] = f.importAs("owner", it)
		}()
	}
	wg.Wait()
	if res[0].Err != nil || res[1].Err != nil || res[0].Tree != res[1].Tree || res[0].Duplicate == res[1].Duplicate {
		t.Fatalf("results %+v: want one import and one repeat of it", res)
	}
	if v := f.fold(t, res[0].Branch); v.Head != 3 {
		t.Fatalf("head %d, want 3", v.Head)
	}
}

// testImportAppend: an import with a target appends after the tail of the
// owner's branch while another writer appends to it, and the branch stays
// one chain; another owner's branch is forbidden (old
// TestConversationImportRepoAppendOwnershipAndConcurrentLinearity).
func testImportAppend(t *testing.T, f *fixture) {
	tree, root := f.tree("t"), f.branch("r")
	f.openRoot(t, tree, root)
	it := f.importItem("append", root, encodeAll(t, assistant("x1", "import one"), user("x2", "import two")))
	if r := f.importAs("other", it); !errors.Is(r.Err, domain.ErrForbidden) {
		t.Fatalf("other owner: %+v", r)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	var appendErr error
	var imported app.ImportResult
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		appendErr = f.appendNative(root, user(f.node("n"), "normal append"))
	}()
	go func() {
		defer wg.Done()
		<-start
		imported = f.importAs("owner", it)
	}()
	close(start)
	wg.Wait()
	if appendErr != nil || imported.Err != nil || imported.Tree != tree {
		t.Fatalf("append %v, import %+v", appendErr, imported)
	}
	v := f.fold(t, root)
	if v.Head != 4 || len(v.Entries) != 3 {
		t.Fatalf("path %+v, want the append and both imported nodes", v)
	}
}

// appendNative appends es at b's head as a run's commit does: Hold, then
// in one Tx take the writer key, append and release it.
func (f *fixture) appendNative(b kernel.BranchID, es ...wire.Entry) error {
	held, done := f.db.Process().Hold(context.Background(), kernel.WriterKey(b))
	defer done()
	return f.atomic().Do(held, func(r app.Repos) error {
		ref, err := r.Leases().Acquire(held, kernel.WriterKey(b))
		if err != nil {
			return err
		}
		v, err := r.Branches().WriteView(held, b)
		if err != nil {
			return err
		}
		if _, _, err := app.NewAppendEntries().Do(held, r, b, v.Head, &ref, es); err != nil {
			return err
		}
		return r.Leases().Release(held, ref)
	})
}

// testImportQuota: the counter refuses the request past the limit until
// the window is over, per owner, and counts nothing it refuses.
func testImportQuota(t *testing.T, f *fixture) {
	owner := kernel.OwnerID(f.id + "-o")
	take := func(o kernel.OwnerID, at time.Time) bool {
		t.Helper()
		var ok bool
		f.do(t, func(r app.Repos) (err error) {
			ok, err = r.Imports().Take(context.Background(), o, at, time.Minute, 2)
			return err
		})
		return ok
	}
	if !take(owner, t0) || !take(owner, t0.Add(time.Second)) || take(owner, t0.Add(2*time.Second)) {
		t.Fatal("the third request in the window was let through")
	}
	if !take(owner+"2", t0.Add(2*time.Second)) {
		t.Fatal("another owner shares the counter")
	}
	if take(owner, t0.Add(59*time.Second)) {
		t.Fatal("the window ended early")
	}
	if !take(owner, t0.Add(time.Minute)) || !take(owner, t0.Add(time.Minute+time.Second)) || take(owner, t0.Add(time.Minute+2*time.Second)) {
		t.Fatal("a new window did not restart the count at one")
	}
}
