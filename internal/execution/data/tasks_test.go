package data_test

import (
	"context"
	"encoding/json"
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
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// The task view holds only the executions that went to the background,
// ended ones included (old TestTaskViewHoldsOnlyWhatWentToTheBackground).
func TestTaskViewMatrix(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{executiondata.Migrations()}, func(t *testing.T, db store.DB) {
		t.Run("HoldsOnlyWhatWentToTheBackground", func(t *testing.T) { testTaskView(t, newRunFx(t, db)) })
		t.Run("PanelAgents", func(t *testing.T) { testPanelAgents(t, newRunFx(t, db)) })
		t.Run("Keys", func(t *testing.T) { testTaskViewKeys(t, newRunFx(t, db)) })
		t.Run("FailureReason", func(t *testing.T) { testTaskFailureReason(t, newRunFx(t, db)) })
		t.Run("ListsBesideAnOpenWriter", func(t *testing.T) { testTaskListBesideWriter(t, newRunFx(t, db)) })
		t.Run("DelegatedAndIndependentSubagents", func(t *testing.T) { testTaskDelegatedAndIndependentSubagents(t, newRunFx(t, db)) })
	})
}

func testPanelAgents(t *testing.T, f *runFx) {
	parent := f.admit(f.row("o", "parent", "k"))
	child := f.delegate(parent, "child", "spawn")
	f.setRoot(child.ID, `delivery = 'background'`)
	check := func(active kernel.ExecID) {
		t.Helper()
		list, err := f.svc.TaskPanel(t.Context(), kernel.Principal{Owner: parent.Owner}, parent.Tree, true)
		if err != nil || len(list.Agents) != 1 || len(list.Tasks) != 1 || list.Tasks[0].ID != child.ID {
			t.Fatalf("panel = %+v, %v", list, err)
		}
		a := list.Agents[0]
		if a.Parent != parent.Branch || a.ParentRun != parent.ID || a.Session != child.Branch || a.Call != "spawn" || a.Active != active {
			t.Fatalf("agent = %+v, want active %q", a, active)
		}
	}
	if list, err := f.svc.TaskPanel(t.Context(), kernel.Principal{Owner: parent.Owner}, parent.Tree, false); err != nil || len(list.Agents) != 0 || len(list.Tasks) != 1 {
		t.Fatalf("tasks without agents = %+v, %v", list, err)
	}
	check(child.ID)
	f.setRoot(child.ID, `state = 'ended', outcome_status = 'completed', ended_at = started_at`)
	check("")
	next := f.admit(f.row("o", "child", "resume"))
	check(next.ID)
	for _, p := range []kernel.Principal{{Owner: "other"}, {Owner: parent.Owner}} {
		tree := parent.Tree
		if p.Owner == parent.Owner {
			tree = "other"
		}
		if list, err := f.svc.TaskPanel(t.Context(), p, tree, true); err != nil || len(list.Agents) != 0 {
			t.Fatalf("unrelated panel = %+v, %v", list, err)
		}
	}
}

// The listing only reads, a sub-agent's rounds included, so it reads
// beside a transaction that holds the writer instead of waiting for it.
func testTaskListBesideWriter(t *testing.T, f *runFx) {
	run := f.admit(f.row("o", "b", "k"))
	bg := f.tool(run, "bg", "Shell", "c-bg")
	f.setRoot(bg, `delivery = 'background', work_item = 'w-bg'`)
	sub := f.delegate(run, "sub", "c-sub")
	f.setRoot(sub.ID, `delivery = 'background'`)
	// Append one completed round to sub's stream so streamReads.ReadRange runs
	// on the read snapshot beside the open writer.
	if err := f.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		u := f.st.Bind(tx)
		lease, err := f.hold(t, domain.FenceKeyOf(domain.KindRun, sub.Branch, sub.ID), u)
		if err != nil {
			return err
		}
		return u.Stream().Append(ctx, sub.ID, 0, lease, []domain.Chunk{
			genStart(1, lease.Gen, 1),
			data(2, lease.Gen, 1, `{"type":"TEXT_MESSAGE_END"}`),
		})
	}); err != nil {
		t.Fatal(err)
	}

	held, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	opened := sync.OnceFunc(func() { close(held) })
	go func() {
		done <- f.db.InTx(t.Context(), func(context.Context, store.Tx) error {
			opened()
			<-release
			return nil
		})
	}()
	select {
	case <-held:
	case werr := <-done:
		t.Fatalf("writer transaction failed before opening: %v", werr)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	got, err := f.svc.Tasks(ctx, kernel.Principal{Owner: run.Owner}, run.Tree)
	close(release)
	if werr := <-done; werr != nil {
		t.Fatal(werr)
	}
	if err != nil || len(got) != 2 {
		t.Fatalf("Tasks beside an open writer = %+v, %v; want both tasks without waiting", got, err)
	}
	var subTask *app.TaskView
	for i := range got {
		if got[i].ID == sub.ID {
			subTask = &got[i]
		}
	}
	if subTask == nil || subTask.Rounds != 1 {
		t.Fatalf("sub-agent task beside an open writer = %+v, want Rounds == 1", subTask)
	}
}

// tool starts a foreground tool execution of run labelled with tool and call.
func (f *runFx) tool(run app.RunRow, id, tool, call string) kernel.ExecID {
	f.t.Helper()
	exec := kernel.ExecID(f.name(id))
	err := f.db.InTx(f.t.Context(), func(ctx context.Context, tx store.Tx) error {
		_, _, err := f.svc.StartIn(ctx, f.st.Bind(tx), app.StartCmd{ID: exec, Kind: domain.KindTool, Parent: run.ID,
			Delivery: domain.Foreground, Owner: run.Owner, Branch: run.Branch, RootRun: kernel.RunOf(run.Root),
			Label: domain.Label{Tool: tool, Call: call}})
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return exec
}

func testTaskView(t *testing.T, f *runFx) {
	run := f.admit(f.row("o", "b", "k"))
	p := kernel.Principal{Owner: run.Owner}
	fg := f.tool(run, "fg", "WebFetch", "c-fg")
	f.setRoot(fg, `state = 'ended', outcome_status = 'completed', ended_at = started_at`)
	started := f.tool(run, "started", "Shell", "c-started")
	f.setRoot(started, `delivery = 'background', work_item = 'w-started'`)
	read := f.tool(run, "read", "Shell", "c-read")
	f.setRoot(read, `delivery = 'background', work_item = 'w-read', state = 'ended', outcome_status = 'completed', ended_at = started_at`)
	sub := f.row("o", "sub", "k-sub")
	sub.Parent, sub.Root, sub.Kind = run.ID, run.ID, "delegated"
	f.admit(sub)
	other := f.admit(f.row("o2", "b2", "k"))
	theirs := f.tool(other, "theirs", "Shell", "c-theirs")
	f.setRoot(theirs, `delivery = 'background', work_item = 'w-theirs'`)

	got, err := f.svc.Tasks(t.Context(), p, run.Tree)
	if err != nil {
		t.Fatal(err)
	}
	var ids []kernel.ExecID
	for _, v := range got {
		ids = append(ids, v.ID)
	}
	slices.Sort(ids)
	if want := []kernel.ExecID{read, started}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("Tasks = %v; want %v", ids, want)
	}
	for _, v := range got {
		switch v.ID {
		case started:
			if v.Status != app.TaskRunning || v.FinishedAt != nil || v.Tool != "Shell" || v.Call != "c-started" ||
				v.Run != run.ID || v.Session != run.Branch {
				t.Errorf("running task = %+v", v)
			}
		case read:
			if v.Status != "completed" || v.FinishedAt == nil {
				t.Errorf("ended task = %+v", v)
			}
		}
	}
	// What never went to the background is not a task, nor is another
	// owner's task or one of another tree.
	for _, id := range []kernel.ExecID{fg, sub.ID, run.ID, theirs, "absent"} {
		if _, err := f.svc.Task(t.Context(), p, run.Tree, id); !errors.Is(err, app.ErrTaskNotFound) {
			t.Errorf("Task(%s) = %v; want ErrTaskNotFound", id, err)
		}
	}
	if _, err := f.svc.Task(t.Context(), p, "another-tree", started); !errors.Is(err, app.ErrTaskNotFound) {
		t.Errorf("Task of another tree = %v", err)
	}
	if _, err := f.svc.StopTask(t.Context(), p, run.Tree, fg); !errors.Is(err, app.ErrTaskNotFound) {
		t.Errorf("StopTask of a foreground call = %v", err)
	}
}

// A task's keys are fixed: internal fields never show (old TestTaskViewKeys).
func testTaskViewKeys(t *testing.T, f *runFx) {
	run := f.admit(f.row("o", "b", "k"))
	id := f.tool(run, "t", "Shell", "c")
	f.setRoot(id, `delivery = 'background', work_item = 'w-t', state = 'ended', outcome_status = 'interrupted', ended_at = started_at`)
	v, err := f.svc.Task(t.Context(), kernel.Principal{Owner: run.Owner}, run.Tree, id)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	want := []string{"call_id", "created_at", "finished_at", "id", "run_id", "session_id", "started_at", "status", "tool"}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys = %v; want %v", keys, want)
	}
	v.FinishedAt = nil
	b, _ = json.Marshal(v)
	running := map[string]any{}
	if json.Unmarshal(b, &running) != nil || len(running) != len(want)-1 || running["finished_at"] != nil {
		t.Fatalf("a running task has keys %v", running)
	}
}

func testTaskFailureReason(t *testing.T, f *runFx) {
	run := f.admit(f.row("o", "b", "k"))
	id := f.tool(run, "failed", "Agent", "c-follow-up")
	f.setRoot(id, `delivery = 'background', work_item = 'w-failed', state = 'ended', outcome_status = 'failed', outcome_reason = 'branch already has an active run', ended_at = started_at`)
	got, err := f.svc.Tasks(t.Context(), kernel.Principal{Owner: run.Owner}, run.Tree)
	if err != nil || len(got) != 1 {
		t.Fatalf("Tasks = %+v, %v", got, err)
	}
	if got[0].Status != "failed" || got[0].FailureReason != "branch already has an active run" || got[0].Call != "c-follow-up" {
		t.Fatalf("failed task = %+v", got[0])
	}
	body, err := json.Marshal(got[0])
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatal(err)
	}
	if wire["failure_reason"] != got[0].FailureReason || wire["error"] != nil {
		t.Fatalf("task response = %s", body)
	}
}

func testTaskDelegatedAndIndependentSubagents(t *testing.T, f *runFx) {
	parent := f.admit(f.row("o", "parent", "k-parent"))
	p := kernel.Principal{Owner: parent.Owner}

	// Foreground tool rows on both parent and child branches must not affect
	// background task filtering or first-delegation lookups.
	f.end(app.RunRow{ID: f.tool(parent, "fg-p1", "Shell", "c-fg-p1")})
	bgTool := f.tool(parent, "bg-tool", "Shell", "c-bg-tool")
	f.setRoot(bgTool, `delivery = 'background', work_item = 'w-bg-tool'`)

	child1 := f.delegate(parent, "child", "spawn-1")
	f.end(app.RunRow{ID: f.tool(child1, "fg-c1", "Shell", "c-fg-c1")})
	f.end(child1)

	// A second delegation on the same child branch must not create a second
	// agent row; membership stays anchored at the first delegation (spawn-1).
	child2 := f.row("o", "child", "k-child-2")
	child2.Parent, child2.Root, child2.Kind = parent.ID, parent.ID, "delegated"
	c2Start := startOf(child2)
	c2Start.Label = domain.Label{Tool: "Agent", Call: "spawn-2"}
	if err := f.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		_, err := f.svc.AdmitRunIn(ctx, f.st.Bind(tx), child2, c2Start)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.end(child2)

	// An independently resumed run (parent IS NULL) on the delegated child
	// branch that moved to background must still resolve to parent.Tree via
	// the branch's first delegation and show as the active run of that agent.
	resumedBg := f.row("o", "child", "k-resume-bg")
	resumedBg.Tree = kernel.TreeID(f.name("t-child-own"))
	f.admit(resumedBg)
	f.setRoot(resumedBg.ID, `delivery = 'background'`)

	// A non-delegated root run with parent IS NULL and delivery = 'background'
	// has no parent tree (firstDelegation is NULL) and must not appear in any
	// tree's task panel.
	standalone := f.row("o", "standalone", "k-standalone")
	standalone.Tree = kernel.TreeID(f.name("t-standalone"))
	f.admit(standalone)
	f.setRoot(standalone.ID, `delivery = 'background'`)

	// Another tree of the same owner with its own background tool and sub-agent
	// must stay isolated from parent.Tree.
	sibling := f.row("o", "sibling", "k-sibling")
	sibling.Tree = kernel.TreeID(f.name("t-sibling"))
	f.admit(sibling)
	sibBg := f.tool(sibling, "sib-bg", "Shell", "c-sib-bg")
	f.setRoot(sibBg, `delivery = 'background', work_item = 'w-sib-bg'`)
	sibChild := f.row("o", "sib-child", "k-sib-child")
	sibChild.Tree = sibling.Tree
	sibChild.Parent, sibChild.Root, sibChild.Kind = sibling.ID, sibling.ID, "delegated"
	sibStart := startOf(sibChild)
	sibStart.Label = domain.Label{Tool: "Agent", Call: "spawn-sib"}
	if err := f.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		_, err := f.svc.AdmitRunIn(ctx, f.st.Bind(tx), sibChild, sibStart)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	panel, err := f.svc.TaskPanel(t.Context(), p, parent.Tree, true)
	if err != nil {
		t.Fatal(err)
	}
	var gotIDs []kernel.ExecID
	for _, v := range panel.Tasks {
		gotIDs = append(gotIDs, v.ID)
	}
	wantIDs := []kernel.ExecID{bgTool, resumedBg.ID}
	slices.Sort(gotIDs)
	slices.Sort(wantIDs)
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("parent Tasks = %v, want %v", gotIDs, wantIDs)
	}
	if len(panel.Agents) != 1 || panel.Agents[0].Call != "spawn-1" || panel.Agents[0].Session != child1.Branch || panel.Agents[0].Active != resumedBg.ID {
		t.Fatalf("parent Agents = %+v, want single agent spawn-1 active=%s", panel.Agents, resumedBg.ID)
	}

	standalonePanel, err := f.svc.TaskPanel(t.Context(), p, standalone.Tree, true)
	if err != nil || len(standalonePanel.Tasks) != 0 || len(standalonePanel.Agents) != 0 {
		t.Fatalf("standalone panel = %+v, %v; want empty", standalonePanel, err)
	}

	sibPanel, err := f.svc.TaskPanel(t.Context(), p, sibling.Tree, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(sibPanel.Tasks) != 1 || sibPanel.Tasks[0].ID != sibBg {
		t.Fatalf("sibling Tasks = %+v, want [%s]", sibPanel.Tasks, sibBg)
	}
	if len(sibPanel.Agents) != 1 || sibPanel.Agents[0].Call != "spawn-sib" || sibPanel.Agents[0].Active != sibChild.ID {
		t.Fatalf("sibling Agents = %+v, want single agent spawn-sib active=%s", sibPanel.Agents, sibChild.ID)
	}
}
