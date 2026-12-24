package loop_test

import (
	"testing"

	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	msgwire "github.com/mochyai/mochy/internal/msg/wire"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// A round cut short commits on both engines with its incomplete mark and
// a call whose arguments were cut, reads back as committed, and is the
// subjectBranch tail run's continue predicate sees (code:chat#85, docs-3#2).
func TestCutRoundCommitsIncomplete(t *testing.T) {
	t.Parallel()
	matrix.Fresh(t, migrations, func(t *testing.T, fresh func(t *testing.T) store.DB) {
		ctx := t.Context()
		s := newSubject(t, fresh(t))
		g := gen{t: t, s: s, l: s.TakeLease()}
		if _, err := s.OpenStream(ctx, g.w(), 1, loopapp.Resume{}); err != nil {
			t.Fatal(err)
		}
		cut := msgwire.Node{ID: "cut1", Role: msgwire.RoleAssistant, Incomplete: true, Origin: msgwire.Origin{Run: subjectRun},
			Parts: msgwire.Parts{msgwire.Text{Text: "half"}, msgwire.ToolCall{CallID: "c1", Name: "t", Args: `{"pa`}}}
		facts := loopdomain.RoundFacts{Node: cut.ID, Stop: loopdomain.StopLength, Finish: "length", Incomplete: true,
			Calls: []loopdomain.CommittedCall{{Key: loopdomain.CallKey{Node: cut.ID}, WireID: "c1", Name: "t"}}}
		if _, err := s.CommitRound(ctx, g.w(), loopapp.RoundWrite{Round: 1, Facts: facts, Node: cut}); err != nil {
			t.Fatal(err)
		}
		h, err := s.ReadMessages(ctx, subjectBranch)
		if err != nil {
			t.Fatal(err)
		}
		ms := messagesOf(t, h)
		got := ms[len(ms)-1]
		if !got.Meta.Incomplete || got.Msg.Content != "half" || len(got.Msg.ToolCalls) != 1 || got.Msg.ToolCalls[0].Function.Arguments != `{"pa` {
			t.Fatalf("read back %+v (incomplete %v)", got.Msg, got.Meta.Incomplete)
		}
		tail, err := s.d.Stores.Conversation.Tail(ctx, subjectBranch)
		if want := (convdomain.Tail{Role: msgwire.RoleAssistant, Incomplete: true, HasCalls: true}); err != nil || tail != want {
			t.Fatalf("Tail = %+v, %v", tail, err)
		}
	})
}
