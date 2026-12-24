package data_test

import (
	"fmt"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// A list read is one snapshot (code:conversation#18): the tree version it
// reports, the titles and the read marks it shows all belong to one commit.
// A writer commits odd steps that set the title of two branches of a tree
// together and even steps that flip the read mark of one, each moving the
// tree version by one, so a version names exactly one visible state. Readers
// run beside it through both read paths, All (one statement) and Trees (the
// version row and the rows in two statements), and any read that mixes two
// commits shows a state no version has.
func TestListSnapshotsStayWithOneCommit(t *testing.T) {
	t.Parallel()
	const steps, readers, minReads = 150, 4, 25
	engines(t, func(t *testing.T, h *harness) {
		h.branchTree()
		base := h.treeVersion("t")
		first := h.items()
		title0 := map[kernel.BranchID]string{"main": first["main"].Title, "edit": first["edit"].Title}
		unread := app.NewMarkUnread(h.db, h.s.Bind)
		read := app.NewMarkRead(h.db, h.s.Bind)

		// want is the state of the tree at version base+s.
		want := func(s int64) (title func(kernel.BranchID) string, markedUnread bool) {
			if s == 0 {
				return func(b kernel.BranchID) string { return title0[b] }, false
			}
			return func(kernel.BranchID) string { return fmt.Sprintf("n=%d", (s+1)/2) }, (s/2)%2 == 1
		}
		check := func(via string, v domain.TreeView) error {
			s := int64(v.Version) - int64(base)
			if s < 0 || s > steps {
				return fmt.Errorf("%s: version %d is outside the writer's %d..%d", via, v.Version, base, int64(base)+steps)
			}
			title, markedUnread := want(s)
			for _, it := range v.Items {
				switch it.Branch {
				case "main", "edit":
					if it.Title != title(it.Branch) {
						return fmt.Errorf("%s: %s at version %d has title %q, want %q", via, it.Branch, v.Version, it.Title, title(it.Branch))
					}
				}
				if it.Branch == "main" && it.ManualUnread != markedUnread {
					return fmt.Errorf("%s: main at version %d has unread %v, want %v", via, v.Version, it.ManualUnread, markedUnread)
				}
				if it.Branch != "main" && it.ManualUnread {
					return fmt.Errorf("%s: %s at version %d is marked unread", via, it.Branch, v.Version)
				}
			}
			return nil
		}

		stop := make(chan struct{})
		stopReaders := sync.OnceFunc(func() { close(stop) })
		var wg sync.WaitGroup
		defer func() { stopReaders(); wg.Wait() }() // a Fatal below leaves no reader behind
		for range readers {
			wg.Go(func() {
				for n := 0; ; n++ {
					if n >= minReads {
						select {
						case <-stop:
							return
						default:
						}
					}
					snap, err := h.s.All(t.Context(), "alice")
					if err != nil {
						t.Errorf("All: %v", err)
						return
					}
					views, err := h.s.Trees(t.Context(), "alice", []kernel.TreeID{"t"})
					if err != nil {
						t.Errorf("Trees: %v", err)
						return
					}
					page, err := h.s.Page(t.Context(), "alice", nil, 10)
					if err != nil {
						t.Errorf("Page: %v", err)
						return
					}
					for via, vs := range map[string][]domain.TreeView{"All": snap.Trees, "Trees": views, "Page": page.Trees} {
						for _, v := range vs {
							if err := check(via, v); err != nil {
								t.Error(err)
								return
							}
						}
					}
				}
			})
		}
		for s := int64(1); s <= steps; s++ {
			if s%2 == 1 {
				n := fmt.Sprintf("n=%d", (s+1)/2)
				h.project(domain.TitleSet{Branch: "main", Title: n}, domain.TitleSet{Branch: "edit", Title: n})
				continue
			}
			var err error
			if (s/2)%2 == 1 {
				err = unread.Do(t.Context(), alice, "main")
			} else {
				err = read.Do(t.Context(), alice, "main", 0)
			}
			if err != nil {
				t.Fatalf("step %d: %v", s, err)
			}
		}
		stopReaders()
		wg.Wait()
		if got := h.treeVersion("t"); int64(got) != int64(base)+steps {
			t.Fatalf("tree version %d after %d steps from %d: a step did not move it by one", got, steps, base)
		}
	})
}
