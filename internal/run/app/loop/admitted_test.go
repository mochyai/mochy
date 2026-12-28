package loop_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
)

// admitInputs moves every pending item into history for r1, as its wake
// admission does, after own when set.
func (m *mem) admitInputs(own *wire.Node) {
	m.t.Helper()
	l := m.TakeLease()
	m.tx(func(ctx context.Context, tx store.Tx, li *actapp.Listing) error {
		items, err := inboxapp.ClaimIn(ctx, m.d.Inbox.Bind(tx, inboxapp.Listed{List: li}), m.branch, "r1", inboxdomain.Admission)
		if err != nil {
			return err
		}
		nodes, err := app.DeliveredNodes("r1", "", items, nil)
		if own != nil {
			nodes = append([]wire.Node{*own}, nodes...)
		}
		if err == nil {
			_, err = m.stores().AppendAtHead(ctx, li, m.branch, l, nodes)
		}
		return err
	})
}

// delivered lists the item of each inbox_delivered a follower reads now.
func (h *harness) delivered() []string {
	var out []string
	for _, c := range h.mem.Chunks() {
		if c.Event.Type != runevent.Custom || c.Event.Name != runevent.InboxDeliveredName {
			continue
		}
		var e runevent.InboxEntry
		b, _ := json.Marshal(c.Event.Value)
		if err := json.Unmarshal(b, &e); err != nil {
			h.t.Fatal(err)
		}
		out = append(out, e.Item)
	}
	return out
}

// Items the run's admission moved into history are shown once each, as
// inbox_delivered, when its first round's stream opens; a gen
// that reopens that round shows them again in place of the voided ones,
// so a follower reads each once. The run's own message is not shown.
func TestAdmittedItemsDeliveredOnOpen(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{err: modelFailure{kind: runevent.FailureInternal}}, turn{text: "done", stop: "stop"})
		h.mem.AddInput("a", 1)
		h.mem.AddInput("b", 2)
		own, err := app.OwnNode("own", "r1", "mine", inboxdomain.Content{})
		if err != nil {
			t.Fatal(err)
		}
		h.mem.admitInputs(&own)
		want := []string{string(h.mem.items["a"]), string(h.mem.items["b"])}
		// The first gen's model call fails: its first round never commits.
		h.mustDrive(app.Ended)
		if got := h.delivered(); !slices.Equal(got, want) {
			t.Fatalf("delivered after the first gen = %v, want %v", got, want)
		}
		h.mustDrive(app.Ended)
		if got := h.delivered(); !slices.Equal(got, want) {
			t.Fatalf("delivered after the takeover = %v, want %v once each", got, want)
		}
		if got := h.roles(); !slices.Contains(got, "user:mine") {
			t.Fatalf("path %v lacks the own message", got)
		}
	})
}

// The run's admitted message is included in the first request and not
// re-announced as a delivered queued input.
func TestAdmittedMessageStillLeads(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{text: "done", stop: "stop"})
		own := wire.Node{ID: "own", Role: wire.RoleUser, Origin: wire.Origin{Run: "r1"},
			Parts: wire.Parts{wire.Text{Text: "mine"}}}
		h.mem.admitInputs(&own)
		h.mustDrive(app.Ended)
		if got := render(h.model.input(0)); !slices.Contains(got, "user:mine") {
			t.Fatalf("first request = %v, want the own message", got)
		}
		if got := h.delivered(); len(got) != 0 {
			t.Fatalf("own message shown as delivered: %v", got)
		}
	})
}

// Reannouncing delivered items before the first committed round preserves the
// persisted ContinuesRun flag: true on a notice, false on a user turn.
func TestAdmittedReannouncePreservesContinuesRun(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{text: "done", stop: "stop"})
		h.mem.AddInput("turn-a", 1)
		var noticeID inboxdomain.ItemID
		h.mem.tx(func(ctx context.Context, tx store.Tx, li *actapp.Listing) error {
			r := h.mem.d.Inbox.Bind(tx, inboxapp.Listed{List: li})
			it, _, err := inboxapp.EnqueueIn(ctx, r, time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC), inboxapp.NewItem{
				Owner: "o1", Branch: h.mem.branch, Kind: inboxdomain.TaskNotice, Mode: inboxdomain.Queued, Key: "notice-b",
				Content: inboxdomain.Content{Text: "finished", Notice: toolsapp.TaskNotice("exec-1", execdomain.Completed)},
			})
			noticeID = it.ID()
			return err
		})
		l := h.mem.TakeLease()
		h.mem.tx(func(ctx context.Context, tx store.Tx, li *actapp.Listing) error {
			items, err := inboxapp.ClaimIn(ctx, h.mem.d.Inbox.Bind(tx, inboxapp.Listed{List: li}), h.mem.branch, "r1", inboxdomain.Admission)
			if err != nil {
				return err
			}
			nodes, err := app.DeliveredNodes("r1", "", items, nil)
			if err != nil {
				return err
			}
			// Simulate a task notice claimed at a round boundary before the first
			// assistant round committed (persisted with ContinuesRun=true).
			for i := range nodes {
				if wire.IsNotice(nodes[i].Display) {
					nodes[i].ContinuesRun = true
				}
			}
			_, err = h.mem.stores().AppendAtHead(ctx, li, h.mem.branch, l, nodes)
			return err
		})
		h.mustDrive(app.Ended)
		continuesByItem := map[string]bool{}
		for _, c := range h.mem.Chunks() {
			if c.Event.Type != runevent.Custom || c.Event.Name != runevent.InboxDeliveredName {
				continue
			}
			var e runevent.InboxEntry
			b, err := json.Marshal(c.Event.Value)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(b, &e); err != nil {
				t.Fatal(err)
			}
			var m struct {
				Extra map[string]any `json:"extra"`
			}
			if err := json.Unmarshal(e.Message, &m); err != nil {
				t.Fatal(err)
			}
			v, _ := m.Extra["_continues_run"].(bool)
			continuesByItem[e.Item] = v
		}
		turnID := string(h.mem.items["turn-a"])
		if len(continuesByItem) != 2 || continuesByItem[turnID] || !continuesByItem[string(noticeID)] {
			t.Fatalf("continuesByItem = %+v, want turn(%s)=false notice(%s)=true", continuesByItem, turnID, noticeID)
		}
	})
}
