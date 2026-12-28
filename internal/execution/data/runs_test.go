package data_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/app"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// The run side table, ported from run/data/sqlstore's runs_test:
// the writer slot, the admit key, the queries and the phase CAS.
func TestRunsMatrix(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		fn   func(*testing.T, *runFx)
	}{
		{"RoundTrip", testRunRoundTrip},
		{"WriterSlot", testRunWriterSlot},
		{"AdmitKeyPerOwner", testRunAdmitKey},
		{"ConcurrentAdmission", testRunConcurrentAdmission},
		{"PhaseIsTheRoot", testRunPhaseIsTheRoot},
		{"ForegroundRuns", testForegroundRuns},
		{"SubagentWork", testSubagentWork},
		{"LastAgent", testRunLastAgent},
	}
	matrix.Run(t, []store.Migrations{executiondata.Migrations()}, func(t *testing.T, db store.DB) {
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) { c.fn(t, newRunFx(t, db)) })
		}
	})
}

// runFx is one engine's env; cases share it, so every id a case makes
// carries the case's random prefix.
type runFx struct {
	*env
	t  *testing.T
	id string
}

func newRunFx(t *testing.T, db store.DB) *runFx {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return &runFx{env: newEnv(t, db), t: t, id: hex.EncodeToString(b[:])}
}

func (f *runFx) name(s string) string { return s + "-" + f.id }

var runT0 = time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)

// row is a new root run of owner on branch under key; parent, when set,
// makes it a delegated run under that run.
func (f *runFx) row(owner, branch, key string) app.RunRow {
	id := kernel.ExecID(f.name("x-" + branch + "-" + key))
	return app.RunRow{ID: id, Owner: kernel.OwnerID(f.name(owner)), Tree: kernel.TreeID(f.name("t")),
		Branch: kernel.BranchID(f.name(branch)), Root: id, AdmitKey: key, RequestHash: []byte("h-" + key),
		Kind: "user", Mode: "agent", ConfigBody: []byte(`{"a":1}`), ConfigHash: []byte{1, 2},
		FgWindow: 90 * time.Second, RootBranch: kernel.BranchID(f.name(branch)), WokenFor: 7, AdmittedAt: runT0,
		State: domain.StateLive}
}

func startOf(r app.RunRow) app.StartCmd {
	c := app.StartCmd{ID: r.ID, Kind: domain.KindRun, Parent: r.Parent, Delivery: domain.Foreground,
		Work: workdomain.ItemID("w-" + string(r.ID)), Owner: r.Owner, Branch: r.Branch, RootRun: kernel.RunOf(r.Root)}
	return c
}

func (f *runFx) admitTx(r app.RunRow) error {
	return f.db.InTx(f.t.Context(), func(ctx context.Context, tx store.Tx) error {
		_, err := f.svc.AdmitRunIn(ctx, f.st.Bind(tx), r, startOf(r))
		return err
	})
}

func (f *runFx) admit(r app.RunRow) app.RunRow {
	f.t.Helper()
	if err := f.admitTx(r); err != nil {
		f.t.Fatalf("AdmitRunIn %s: %v", r.ID, err)
	}
	return r
}

// end ends r's root execution completed, which is all a run end leaves
// on the rows the run is read from.
func (f *runFx) end(r app.RunRow) app.RunRow {
	f.t.Helper()
	f.setRoot(r.ID, `state = 'ended', outcome_status = 'completed'`)
	r.State, r.Outcome = domain.StateEnded, domain.Outcome{Status: domain.Completed}
	return r
}

// setRoot rewrites columns of execution id directly, standing in for the
// execution commands that own them.
func (f *runFx) setRoot(id kernel.ExecID, set string) {
	f.t.Helper()
	err := f.db.InTx(f.t.Context(), func(ctx context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`UPDATE execution_executions SET `+set+` WHERE id = ?`, string(id))
		return err
	})
	if err != nil {
		f.t.Fatalf("set %s on %s: %v", set, id, err)
	}
}

// testRunRoundTrip: a run reads back as written, with its execution's
// placement, through the Tx repo and the snapshot reader alike.
func testRunRoundTrip(t *testing.T, f *runFx) {
	ctx := t.Context()
	parent := f.admit(f.row("o", "b", "k1"))
	child := f.row("o", "c", "k2")
	child.Parent, child.Root, child.Kind = parent.ID, parent.ID, "delegated"
	child = f.admit(child)
	// The parent waits on its foreground child: ForegroundSince is the
	// child's start (testForegroundRuns covers which children count).
	p, err := f.st.Runs().Get(ctx, parent.ID)
	if err != nil || p.ForegroundSince.IsZero() {
		t.Fatalf("parent ForegroundSince = %+v, %v; want the child's start", p, err)
	}
	parent.ForegroundSince = p.ForegroundSince
	got, err := f.st.Runs().Get(ctx, child.ID)
	if err != nil || !reflect.DeepEqual(*got, child) {
		t.Fatalf("Get = %+v, %v\nwant %+v", got, err, child)
	}
	err = f.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		got, err := f.st.Bind(tx).Runs().Get(ctx, parent.ID)
		if err == nil && !reflect.DeepEqual(*got, parent) {
			t.Errorf("Get in Tx = %+v\nwant %+v", got, parent)
		}
		_, merr := f.st.Bind(tx).Runs().Get(ctx, kernel.ExecID(f.name("missing")))
		if !errors.Is(merr, app.ErrNotFound) {
			t.Errorf("Get missing in Tx: %v", merr)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.Runs().Get(ctx, kernel.ExecID(f.name("missing"))); !errors.Is(err, app.ErrNotFound) {
		t.Fatalf("Get missing: %v", err)
	}
	// Nothing reads config_schema now; the previous release does, and
	// gets 1, the value it wrote.
	var schema int64
	err = f.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		return query.Of(tx).QueryRow(`SELECT config_schema FROM execution_runs WHERE id = ?`, string(child.ID)).Scan(&schema)
	})
	if err != nil || schema != 1 {
		t.Fatalf("config_schema = %d, %v; want 1", schema, err)
	}
}

// testRunWriterSlot: a second active run on a branch is ErrSlotTaken and
// writes nothing; once the first has ended the branch admits again, and
// Active, Last and ListActive follow.
func testRunWriterSlot(t *testing.T, f *runFx) {
	ctx := t.Context()
	first := f.admit(f.row("o", "b", "k1"))
	second := f.row("o", "b", "k2")
	if err := f.admitTx(second); !errors.Is(err, app.ErrSlotTaken) {
		t.Fatalf("admit on a busy branch: %v, want ErrSlotTaken", err)
	}
	if got, err := f.st.Runs().Get(ctx, second.ID); !errors.Is(err, app.ErrNotFound) {
		t.Fatalf("refused run stored: %+v, %v", got, err)
	}
	if a, err := f.st.Runs().Active(ctx, first.Branch); err != nil || a == nil || a.ID != first.ID {
		t.Fatalf("Active = %+v, %v; want %s", a, err, first.ID)
	}
	if rs, err := f.st.Runs().ListActive(ctx, first.Owner); err != nil || len(rs) != 1 {
		t.Fatalf("ListActive = %d runs, %v; want 1", len(rs), err)
	}
	f.end(first)
	if a, err := f.st.Runs().Active(ctx, first.Branch); err != nil || a != nil {
		t.Fatalf("Active after end = %+v, %v", a, err)
	}
	if rs, err := f.st.Runs().ListActive(ctx, first.Owner); err != nil || len(rs) != 0 {
		t.Fatalf("ListActive after end = %d runs, %v", len(rs), err)
	}
	if last, err := f.st.Runs().Last(ctx, first.Branch); err != nil || last == nil || last.ID != first.ID {
		t.Fatalf("Last = %+v, %v; want %s", last, err, first.ID)
	}
	f.admit(second)
	if last, err := f.st.Runs().Last(ctx, first.Branch); err != nil || last.ID != second.ID {
		t.Fatalf("Last = %+v, %v; want %s", last, err, second.ID)
	}
	if last, err := f.st.Runs().Last(ctx, kernel.BranchID(f.name("idle"))); err != nil || last != nil {
		t.Fatalf("Last of an idle branch = %+v, %v", last, err)
	}
}

// testRunAdmitKey: an admit key is unique within an owner only; the stored
// request hash lets the caller tell a replay from a conflict.
func testRunAdmitKey(t *testing.T, f *runFx) {
	ctx := t.Context()
	r := f.row("o", "b1", "same")
	r.SentHash = []byte("sent-same")
	r = f.admit(r)
	again := f.row("o", "b2", "same")
	again.ID, again.RequestHash = kernel.ExecID(f.name("x-again")), []byte("other")
	again.Root = again.ID
	if err := f.admitTx(again); !errors.Is(err, app.ErrRunKeyTaken) {
		t.Fatalf("same owner and key: %v, want ErrRunKeyTaken", err)
	}
	other := f.row("o2", "b3", "same")
	f.admit(other)
	got, err := f.st.Runs().ByKey(ctx, r.Owner, "same")
	if err != nil || got == nil || got.ID != r.ID || string(got.RequestHash) != "h-same" || string(got.SentHash) != "sent-same" {
		t.Fatalf("ByKey = %+v, %v; want %s", got, err, r.ID)
	}
	gotOther, err := f.st.Runs().ByKey(ctx, other.Owner, "same")
	if err != nil || gotOther == nil || gotOther.SentHash != nil {
		t.Fatalf("ByKey without sent hash = %+v, %v; want nil SentHash", gotOther, err)
	}
	if got, err := f.st.Runs().ByKey(ctx, r.Owner, "none"); got != nil || err != nil {
		t.Fatalf("ByKey of no run = %+v, %v", got, err)
	}
}

// testRunConcurrentAdmission: of many concurrent admissions on one idle
// branch exactly one commits; the rest see ErrSlotTaken.
func testRunConcurrentAdmission(t *testing.T, f *runFx) {
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		r := f.row("o", "b", "k"+string(rune('a'+i)))
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = f.admitTx(r)
		}()
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case errors.Is(err, app.ErrSlotTaken), errors.Is(err, store.ErrRetryable):
		default:
			t.Errorf("admit: %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("%d admissions committed, want 1 (errors %v)", won, errs)
	}
}

// testRunPhaseIsTheRoot: a run's phase is read from its root execution
// alone: stopping stays in the slot, an ended root carries its outcome and
// leaves ListActive.
func testRunPhaseIsTheRoot(t *testing.T, f *runFx) {
	ctx := t.Context()
	r := f.admit(f.row("o", "b", "k"))
	f.setRoot(r.ID, `state = 'stopping', cancel_reason = 'user_stop'`)
	if a, err := f.st.Runs().Active(ctx, r.Branch); err != nil || a == nil || a.State != domain.StateStopping {
		t.Fatalf("Active of a stopping root = %+v, %v", a, err)
	}
	f.setRoot(r.ID, `state = 'ended', outcome_status = 'failed', failure_kind = 'budget_exhausted', outcome_reason = 'out'`)
	got, err := f.st.Runs().Get(ctx, r.ID)
	want := domain.Outcome{Status: domain.Failed, FailureKind: "budget_exhausted", Reason: "out"}
	if err != nil || got.State != domain.StateEnded || got.Outcome != want {
		t.Fatalf("Get of an ended root = %+v, %v; want ended %+v", got, err, want)
	}
	if rs, err := f.st.Runs().ListActive(ctx, r.Owner); err != nil || len(rs) != 0 {
		t.Fatalf("ListActive = %d runs, %v; want none", len(rs), err)
	}
}

// testForegroundRuns: a parent waits for its delegated runs that are in
// the foreground and have not ended; background, ended and non-run
// children are not waited for.
func testForegroundRuns(t *testing.T, f *runFx) {
	parent := f.admit(f.row("o", "p", "k"))
	child := func(name string) app.RunRow {
		c := f.row("o", name, "k-"+name)
		c.Parent, c.Root, c.Kind = parent.ID, parent.ID, "delegated"
		return f.admit(c)
	}
	fg, bg, ended := child("fg"), child("bg"), child("ended")
	f.setRoot(bg.ID, `delivery = 'background'`)
	f.end(ended)
	var got []kernel.ExecID
	err := f.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		es, err := f.svc.ForegroundRunsIn(ctx, f.st.Bind(tx), parent.ID)
		for _, e := range es {
			got = append(got, e.ID())
		}
		return err
	})
	if err != nil || !reflect.DeepEqual(got, []kernel.ExecID{fg.ID}) {
		t.Fatalf("ForegroundRunsIn = %v, %v; want [%s]", got, err, fg.ID)
	}
	// ForegroundSince is the earliest start among the same children: the
	// background and ended ones, though older, do not count.
	at := runT0.Add(time.Hour)
	f.setTime(fg.ID, at)
	f.setTime(bg.ID, runT0)
	f.setTime(ended.ID, runT0)
	r, err := f.st.Runs().Get(t.Context(), parent.ID)
	if err != nil || !r.ForegroundSince.Equal(at) {
		t.Fatalf("ForegroundSince = %v, %v; want %v", r.ForegroundSince, err, at)
	}
	f.setRoot(fg.ID, `delivery = 'background'`)
	if r, err = f.st.Runs().Get(t.Context(), parent.ID); err != nil || !r.ForegroundSince.IsZero() {
		t.Fatalf("ForegroundSince with none in the foreground = %v, %v", r.ForegroundSince, err)
	}
}

// setTime sets execution id's started_at.
func (f *runFx) setTime(id kernel.ExecID, at time.Time) {
	f.t.Helper()
	err := f.db.InTx(f.t.Context(), func(ctx context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`UPDATE execution_executions SET started_at = ? WHERE id = ?`, at, string(id))
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

// An independent wake can add descendants, but a later delegation to
// the same branch cannot give that subtree to a different caller.
func testSubagentWork(t *testing.T, f *runFx) {
	first := f.admit(f.row("o", "first", "first"))
	child := f.end(f.delegate(first, "child", "call"))
	other := f.admit(f.row("o", "other", "other"))
	later := f.row("o", "child", "later")
	later.Parent, later.Root, later.Kind = other.ID, other.ID, "delegated"
	f.end(f.admit(later))
	wake := f.admit(f.row("o", "child", "wake"))
	leaf := f.delegate(wake, "leaf", "nested")
	f.setRoot(leaf.ID, `delivery = 'background', state = 'stopping'`)

	check := func(root app.RunRow, ending kernel.ExecID, live bool, want ...kernel.BranchID) {
		t.Helper()
		slices.Sort(want)
		err := f.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
			got, running, err := f.st.Bind(tx).Runs().SubagentWork(ctx, root.Branch, ending)
			if err != nil {
				return err
			}
			slices.Sort(got)
			if running != live || !slices.Equal(got, want) {
				t.Errorf("SubagentWork(%s, %s) = %v, %t; want %v, %t", root.Branch, ending, got, running, want, live)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	check(first, first.ID, true, first.Branch, child.Branch, leaf.Branch)
	check(first, leaf.ID, false, first.Branch, child.Branch, leaf.Branch)
	check(other, other.ID, false, other.Branch)
}

func testRunLastAgent(t *testing.T, f *runFx) {
	ctx := t.Context()
	// Chat-only branch has no agent run.
	chatOnly := f.row("o", "chat-only", "k-chat-only")
	chatOnly.Mode = "chat"
	f.end(f.admit(chatOnly))
	if got, err := f.st.Runs().LastAgent(ctx, chatOnly.Tree, chatOnly.Branch); err != nil || got != nil {
		t.Fatalf("LastAgent(chat-only) = %+v, %v; want nil", got, err)
	}

	// Root branch with agent run, delegated child (excluded), then chat run returns root agent1.
	agent1 := f.admit(f.row("o", "root", "k-agent-1"))
	child := f.row("o", "child-only", "k-child")
	child.Parent, child.Root, child.Kind = agent1.ID, agent1.ID, "delegated"
	child.RootBranch = agent1.Branch
	f.end(f.admit(child))
	f.end(agent1)
	if got, err := f.st.Runs().LastAgent(ctx, "", child.Branch); err != nil || got != nil {
		t.Fatalf("LastAgent(delegated child without tree fallback) = %+v, %v; want nil", got, err)
	}
	chat1 := f.row("o", "root", "k-chat-1")
	chat1.Mode = "chat"
	f.end(f.admit(chat1))
	if got, err := f.st.Runs().LastAgent(ctx, agent1.Tree, agent1.Branch); err != nil || got == nil || got.ID != agent1.ID {
		t.Fatalf("LastAgent(root) = %+v, %v; want %s", got, err, agent1.ID)
	}

	// Forked branch with only a chat run falls back to tree's root_branch agent run.
	forkChat := f.row("o", "fork", "k-fork-chat")
	forkChat.Mode = "chat"
	forkChat.RootBranch = agent1.Branch
	f.end(f.admit(forkChat))
	if got, err := f.st.Runs().LastAgent(ctx, forkChat.Tree, forkChat.Branch); err != nil || got == nil || got.ID != agent1.ID {
		t.Fatalf("LastAgent(fork chat fallback) = %+v, %v; want %s", got, err, agent1.ID)
	}

	// Once the forked branch runs its own top-level agent run, it wins over root_branch.
	forkAgent := f.row("o", "fork", "k-fork-agent")
	forkAgent.RootBranch = agent1.Branch
	f.end(f.admit(forkAgent))
	if got, err := f.st.Runs().LastAgent(ctx, forkAgent.Tree, forkAgent.Branch); err != nil || got == nil || got.ID != forkAgent.ID {
		t.Fatalf("LastAgent(fork own agent) = %+v, %v; want %s", got, err, forkAgent.ID)
	}
}
