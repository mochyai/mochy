package data_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/activity/sse"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// pagedTree is one of alice's trees, with the head and message number of its
// only branch. A writer owns its trees, so no two writers race on a head.
type pagedTree struct {
	tree   kernel.TreeID
	branch kernel.BranchID
	head   kernel.Seq
}

// pagedSetup gives alice n trees, each with one message, newer by index.
func pagedSetup(t *testing.T, db store.DB, st *activitydata.Store, n int) []*pagedTree {
	t.Helper()
	trees := make([]*pagedTree, n)
	var facts []domain.Fact
	for i := range trees {
		tr := &pagedTree{tree: kernel.TreeID(fmt.Sprintf("page-tree-%02d", i)), branch: kernel.BranchID(fmt.Sprintf("page-branch-%02d", i)), head: 1}
		trees[i] = tr
		at := t0.Add(time.Duration(i) * time.Second)
		facts = append(facts, domain.BranchForked{Branch: tr.branch, Owner: "alice", Tree: tr.tree, Origin: domain.OriginUser, At: at},
			domain.MessageCommitted{Branch: tr.branch, Head: 1, At: at, Nodes: []wire.CommittedNode{{No: 1, Role: "user", Visible: true, Preview: "start"}}})
	}
	if err := pagedWrite(t.Context(), db, st, facts...); err != nil {
		t.Fatal(err)
	}
	return trees
}

func pagedWrite(ctx context.Context, db store.DB, st *activitydata.Store, fs ...domain.Fact) error {
	return db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		return app.NewApply().Do(ctx, st.Bind(tx), fs)
	})
}

// pagedSay commits one more message to tr.
func pagedSay(ctx context.Context, db store.DB, st *activitydata.Store, tr *pagedTree, at time.Time, text string) error {
	tr.head++
	return pagedWrite(ctx, db, st, domain.MessageCommitted{Branch: tr.branch, Head: tr.head, At: at,
		Nodes: []wire.CommittedNode{{No: int64(tr.head), Role: "user", Visible: true, Preview: text}}})
}

// Each round moves eight older trees into the lead. Commits may be
// coalesced in any order, but every follower must receive every change
// exactly once, even for trees outside its initial page. A round fits
// in the stream buffer even when no changes are coalesced.
func TestPagedFollowersOnEveryInstanceConverge(t *testing.T) {
	t.Parallel()
	matrix.Reopen(t, []store.Migrations{activitydata.Migrations()}, "", func(t *testing.T, open func(t *testing.T) store.DB) {
		dbA := open(t)
		if dbA.Engine() != store.EnginePG {
			t.Skip("concurrent commits on two instances need PG")
		}
		dbB := open(t)
		stA, stB := activitydata.New(dbA), activitydata.New(dbB)
		ctx := t.Context()
		const batchSize = 8
		trees := pagedSetup(t, dbA, stA, 3*batchSize)
		feedA := app.NewFollowFeed(stA, stA, realClock{}, app.DefaultCoalesce)
		feedB := app.NewFollowFeed(stB, stB, realClock{}, app.DefaultCoalesce)
		var clients []<-chan app.Frame
		known := make(map[kernel.TreeID]kernel.Seq)
		for round, spec := range []struct {
			feed  *app.FollowFeed
			limit int
		}{{feedA, 7}, {feedB, 3}, {feedA, 0}, {feedB, 7}, {feedA, 3}, {feedB, 0}} {
			ch := spec.feed.WatchWith(ctx, alice, app.WatchOptions{Limit: spec.limit})
			page := frame(t, ch).Snapshot
			count := spec.limit
			if count == 0 {
				count = len(trees)
			}
			if page == nil || len(page.Trees) != count || (page.NextCursor != nil) != (spec.limit > 0) {
				t.Fatalf("round %d limit %d: snapshot %+v", round, spec.limit, page)
			}
			// Full snapshots use tree ID order. Pages use most recent activity first.
			for i, v := range page.Trees {
				tr := trees[i]
				if spec.limit > 0 {
					tr = trees[(len(trees)+round*batchSize-1-i)%len(trees)]
				}
				if v.Tree != tr.tree || v.Version != tr.head || v.Deleted {
					t.Fatalf("round %d index %d: got %+v, want %s at %d", round, i, v, tr.tree, tr.head)
				}
				if round == 0 {
					known[v.Tree] = v.Version
				}
			}
			clients = append(clients, ch)

			batch := trees[round*batchSize%len(trees):][:batchSize]
			var writes sync.WaitGroup
			var writeErrors [batchSize]error
			for i, tr := range batch {
				db, st := dbA, stA
				if i%2 == 1 {
					db, st = dbB, stB
				}
				writes.Go(func() {
					at := t0.Add(time.Duration(100+round*batchSize+i) * time.Second)
					writeErrors[i] = pagedSay(ctx, db, st, tr, at, fmt.Sprintf("round %d tree %s", round, tr.tree))
				})
			}
			writes.Wait()
			if err := errors.Join(writeErrors[:]...); err != nil {
				t.Fatal(err)
			}
			for i, client := range clients {
				pending := make(map[kernel.TreeID]*pagedTree)
				for _, tr := range batch {
					pending[tr.tree] = tr
				}
				for len(pending) > 0 {
					for _, v := range treesFrame(t, client) {
						tr := pending[v.Tree]
						if tr == nil || !matchesUpdate(v, tr, fmt.Sprintf("round %d tree %s", round, v.Tree)) {
							t.Fatalf("round %d client %d: unexpected or repeated tree %+v", round, i, v)
						}
						delete(pending, v.Tree)
						if i == 0 {
							known[v.Tree] = v.Version
						}
					}
				}
			}
		}

		// Reconnect the first client to the other instance. Only the
		// changed tree should carry its branches in the new snapshot.
		mux := http.NewServeMux()
		sse.Register(mux, feedB, realClock{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mux.ServeHTTP(w, r.WithContext(identity.WithPrincipal(r.Context(), alice)))
		}))
		defer server.Close()
		last := trees[len(trees)-7]
		for _, changed := range []bool{false, true} {
			if changed {
				if err := pagedSay(ctx, dbA, stA, last, t0.Add(time.Hour), "after the reconnect"); err != nil {
					t.Fatal(err)
				}
			}
			view := reconnectPage(t, server.URL, known)
			if len(view.Trees) != 7 || view.NextCursor == "" {
				t.Fatalf("reconnect page %+v, want seven trees and a cursor", view)
			}
			for _, tr := range trees[len(trees)-7:] {
				v, ok := view.Trees[tr.tree]
				if !ok || v.Deleted || v.Version != tr.head {
					t.Fatalf("reconnect %s = %+v, want version %d", tr.tree, v, tr.head)
				}
				if changed && tr == last {
					if v.Unchanged || len(v.Branches) != 1 || v.Branches[0].LastMessage != "after the reconnect" {
						t.Fatalf("changed tree %s = %+v", tr.tree, v)
					}
				} else if !v.Unchanged || v.Branches != nil {
					t.Fatalf("unchanged tree %s = %+v", tr.tree, v)
				}
			}
		}
	})
}

func reconnectPage(t *testing.T, url string, known map[kernel.TreeID]kernel.Seq) app.TreesJSON {
	t.Helper()
	body, err := json.Marshal(map[string]any{"limit": 7, "known": known})
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Post(url+"/activity/stream", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reconnect status = %d", resp.StatusCode)
	}
	sc := bufio.NewScanner(resp.Body)
	var event, data string
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = strings.TrimPrefix(line, "data: ")
		case line == "" && data != "":
			if event != "snapshot" {
				t.Fatalf("first event = %q, want snapshot", event)
			}
			var page app.TreesJSON
			if err := json.Unmarshal([]byte(data), &page); err != nil {
				t.Fatal(err)
			}
			return page
		}
	}
	t.Fatalf("no snapshot: %v", sc.Err())
	return app.TreesJSON{}
}

func matchesUpdate(v domain.TreeView, tr *pagedTree, text string) bool {
	return !v.Deleted && v.Tree == tr.tree && v.Version == tr.head &&
		len(v.Items) == 1 && v.Items[0].Branch == tr.branch && v.Items[0].Preview.Text == text
}

// treesFrame is the next tree frame of a stream, past the pref-changed
// frames a greeting or a resync sends.
func treesFrame(t *testing.T, ch <-chan app.Frame) []domain.TreeView {
	t.Helper()
	for {
		f := frame(t, ch)
		if len(f.Trees) > 0 {
			return f.Trees
		}
		if f.PrefChanged == nil {
			t.Fatalf("frame %+v, want trees or pref-changed", f)
		}
	}
}

// A client joining one instance brings the clients already following there
// up to date with a write it is the first to read. The writer's instance
// sends one NOTIFY an hour here, so the reader's feed never hears the write:
// the joining client's page is the only way it learns of it, and every
// earlier client, paged or whole, must then get that tree once, at the
// version written, and nothing else. PG only: the SQLite bus is in-process.
func TestPagedJoinBringsEarlierFollowersUpToDate(t *testing.T) {
	t.Parallel()
	matrix.Reopen(t, []store.Migrations{activitydata.Migrations()}, "hint_flush=1h", func(t *testing.T, open func(t *testing.T) store.DB) {
		dbA := open(t)
		if dbA.Engine() != store.EnginePG {
			t.Skip("the SQLite bus is in-process: every instance hears every write")
		}
		dbB := open(t)
		stA, stB := activitydata.New(dbA), activitydata.New(dbB)
		// A's bus sends the setup's hints at once and then holds every later
		// one for the hour. B hears them before its feed subscribes, so the
		// feed hears nothing at all.
		hctx, stop := context.WithCancel(t.Context())
		hints := dbB.Hints().Subscribe(hctx, activitydata.TreeTopic)
		trees := pagedSetup(t, dbA, stA, 10)
		for range trees {
			select {
			case h, ok := <-hints:
				if !ok || h.Topic != activitydata.TreeTopic {
					t.Fatalf("unexpected setup hint %+v, open=%v", h, ok)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("instance B never heard the setup")
			}
		}
		stop()
		feed := app.NewFollowFeed(stB, stB, realClock{}, app.DefaultCoalesce)
		var earlier []<-chan app.Frame
		for _, limit := range []int{3, 0} {
			ch := feed.WatchWith(t.Context(), alice, app.WatchOptions{Limit: limit})
			if s := frame(t, ch).Snapshot; s == nil {
				t.Fatalf("limit %d: first frame is not a snapshot", limit)
			}
			earlier = append(earlier, ch)
		}
		for round := range 5 {
			tr := trees[round*3%len(trees)]
			text := fmt.Sprintf("round %d", round)
			if err := pagedSay(t.Context(), dbA, stA, tr, t0.Add(time.Duration(100+round)*time.Second), text); err != nil {
				t.Fatal(err)
			}
			joined := feed.WatchWith(t.Context(), alice, app.WatchOptions{Limit: 3})
			s := frame(t, joined).Snapshot
			if s == nil || len(s.Trees) != 3 || !matchesUpdate(s.Trees[0], tr, text) {
				t.Fatalf("round %d: joining page %+v, want %s first at %d", round, s, tr.tree, tr.head)
			}
			for i, ch := range earlier {
				got := treesFrame(t, ch)
				if len(got) != 1 || !matchesUpdate(got[0], tr, text) {
					t.Fatalf("round %d: earlier client %d got %+v, want only %s at %d", round, i, got, tr.tree, tr.head)
				}
			}
			earlier = append(earlier, joined)
		}
	})
}
