package data_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
)

// fullEntry is an Entry with every field set to something other than its
// zero value, in lists of two where order matters. The rules that decide
// these values live in activity/domain; this is only what the store must
// give back.
func fullEntry() domain.Entry {
	at := time.Date(2026, 10, 30, 12, 0, 0, 123456000, time.UTC)
	return domain.Entry{
		Owner: "alice", Tree: "t", Branch: "b", Parent: "root",
		Origin: domain.OriginDelegation,
		Spawn: &domain.Spawn{ParentTree: "pt", ParentBranch: "pb", RootTree: "rt", Depth: 2,
			ToolCall: "call-1", AgentID: "explorer", AgentName: "Explorer", Task: "Explore auth"},
		Title: "A title", TitleSource: wire.TitleTool, Pinned: true,
		Preview:        domain.Preview{Role: "assistant", Text: "the last thing said"},
		CreatedAt:      at.Add(-time.Hour),
		LastActivityAt: at,
		ForkAt:         wire.NodeRef{Branch: "root", Seq: 3},
		ForkNo:         2,
		HeadSeq:        9, OwnNodes: 4, MaxNo: 12, VisibleNo: 11,
		ActiveRunID:      "run-2",
		Starting:         &domain.RunStarted{Branch: "b", Run: "run-3", ClientRun: "c-3", At: at},
		PendingQuestions: []domain.QuestionID{"q1", "q2"},
		PendingInputs:    []domain.InputID{"i1", "i2"},
		Runs: []domain.RunRecord{{Run: "run-1", ClientRun: "c-1", Status: domain.RunFailed, StartedAt: at.Add(-time.Minute),
			EndedNo: 1, FinalNo: 11,
			Stop: &wire.RunStop{FailureKind: "unavailable", Kind: "upstream", Channel: "ch", ProviderID: "p1", Error: "boom", At: at}}},
		LastEndedSeq: 1,
		Marks:        []domain.ResponderMark{{No: 4, Responder: domain.Responder{Mode: domain.ModeAgent, Agent: "writer", Model: "m1", Upstream: "up1"}}},
		Inherited:    []domain.ResponderMark{{No: 2, Responder: domain.Responder{Agent: "planner", Mode: "chat", Model: "m0", Upstream: "up0"}}},
		Listed:       true,
		Spans:        []domain.NoSpan{{From: 3, To: 5}, {From: 8, To: 12}},
		Turns:        []domain.TurnMark{{No: 3, Title: "first", Source: wire.TitleAuto}, {No: 8, Title: "second", Source: wire.TitleTool}},
		Group:        "g1", Primary: true, LineTitle: "a line",
		PreviousTitles: []string{"earlier title"},
	}
}

// unset names the fields of v left at their zero value, walking structs and
// the first element of every slice. A time is a value, not a struct to walk.
func unset(v reflect.Value, path string) []string {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return []string{path}
		}
		return unset(v.Elem(), path)
	case reflect.Slice:
		if v.Len() == 0 {
			return []string{path}
		}
		return unset(v.Index(0), path+"[0]")
	case reflect.Struct:
		if _, isTime := v.Interface().(time.Time); isTime {
			break
		}
		var out []string
		for i := range v.NumField() {
			out = append(out, unset(v.Field(i), path+"."+v.Type().Field(i).Name)...)
		}
		return out
	}
	if v.IsZero() {
		return []string{path}
	}
	return nil
}

// An entry written to the store comes back as it went in, field by field,
// and the list a client reads shows it as the domain builds its item. A new
// Entry field the codec drops, or the fixture forgets, fails here. The
// rules that fill the fields are activity/domain's: TestBranchEntriesAreLeaves,
// TestBranchEntriesAroundTails, TestBranchEntriesReportPathEnd,
// TestBranchRespondersFollowThePath and TestRunFinalSkipsToolResults.
func TestEntryRoundTripsEveryField(t *testing.T) {
	t.Parallel()
	want := fullEntry()
	if missing := unset(reflect.ValueOf(want), "Entry"); len(missing) != 0 {
		t.Fatalf("fullEntry leaves %v at their zero value; set them so the round trip covers them", missing)
	}
	engines(t, func(t *testing.T, h *harness) {
		ctx := t.Context()
		err := h.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return h.s.Bind(tx).Entries.Put(ctx, want)
		})
		if err != nil {
			t.Fatal(err)
		}
		var got domain.Entry
		var found bool
		var byTree []domain.Entry
		err = h.db.InTx(ctx, func(ctx context.Context, tx store.Tx) (err error) {
			es := h.s.Bind(tx).Entries
			if got, found, err = es.Get(ctx, want.Branch); err != nil {
				return err
			}
			byTree, err = es.ListByTree(ctx, want.Tree)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if !found || !reflect.DeepEqual(got, want) {
			t.Fatalf("Get = %+v (found %v)\nwant   %+v", got, found, want)
		}
		if len(byTree) != 1 || !reflect.DeepEqual(byTree[0], want) {
			t.Fatalf("ListByTree = %+v, want [%+v]", byTree, want)
		}
		item := domain.NewListItem(want, domain.NewReadReceipt(want.Owner, want.Branch))
		if items := h.items(); len(items) != 1 || !reflect.DeepEqual(items[want.Branch], item) {
			t.Fatalf("list item = %+v\nwant      %+v", items[want.Branch], item)
		}
		found2, err := h.s.Search(ctx, want.Owner, "LAST THING", 10)
		if err != nil || len(found2) != 1 || found2[0].Branch != want.Branch {
			t.Fatalf("search by preview = %+v, %v", found2, err)
		}
	})
}

// TestActivitySnapshotCarriesBranchOrigin: a delegated branch lists with
// its origin and is titled after its task; the user's branch has none.
func TestActivitySnapshotCarriesBranchOrigin(t *testing.T) {
	t.Parallel()
	engines(t, func(t *testing.T, h *harness) {
		h.fork("parent", "", 0, 0)
		ask := h.say("parent", "user", "plan it", nil)
		h.say("parent", "assistant", "planned", nil)
		spawn := &domain.Spawn{ParentTree: "t", ParentBranch: "parent", RootTree: "t", Depth: 1,
			ToolCall: "call-1", AgentID: "explorer", AgentName: "Explorer", Task: "Explore auth"}
		h.project(domain.BranchForked{Branch: "fork", Owner: "alice", Tree: "t", Parent: "parent",
			ForkAt: forkRef("parent", ask), AtNo: 1, Origin: domain.OriginDelegation, Spawn: spawn, At: t0})
		h.say("fork", "user", "verify", nil)
		items := h.items()
		if got := items["fork"]; got.Spawn == nil || *got.Spawn != *spawn || got.Title != "Explore auth" || got.Origin != domain.OriginDelegation {
			t.Fatalf("fork entry %+v", got)
		}
		if got, ok := items["parent"]; !ok || got.Spawn != nil {
			t.Fatalf("user entry %+v listed %v", got, ok)
		}
	})
}

// TestMemoryMaintenanceWritesZeroActivityRows verifies that maintenance branches
// leave zero rows in activity_entries so both new and rolled-back session
// listings (SessionEntries) never expose them.
func TestMemoryMaintenanceWritesZeroActivityRows(t *testing.T) {
	t.Parallel()
	engines(t, func(t *testing.T, h *harness) {
		ctx := t.Context()
		h.project(
			domain.BranchForked{Branch: "m1", Owner: "alice", Tree: "tm", Origin: domain.OriginHidden, At: t0},
			domain.RunStarted{Branch: "m1", Run: "r1", At: t0},
			domain.MessageCommitted{Branch: "m1", Head: 1, At: t0,
				Nodes: []wire.CommittedNode{{No: 1, Role: wire.RoleUser, Visible: true, Preview: "extract memory", Turn: true}}},
			domain.RunEnded{Branch: "m1", Run: "r1", Outcome: domain.OutcomeCompleted},
		)
		if items := h.items(); len(items) != 0 {
			t.Fatalf("activity list contains maintenance branch: %+v", items)
		}
		if v := h.treeVersion("tm"); v != 0 {
			t.Fatalf("maintenance tree version = %d, want 0", v)
		}
		var sessions []app.SessionEntry
		if err := h.db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			var err error
			sessions, err = h.s.SessionEntries(sn, app.SessionPage{Owner: "alice", Limit: 10})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if len(sessions) != 0 {
			t.Fatalf("SessionEntries returned maintenance rows: %+v", sessions)
		}
	})
}
