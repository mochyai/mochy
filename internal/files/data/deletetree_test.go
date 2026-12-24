package data_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// seedEntries writes one file at each path as a, in order, and returns the
// token of each.
func (f *fx) seedEntries(a domain.Actor, paths ...string) map[string]domain.EntryToken {
	f.t.Helper()
	write := app.NewWriteEntry(f.db, f.bind, f.blobs, f.clock, f.cfg)
	tokens := map[string]domain.EntryToken{}
	for _, p := range paths {
		dp, err := domain.ParsePath(p)
		must(f.t, "path "+p, err)
		v, err := write.Do(f.t.Context(), app.WriteRequest{Actor: a, Path: dp, Data: []byte(p), MediaType: "text/plain"})
		must(f.t, "write "+p, err)
		tokens[p] = v.Token
	}
	return tokens
}

// below lists the paths of owner's entries at or below dir.
func below(t *testing.T, db store.DB, owner kernel.OwnerID, dir string) []string {
	t.Helper()
	d, err := domain.ParseDir(dir)
	must(t, "dir "+dir, err)
	es, err := read(t, db, func(s app.Store) ([]domain.EntryView, error) {
		es, _, _, err := s.ListEntries(owner, d, "", 1000)
		return es, err
	})
	must(t, "list "+dir, err)
	return paths(es)
}

// wantReleased fails unless every object of tokens is Released with a
// released-stage reclaim item queued: no deleted file leaves its blob.
func wantReleased(t *testing.T, f *fx, owner kernel.OwnerID, tokens map[string]domain.EntryToken) {
	t.Helper()
	var ids []domain.ObjectID
	for _, tok := range tokens {
		objID, _, _ := domain.ParseEntryToken(tok)
		ids = append(ids, objID)
	}
	objs, err := read(t, f.db, func(s app.Store) ([]domain.Object, error) { return s.Objects(owner, ids) })
	must(t, "objects", err)
	if len(objs) != len(ids) {
		t.Fatalf("%d of %d objects found", len(objs), len(ids))
	}
	queued := jobs(t, f.db)
	for _, o := range objs {
		if o.State() != domain.Released {
			t.Errorf("object %s is %s, want Released", o.ID(), o.State())
		}
		if _, ok := queued[string(o.ID())+"@released"]; !ok {
			t.Errorf("object %s has no released reclaim item", o.ID())
		}
	}
}

// DeleteTree removes a folder in a single atomic transaction under the owner
// namespace lock, leaving files named like the folder, sibling folders, and
// other owners' entries untouched.
func TestDeleteTreeSurvivesEntriesRemovedMeanwhile(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		var files []string
		for i := range 205 { // more than 200 entries removed atomically in one transaction
			files = append(files, fmt.Sprintf("proj/f%03d.txt", i))
		}
		tokens := f.seedEntries(u1, files...)
		f.seedEntries(u1, "proj", "proj2/keep.txt") // a file named like the folder, and a sibling folder
		f.seedEntries(u2, "proj/theirs.txt")

		// Remove one entry concurrently before DeleteTree starts.
		midPath, err := domain.ParsePath(files[len(files)/2])
		must(t, "mid path", err)
		must(t, "pre-delete", app.NewDeleteEntry(f.db, f.bind, f.clock, f.cfg).Do(t.Context(), u1, midPath, tokens[files[len(files)/2]], nil))

		dir, err := domain.ParsePath("proj")
		must(t, "path", err)
		must(t, "DeleteTree", app.NewDeleteTree(f.db, f.bind, f.clock, f.cfg).Do(t.Context(), u1, dir))

		if got := below(t, db, u1.Owner, "proj"); len(got) != 1 || got[0] != "proj" {
			t.Fatalf("DeleteTree succeeded and left %d entries below proj, want only the file named proj: %v", len(got), got[:min(len(got), 5)])
		}
		if got := below(t, db, u1.Owner, "proj2"); len(got) != 1 {
			t.Fatalf("the sibling folder holds %v", got)
		}
		if got := below(t, db, u2.Owner, "proj"); len(got) != 1 {
			t.Fatalf("another owner's folder holds %v", got)
		}
		wantReleased(t, f, u1.Owner, tokens)
	})
}

// DeleteTree racing DeleteEntry calls on the same files, many rounds: a
// DeleteTree that returns success leaves nothing below the folder; one
// that loses a compare-and-set to a deleter says so (ErrVersionConflict)
// and then succeeds on a retry; and whoever removed each file, its object
// ends Released with its reclaim queued. The deleters' errors are the same
// two outcomes of losing the race.
func TestDeleteTreeRacesDeleteEntry(t *testing.T) {
	t.Parallel()
	const rounds, perRound = 60, 6
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		tree := app.NewDeleteTree(f.db, f.bind, f.clock, f.cfg)
		del := app.NewDeleteEntry(f.db, f.bind, f.clock, f.cfg)
		all := map[string]domain.EntryToken{}
		for r := range rounds {
			dir := fmt.Sprintf("race%d", r)
			var files []string
			for i := range perRound {
				files = append(files, fmt.Sprintf("%s/f%d.txt", dir, i))
			}
			tokens := f.seedEntries(u1, files...)
			for p, tok := range tokens {
				all[p] = tok
			}
			dp, err := domain.ParsePath(dir)
			must(t, "path", err)

			var wg sync.WaitGroup
			treeErr, delErrs := make(chan error, 1), make(chan error, perRound)
			start := make(chan struct{})
			wg.Go(func() { <-start; treeErr <- tree.Do(t.Context(), u1, dp) })
			wg.Go(func() {
				<-start
				for i := perRound - 1; i >= 0; i-- { // against the tree's order
					p := files[i]
					dpath, perr := domain.ParsePath(p)
					if perr != nil {
						delErrs <- perr
						continue
					}
					delErrs <- del.Do(t.Context(), u1, dpath, tokens[p], nil)
				}
			})
			close(start)
			wg.Wait()
			close(delErrs)

			for err := range delErrs {
				if err != nil && !errors.Is(err, domain.ErrNotFound) && !errors.Is(err, domain.ErrVersionConflict) {
					t.Fatalf("round %d: DeleteEntry: %v", r, err)
				}
			}
			switch err := <-treeErr; {
			case err == nil:
				if got := below(t, db, u1.Owner, dir); len(got) != 0 {
					t.Fatalf("round %d: DeleteTree succeeded and left %v", r, got)
				}
			case errors.Is(err, domain.ErrVersionConflict):
				must(t, fmt.Sprintf("round %d: retried DeleteTree", r), tree.Do(t.Context(), u1, dp))
				if got := below(t, db, u1.Owner, dir); len(got) != 0 {
					t.Fatalf("round %d: the retried DeleteTree left %v", r, got)
				}
			default:
				t.Fatalf("round %d: DeleteTree: %v", r, err)
			}
		}
		wantReleased(t, f, u1.Owner, all)
	})
}
