package app_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store/storetest"
)

// A branch whose run was stopped over an open call is both continuable and
// woken by the task notice waiting on it. A continue and a wake on two
// pools admit exactly one run between them: the loser reports the slot
// busy or finds it taken. The notice is claimed once or still waits, never
// both, and the stopped call keeps its one stand-in result.
func TestContinueRacesWake(t *testing.T) {
	t.Parallel()
	var redos storetest.Redos
	procs := pgProcesses(t, 2, &redos)
	r, peer := procs[0], procs[1]
	continued := 0
	for i := range 30 {
		w, in := claimed(t, r.fx, fmt.Sprintf("cw%d", i), time.Minute)
		rs := adopted(t, r.fx, &w, 1)
		stopFrom(t, r.fx, w, execdomain.UserStop)
		if err := r.EndRun(t.Context(), endPlan(t, r.fx, w.Ref.Run, in.Lease, rundomain.Stopped())); err != nil {
			t.Fatal(err)
		}
		if err := r.enqueueNotice(w.Branch, fmt.Sprintf("done-%d", i)); err != nil {
			t.Fatal(err)
		}
		before := r.runCount(t)
		start := make(chan struct{})
		var continueErr, wakeErr error
		var wg sync.WaitGroup
		wg.Go(func() {
			<-start
			_, continueErr = r.admission().ContinueRun(t.Context(), p1, w.Branch, rundomain.AdmitKey(fmt.Sprintf("continue-%d", i)))
		})
		wg.Go(func() {
			<-start
			wakeErr = peer.wakes().WakeOnFacts(t.Context(), runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: w.Branch}, fmt.Sprintf("wake-%d", i))
		})
		close(start)
		wg.Wait()
		if wakeErr != nil || continueErr != nil && !errors.Is(continueErr, rundomain.ErrSlotBusy) {
			t.Fatalf("round %d: continue %v, wake %v", i, continueErr, wakeErr)
		}
		if n := r.runCount(t) - before; n != 1 {
			t.Fatalf("round %d: %d runs admitted, want one", i, n)
		}
		active, err := r.Runs.Active(t.Context(), w.Branch)
		if err != nil || active == nil {
			t.Fatalf("round %d: active run %+v, %v", i, active, err)
		}
		if won := active.Kind == rundomain.KindContinue; won != (continueErr == nil) {
			t.Fatalf("round %d: continue returned %v but the run admitted is %s", i, continueErr, active.Kind)
		}
		claimed, err := r.Stores.Inbox.Claimed(t.Context(), active.ID)
		if err != nil {
			t.Fatal(err)
		}
		if waiting := len(notices(t, r.fx, w.Branch)); len(claimed)+waiting != 1 || active.Kind == rundomain.KindWake && len(claimed) != 1 {
			t.Fatalf("round %d: %s run claimed %d notices, %d still wait", i, active.Kind, len(claimed), waiting)
		}
		wantResultOnce(t, r, w, loopdomain.CallID(rs[0].Key))
		if continueErr == nil {
			continued++
		}
	}
	t.Logf("continue won %d of 30 rounds, wake the rest", continued)
	if redos.Counts().Deadlock != 0 {
		t.Fatalf("deadlocks %+v", redos.Counts())
	}
}

// wantResultOnce fails unless the branch holds exactly one result for the
// call, the cancelled one the stop wrote.
func wantResultOnce(t *testing.T, r *rig, w loopapp.Write, call string) {
	t.Helper()
	h, err := r.Stores.Conversation.ReadMessages(t.Context(), w.Branch)
	if err != nil {
		t.Fatal(err)
	}
	var got []wire.ToolStatus
	for _, n := range h.View.Entries {
		for _, p := range n.Entry.(wire.Node).Parts {
			if res, ok := p.(wire.ToolResult); ok && res.CallID == call {
				got = append(got, res.Status)
			}
		}
	}
	if len(got) != 1 || got[0] != wire.ToolCancelled {
		t.Fatalf("results of call %s: %v, want one cancelled", call, got)
	}
}
