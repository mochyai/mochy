package data_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// A reader process whose listening connection is lost does not miss what
// another process commits meanwhile (old TestActivityFeedGapLosesNothing).
// The writer's bus sends one NOTIFY per hour here, so after the setup the
// reader hears none of the commits below: the reconnect's Resync is the only
// way it can learn of them. Each round commits one change, kills the
// listening connections, and the feed must then send that tree whole at the
// version the commit gave it, with the pref-changed "*" a Resync brings. PG
// only: the SQLite bus is in-process.
func TestFeedHearsCommitsMadeWhileItsListenerWasDown(t *testing.T) {
	t.Parallel()
	matrix.Reopen(t, []store.Migrations{activitydata.Migrations()}, "hint_flush=1h", func(t *testing.T, open func(t *testing.T) store.DB) {
		writerDB := open(t)
		if writerDB.Engine() != store.EnginePG {
			t.Skip("the SQLite bus is in-process and has no connection to lose")
		}
		w := &harness{t: t, db: writerDB, s: activitydata.New(writerDB), seq: map[kernel.BranchID]kernel.Seq{}}
		w.fork("main", "", 0, 0)
		w.say("main", "user", "setup", nil)

		readerDB := open(t)
		reader := activitydata.New(readerDB)
		frames := app.NewFollowFeed(reader, reader, realClock{}, app.DefaultCoalesce).Watch(t.Context(), alice)
		if s := frame(t, frames).Snapshot; s == nil || len(s.Trees) != 1 || s.Trees[0].Items[0].Preview.Text != "setup" {
			t.Fatalf("first frame %+v", s)
		}
		if p := frame(t, frames).PrefChanged; p == nil || p.Topic != app.PrefTopicAll {
			t.Fatalf("second frame %+v, want pref-changed *", p)
		}

		last := w.treeVersion("t")
		for round := range 5 {
			text := fmt.Sprintf("while the listener was down %d", round)
			w.say("main", "assistant", text, nil)
			want := w.treeVersion("t")
			if want <= last {
				t.Fatalf("round %d: tree version %d did not rise above %d", round, want, last)
			}
			killListeners(t, readerDB)
			var tree *app.Frame
			for tree == nil {
				if f := frame(t, frames); f.Trees != nil {
					tree = &f
				} else if p := f.PrefChanged; p == nil || p.Topic != app.PrefTopicAll {
					t.Fatalf("round %d: frame %+v, want the tree or pref-changed *", round, f)
				}
			}
			got := tree.Trees
			if len(got) != 1 || got[0].Tree != "t" || got[0].Version != want || !strings.HasPrefix(got[0].Items[0].Preview.Text, text) {
				t.Fatalf("round %d: frame trees %+v, want tree t at version %d previewing %q", round, got, want, text)
			}
			last = want
		}
	})
}

// killListeners ends every LISTEN connection of db's database, so each bus on
// it reconnects and tells its subscribers to resync.
func killListeners(t *testing.T, db store.DB) {
	t.Helper()
	err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		var n int
		err := query.Of(tx).QueryRow(`SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity
			WHERE datname = current_database() AND pid <> pg_backend_pid() AND query ILIKE 'LISTEN%'`).Scan(&n)
		if err == nil && n == 0 {
			t.Error("no LISTEN connection found to terminate")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
