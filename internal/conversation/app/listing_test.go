package app

import (
	"reflect"
	"testing"
	"time"

	actdomain "github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// conversation's facts in the list's terms (D-act-11): a fork is stamped
// with the time given, a delegated one without a spawn until run supplies it
// (run/app's admission test covers that); a branch delete fans out to
// every purgeable branch.
func TestListFacts(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		fact wire.Fact
		want []actdomain.Fact
	}{
		{"delegated fork", wire.BranchForked{Owner: "u1", Tree: "t2", Branch: "b2", Origin: wire.ForkDelegation, Run: "r2"},
			[]actdomain.Fact{actdomain.BranchForked{Owner: "u1", Tree: "t2", Branch: "b2", Origin: actdomain.OriginDelegation, Run: "r2", At: at}}},
		{"branch delete", wire.BranchDeleted{Tree: "t0", Branch: "b0", Purgeable: []kernel.BranchID{"b0", "b5"}},
			[]actdomain.Fact{actdomain.BranchDeleted{Branch: "b0"}, actdomain.BranchDeleted{Branch: "b5"}}},
		{"tree delete", wire.TreeDeleted{Tree: "t0", Owner: "u1"}, []actdomain.Fact{actdomain.TreeDeleted{Tree: "t0", Owner: "u1"}}},
		{"title", wire.TitleSet{Branch: "b0", Text: "T", Source: wire.TitleTool}, []actdomain.Fact{actdomain.TitleSet{Branch: "b0", Title: "T", Source: wire.TitleTool}}},
		{"pin", wire.PinSet{Branch: "b0", Pinned: true}, []actdomain.Fact{actdomain.PinSet{Branch: "b0", Pinned: true}}},
	} {
		if got := ListFacts(tc.fact, at); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s = %#v; want %#v", tc.name, got, tc.want)
		}
	}
}
