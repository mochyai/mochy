package data_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/app"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// Delegations follows the foreground child runs a run waits for on the
// real stores: a child's admission, its move to the background and the
// parent's end each wake the reader, which reads the new set; nothing
// polls. Only the owner reads them.
func TestDelegationsMatrix(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{executiondata.Migrations()}, func(t *testing.T, db store.DB) {
		testDelegations(t, newRunFx(t, db))
	})
}

// delegate admits a child run of parent for call, foreground.
func (f *runFx) delegate(parent app.RunRow, branch, call string) app.RunRow {
	f.t.Helper()
	r := f.row("o", branch, "k-"+branch)
	r.Parent, r.Root, r.Kind = parent.ID, parent.ID, "delegated"
	c := startOf(r)
	c.Label = domain.Label{Tool: "Agent", Call: call}
	err := f.db.InTx(f.t.Context(), func(ctx context.Context, tx store.Tx) error {
		_, err := f.svc.AdmitRunIn(ctx, f.st.Bind(tx), r, c)
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

// callExec starts a foreground tool execution of parent for call.
func (f *runFx) callExec(parent app.RunRow, id, tool, call string) kernel.ExecID {
	f.t.Helper()
	x := kernel.ExecID(f.name(id))
	_, _, err := f.svc.Start(f.t.Context(), app.StartCmd{ID: x, Kind: domain.KindTool, Parent: parent.ID,
		Delivery: domain.Foreground, Owner: parent.Owner, Branch: parent.Branch, RootRun: kernel.RunOf(parent.Root),
		Label: domain.Label{Tool: tool, Call: call}})
	if err != nil {
		f.t.Fatal(err)
	}
	return x
}

// ForegroundCalls also reports the foreground executions of the named
// tools, and only those, an ended one included; Delegations reports none
// of them. A call in the background is not waited for.
func TestForegroundCallsMatrix(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{executiondata.Migrations()}, func(t *testing.T, db store.DB) {
		f := newRunFx(t, db)
		run := f.admit(f.row("o", "b", "k"))
		p := kernel.Principal{Owner: run.Owner}
		pull := f.callExec(run, "pull", "cloud_pull", "call_pull")
		f.callExec(run, "grep", "Grep", "call_grep")
		first := func(it func(func([]app.Delegation, error) bool)) string {
			for ds, err := range it {
				if err != nil {
					return "error: " + err.Error()
				}
				return fmt.Sprint(ds)
			}
			return "none"
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		if got, want := first(f.svc.ForegroundCalls(ctx, p, run.ID, []string{"cloud_pull"})), fmt.Sprintf("[{%s call_pull}]", pull); got != want {
			t.Fatalf("ForegroundCalls = %s, want %s", got, want)
		}
		if got := first(f.svc.Delegations(ctx, p, run.ID)); got != "[]" {
			t.Fatalf("Delegations = %s, want no tool calls", got)
		}
		f.setRoot(pull, `state = 'ended', outcome_status = 'completed'`)
		if got, want := first(f.svc.ForegroundCalls(ctx, p, run.ID, []string{"cloud_pull"})), fmt.Sprintf("[{%s call_pull}]", pull); got != want {
			t.Fatalf("an ended call = %s, want %s", got, want)
		}
		f.setRoot(pull, `delivery = 'background', work_item = 'w-pull'`)
		if got := first(f.svc.ForegroundCalls(ctx, p, run.ID, []string{"cloud_pull"})); got != "[]" {
			t.Fatalf("after the move = %s", got)
		}
	})
}

func testDelegations(t *testing.T, f *runFx) {
	run := f.admit(f.row("o", "b", "k"))
	p := kernel.Principal{Owner: run.Owner}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sets := make(chan string, 16)
	go func() {
		defer close(sets)
		for ds, err := range f.svc.Delegations(ctx, p, run.ID) {
			if err != nil {
				sets <- "error: " + err.Error()
				return
			}
			sets <- fmt.Sprint(ds)
		}
	}()
	next := func(want string) {
		t.Helper()
		select {
		case got, ok := <-sets:
			if !ok || got != want {
				t.Fatalf("set %q (open %t), want %q", got, ok, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("no set; want %q", want)
		}
	}
	next("[]")
	one := f.delegate(run, "c1", "call_1")
	next(fmt.Sprintf("[{%s call_1}]", one.ID))
	if err := f.svc.SetDelivery(t.Context(), app.SetDeliveryCmd{ID: one.ID, D: domain.Background}); err != nil {
		t.Fatal(err)
	}
	next("[]")
	two := f.delegate(run, "c2", "call_2")
	next(fmt.Sprintf("[{%s call_2}]", two.ID))
	// The parent's end, as its end command writes it, with its hint.
	f.setRoot(run.ID, `state = 'ended', outcome_status = 'completed', ended_at = started_at`)
	err := f.db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		return f.db.Hints().Publish(tx, app.ExecTopic(run.ID), nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	next("[]")
	if got, ok := <-sets; ok {
		t.Fatalf("a set %q after the parent ended", got)
	}

	for _, err := range f.svc.Delegations(t.Context(), kernel.Principal{Owner: "someone else"}, run.ID) {
		if !errors.Is(err, app.ErrNotFound) {
			t.Fatalf("another owner: %v", err)
		}
	}
}
