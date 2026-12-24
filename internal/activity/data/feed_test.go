package data_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/testkit"
)

// sentinelTopic is a topic of the test's own: the Hint published on it after
// the change under test marks where to stop listening. A subscription hears
// one publisher's Hints in commit order, so everything the change published
// is in the channel before the sentinel.
const sentinelTopic = "activity.test.sentinel"

// feedHints collects the payloads of the tree Hints heard before the
// sentinel, which it publishes now, and fails t if the sentinel never comes.
func feedHints(t *testing.T, db store.DB, ch <-chan store.Hint) []map[string]any {
	t.Helper()
	if err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		return db.Hints().Publish(tx, sentinelTopic, nil)
	}); err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	deadline := time.After(testkit.Patience)
	for {
		select {
		case h := <-ch:
			switch h.Topic {
			case sentinelTopic:
				return out
			case activitydata.TreeTopic:
				var m map[string]any
				if err := json.Unmarshal(h.Payload, &m); err != nil {
					t.Fatal(err)
				}
				out = append(out, m)
			}
		case <-deadline:
			t.Fatal("the sentinel Hint never arrived")
		}
	}
}

// TestActivityPublishesOnlyCommittedMutations: a committed change is heard,
// naming its tree; a rolled-back one, which touches a tree of its own, is
// not heard and leaves no trace.
func TestActivityPublishesOnlyCommittedMutations(t *testing.T) {
	t.Parallel()
	engines(t, func(t *testing.T, h *harness) {
		hints := storetest.Subscribe(t, t.Context(), h.db, activitydata.TreeTopic, sentinelTopic)
		h.fork("s", "", 0, 0)
		rolledBack := errors.New("rolled back")
		err := h.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
			f := domain.BranchForked{Branch: "r", Owner: "alice", Tree: "rolled", Origin: domain.OriginUser, At: t0}
			if err := app.NewApply().Do(ctx, h.s.Bind(tx), []domain.Fact{f}); err != nil {
				return err
			}
			return rolledBack
		})
		if !errors.Is(err, rolledBack) {
			t.Fatal(err)
		}
		got := feedHints(t, h.db, hints)
		if len(got) != 1 || got[0]["owner"] != "alice" || got[0]["tree"] != "t" {
			t.Fatalf("hints %v: want the committed tree once", got)
		}
		if st, err := h.s.Stamps(t.Context(), "alice"); err != nil || len(st) != 1 || st[0].Tree != "t" || st[0].Version != 1 {
			t.Fatalf("versions after rollback %+v %v", st, err)
		}
	})
}

// frame waits for the next frame of a stream.
func frame(t *testing.T, ch <-chan app.Frame) app.Frame {
	t.Helper()
	select {
	case f, ok := <-ch:
		if !ok {
			t.Fatal("stream closed")
		}
		return f
	case <-time.After(10 * time.Second):
		t.Fatal("no frame")
	}
	return app.Frame{}
}

// TestConversationMutationsInvalidateSharedActivityFeed: two devices on
// the store's own subscription see a committed change as the one tree it
// touched, whole; a pref Hint of the owner passes through and
// another owner's does not.
func TestConversationMutationsInvalidateSharedActivityFeed(t *testing.T) {
	t.Parallel()
	engines(t, func(t *testing.T, h *harness) {
		h.fork("s", "", 0, 0)
		h.say("s", "user", "hi", nil)
		h.project(domain.BranchForked{Branch: "o", Owner: "alice", Tree: "other", Origin: domain.OriginUser, At: t0},
			domain.MessageCommitted{Branch: "o", Head: 1, Nodes: []wire.CommittedNode{{No: 99, Role: "user", Visible: true, Preview: "x"}}})
		ff := app.NewFollowFeed(h.s, h.s, realClock{}, app.DefaultCoalesce)
		a, b := ff.Watch(t.Context(), alice), ff.Watch(t.Context(), alice)
		for _, ch := range []<-chan app.Frame{a, b} {
			if s := frame(t, ch).Snapshot; s == nil || len(s.Trees) != 2 {
				t.Fatalf("first frame %+v", s)
			}
			frame(t, ch) // pref-changed *
		}
		// The feed's subscription may still be connecting: commit until a
		// change is heard.
		var d []domain.TreeView
		for i := 0; d == nil; i++ {
			h.say("s", "assistant", fmt.Sprint("while watching ", i), nil)
			select {
			case f := <-a:
				d = f.Trees
			case <-time.After(300 * time.Millisecond):
			}
		}
		if len(d) != 1 || d[0].Tree != "t" || !strings.HasPrefix(d[0].Items[0].Preview.Text, "while watching") {
			t.Fatalf("trees %+v", d)
		}
		if got := frame(t, b).Trees; len(got) != 1 || got[0].Version != d[0].Version {
			t.Fatalf("second device trees %+v, want %+v", got, d)
		}
		for _, o := range []kernel.OwnerID{"bob", "alice"} {
			err := h.db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
				p, _ := json.Marshal(map[string]string{"owner": string(o), "topic": "agent.presets"})
				return h.db.Hints().Publish(tx, domain.PrefTopic, p)
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		if p := frame(t, a).PrefChanged; p == nil || p.Topic != "agent.presets" || p.Owner != "alice" {
			t.Fatalf("pref frame %+v", p)
		}
	})
}
