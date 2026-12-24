package app

import (
	"reflect"
	"testing"

	actdomain "github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/inbox/domain"
)

// inbox's facts in the list's terms (D-act-11): only user turns keep a
// branch listed, a claim settles them, and a settled question routes to
// its root run's branch.
func TestInboxListFacts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		fact Fact
		want []actdomain.Fact
	}{
		{"task notice", ItemQueuedV1{Item: "i1", Branch: "b0", Kind: domain.TaskNotice}, nil},
		{"queued turn", ItemQueuedV1{Item: "i1", Branch: "b0", Kind: domain.Turn},
			[]actdomain.Fact{actdomain.InboxPending{Branch: "b0", Item: "i1"}}},
		{"withdrawn", ItemWithdrawnV1{Item: "i1", Branch: "b0"}, []actdomain.Fact{actdomain.InboxSettled{Branch: "b0", Item: "i1"}}},
		{"claimed", ItemsClaimedV1{Branch: "b0", Run: "r1", Items: []domain.ItemID{"i1", "i2"}},
			[]actdomain.Fact{actdomain.InboxSettled{Branch: "b0", Item: "i1", Run: "r1"}, actdomain.InboxSettled{Branch: "b0", Item: "i2", Run: "r1"}}},
		{"question asked", QuestionAskedV1{Question: "q1", Branch: "b1", RootBranch: "b0", RootRun: "r0"},
			[]actdomain.Fact{actdomain.QuestionAsked{Question: "q1", RootRun: "r0", RootBranch: "b0"}}},
	} {
		if got := ListFacts(tc.fact); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s = %#v; want %#v", tc.name, got, tc.want)
		}
	}
}

// A delivered task notice is a task notification in the stream, with the
// client id inbox_<seq> and the notice's display; a turn has no display.
func TestStreamEntry(t *testing.T) {
	t.Parallel()
	db := newFakeDB()
	notice, _ := enqueue(t, db, "b1", domain.TaskNotice, domain.Queued, "k1")
	turn, _ := enqueue(t, db, "b1", domain.Turn, domain.Queued, "k2")
	if e := StreamEntry(notice); e.Kind != "task_notification" || e.MessageID != StreamMessageID(notice) || NoticeDisplay(notice) == nil {
		t.Fatalf("notice entry %+v", e)
	}
	if e := StreamEntry(turn); e.Kind != "user_message" || e.MessageID != "inbox_2" || NoticeDisplay(turn) != nil {
		t.Fatalf("turn entry %+v, display %s", e, NoticeDisplay(turn))
	}
}
