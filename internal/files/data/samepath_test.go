package data_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// 32 writers hit one path of one owner with the three ways a path changes:
// a server-side write over whatever is there (PutEntry), a client upload
// committed against the token read just before, and a delete at the token
// read just before. The entry is a compare-and-set on its token, so each
// operation either wins or loses cleanly: the only errors are the domain's
// ErrVersionConflict and ErrNotFound (what a client sees as 409 and 404,
// never a 5xx), and when the dust settles
//   - the path holds at most one entry, and it is readable and matches the
//     bytes its token names;
//   - at most one object is Bound, the entry's; every other object is
//     Released (replaced or deleted) with a released reclaim item queued, or
//     still Pending (an upload that lost its commit, or was never committed)
//     with its pending item;
//   - once the grace periods have passed and the reclaim items have run,
//     only the entry's object row and blob are left: no orphan row, no
//     orphan blob.
func TestSamePathConcurrentWrites(t *testing.T) {
	t.Parallel()
	const workers, perWorker = 32, 4
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		actor := domain.Actor{Owner: "same-path"}
		p, err := domain.ParsePath("shared/doc.txt")
		must(t, "path", err)
		put := app.NewPutEntry(f.db, f.bind, f.blobs, f.clock, f.cfg)
		stat := app.NewStatEntry(f.db, f.bind, f.cfg)
		begin := app.NewBeginUpload(f.db, f.bind, f.blobs, f.clock, f.cfg)
		commit := app.NewCommitUpload(f.db, f.bind, f.blobs, f.clock, f.cfg)
		del := app.NewDeleteEntry(f.db, f.bind, f.clock, f.cfg)

		var mu sync.Mutex
		var unexpected []string
		var won, conflicts, notFound atomic.Int64
		settle := func(who string, err error) {
			switch {
			case err == nil:
				won.Add(1)
			case errors.Is(err, domain.ErrVersionConflict):
				conflicts.Add(1)
			case errors.Is(err, domain.ErrNotFound):
				notFound.Add(1)
			default:
				mu.Lock()
				unexpected = append(unexpected, who+": "+err.Error())
				mu.Unlock()
			}
		}
		// current is the path's token now, "" when it holds nothing.
		current := func(ctx context.Context) (domain.EntryToken, error) {
			v, err := stat.Do(ctx, actor, p)
			if errors.Is(err, domain.ErrNotFound) {
				return "", nil
			}
			return v.Token, err
		}
		upload := func(ctx context.Context, data string) error {
			d := domain.Declared{Size: int64(len(data)), Hash: domain.HashOf([]byte(data)), MediaType: "text/plain"}
			up, err := begin.Do(ctx, app.BeginRequest{Actor: actor, Use: domain.UseEntry, Declared: d, Target: p})
			if err != nil {
				return err
			}
			if err := f.blobs.PutSigned(up.Signed, []byte(data)); err != nil {
				return err
			}
			tok, err := current(ctx)
			if err != nil {
				return err
			}
			_, err = commit.Do(ctx, actor, up.ID, tok)
			return err
		}

		start := make(chan struct{})
		var wg sync.WaitGroup
		for w := range workers {
			wg.Go(func() {
				<-start
				for i := range perWorker {
					who, data := fmt.Sprintf("worker %d op %d", w, i), fmt.Sprintf("content of worker %d op %d", w, i)
					switch (w + i) % 3 {
					case 0:
						_, err := put.Do(t.Context(), app.WriteRequest{Actor: actor, Path: p, Data: []byte(data), MediaType: "text/plain"})
						settle(who+" PutEntry", err)
					case 1:
						settle(who+" upload", upload(t.Context(), data))
					default:
						tok, err := current(t.Context())
						if err == nil && tok == "" {
							err = domain.ErrNotFound // nothing to delete yet
						}
						if err == nil {
							err = del.Do(t.Context(), actor, p, tok, nil)
						}
						settle(who+" DeleteEntry", err)
					}
				}
			})
		}
		close(start)
		wg.Wait()
		if len(unexpected) > 0 {
			t.Fatalf("%d operations failed with something other than a lost compare-and-set, e.g. %q", len(unexpected), unexpected[0])
		}
		t.Logf("%d operations: %d won, %d lost a compare-and-set, %d found nothing to delete", workers*perWorker, won.Load(), conflicts.Load(), notFound.Load())
		if won.Load() == 0 {
			t.Fatal("no operation won")
		}

		// The path.
		entries := below(t, db, actor.Owner, "shared")
		if len(entries) > 1 {
			t.Fatalf("the path holds %d entries: %v", len(entries), entries)
		}
		final, err := current(t.Context())
		must(t, "stat", err)
		if (final == "") != (len(entries) == 0) {
			t.Fatalf("entries %v but token %q", entries, final)
		}
		if final != "" {
			_, rc, err := app.NewReadEntry(f.db, f.bind, f.blobs, f.cfg).Do(t.Context(), actor, p, 0, -1)
			must(t, "read the entry", err)
			data, err := io.ReadAll(rc)
			rc.Close()
			must(t, "read the entry's bytes", err)
			v, err := stat.Do(t.Context(), actor, p)
			must(t, "stat", err)
			if v.Hash != domain.HashOf(data) || v.Size != int64(len(data)) || !strings.HasPrefix(string(data), "content of worker ") {
				t.Fatalf("the entry %+v does not match its bytes %q", v, data)
			}
		}

		// Every object ever made has a pending reclaim item; the released
		// ones also have a released item.
		queued := jobs(t, db)
		var ids []domain.ObjectID
		for k := range queued {
			if id, stage, _ := strings.Cut(k, "@"); stage == "pending" {
				ids = append(ids, domain.ObjectID(id))
			}
		}
		objs, err := read(t, db, func(s app.Store) ([]domain.Object, error) { return s.Objects(actor.Owner, ids) })
		must(t, "objects", err)
		if len(objs) != len(ids) {
			t.Fatalf("%d object rows for %d created objects", len(objs), len(ids))
		}
		bound := 0
		finalObj, _, _ := domain.ParseEntryToken(final)
		for _, o := range objs {
			switch o.State() {
			case domain.Bound:
				bound++
				if o.ID() != finalObj {
					t.Errorf("object %s is Bound but the entry is at %q", o.ID(), final)
				}
			case domain.Released:
				if _, ok := queued[string(o.ID())+"@released"]; !ok {
					t.Errorf("released object %s has no released reclaim item", o.ID())
				}
			case domain.Pending:
			default:
				t.Errorf("object %s is %s", o.ID(), o.State())
			}
		}
		if want := min(len(entries), 1); bound != want {
			t.Fatalf("%d Bound objects with %d entries", bound, len(entries))
		}

		// Reclaim, once the pending lifetime and both grace periods are over.
		f.clock.advance(3 * time.Hour)
		reclaim := app.NewReclaimObject(f.db, f.bind, f.blobs, f.clock, f.cfg)
		for _, stage := range []app.Stage{app.StagePending, app.StageReleased} {
			for _, id := range ids {
				if _, ok := queued[string(id)+"@"+string(stage)]; !ok {
					continue
				}
				if again, err := reclaim.Do(t.Context(), actor.Owner, id, stage); err != nil || !again.IsZero() {
					t.Fatalf("reclaim %s@%s = %v, %v; want it done", id, stage, again, err)
				}
			}
		}
		var rows int
		must(t, "count objects", db.Read(t.Context(), func(_ context.Context, rh store.Snapshot) error {
			return query.Of(rh).QueryRow(`SELECT count(*) FROM files_objects WHERE owner = ?`, string(actor.Owner)).Scan(&rows)
		}))
		var blobs []string
		for e, err := range f.blobs.List(t.Context(), "") {
			must(t, "list blobs", err)
			blobs = append(blobs, e.Key)
		}
		if rows != len(entries) || len(blobs) != len(entries) {
			t.Fatalf("after reclaim %d object rows and %d blobs %v for %d entries", rows, len(blobs), blobs, len(entries))
		}
		if final != "" && (len(blobs) != 1 || blobs[0] != domain.ObjectKey(actor.Owner, finalObj)) {
			t.Fatalf("the surviving blob %v is not the entry's object %s", blobs, domain.ObjectKey(actor.Owner, finalObj))
		}
	})
}
