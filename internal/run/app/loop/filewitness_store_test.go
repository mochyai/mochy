//go:build darwin || linux

package loop_test

import (
	"context"
	"os"
	"strings"
	"testing"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fake"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
	"github.com/mochyai/mochy/internal/tool"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// upstream binds a chat model on the fake upstream srv.
type upstream struct{ srv *fakeoai.Server }

func (u upstream) Bind(ctx context.Context, _ modelapp.CallSpec) (modelapp.Bound, error) {
	m, err := protocol.Models{}.New(ctx, modeldomain.FormatOpenAI,
		modelapp.ModelConfig{BaseURL: u.srv.URL(), Upstream: "m"}, u.srv.Client().Transport)
	return modelapp.Bound{Model: m}, err
}

type oneWorld struct{ w execenv.World }

func (o oneWorld) Do(context.Context, kernel.BranchID) (execenv.World, error) {
	return o.w, nil
}

func fileCall(id, name, args string) fakeoai.Reply {
	return fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: id, Name: name, ArgPieces: []string{args}}}}
}

// TestReadWitnessRestoredFromHistory: a later attempt, in a process with its
// own catalog and no memory of the first, restores the persisted NodeMeta.File
// baseline: an external disk edit blocks Write and triggers an external-change
// notice on Edit, unread files still block Delete, and the updated Edit
// baseline persists for a subsequent attempt's Delete.
func TestReadWitnessRestoredFromHistory(t *testing.T) {
	t.Parallel()
	matrix.Fresh(t, migrations, func(t *testing.T, fresh func(t *testing.T) store.DB) {
		testWitnessRestored(t, fresh(t))
	})
}

func testWitnessRestored(t *testing.T, db store.DB) {
	s := newSubject(t, db)
	b := fake.NewBackend(t.TempDir())
	ref, err := b.New().Ensure(t.Context(), "w", execenv.Spec{Owner: subjectOwner, Label: "t"})
	if err != nil {
		t.Fatal(err)
	}
	w, err := b.New().Open(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	target, err := w.FS().Resolve(t.Context(), "f.txt")
	if err != nil || os.WriteFile(target.Path, []byte("first\nsecond\n"), 0o644) != nil {
		t.Fatal(err)
	}
	unreadTarget, err := w.FS().Resolve(t.Context(), "unread.txt")
	if err != nil || os.WriteFile(unreadTarget.Path, []byte("keep\n"), 0o644) != nil {
		t.Fatal(err)
	}
	// Each input is a run of its own, as a message sent after a finished
	// run is.
	drive := func(run kernel.RunID, input string, steps ...fakeoai.Reply) {
		t.Helper()
		s.startRun(run)
		s.AddInput(input, 0)
		res, err := s.driver(t, b, w, upstream{fakeoai.New(t, steps...)}).Drive(t.Context(), loopapp.DriveInput{Spec: loopapp.AttemptSpec{
			Run: run, Exec: kernel.ExecID(run), Owner: subjectOwner, Tree: subjectTree, Branch: subjectBranch,
			RootRun: run, RootBranch: subjectBranch, AdmitKey: "k", Lease: s.TakeLease(),
			Config: loopapp.AttemptConfig{Selection: tool.Selection{Mode: "agent", Groups: []string{toolsapp.GroupFS}}}}})
		if err != nil || res.Kind != loopapp.Ended {
			t.Fatalf("Drive = %+v, %v", res, err)
		}
	}
	drive(subjectRun, "read it", fileCall("r1", toolsapp.ToolReadFile, `{"file_path":"f.txt","limit":1}`), fakeoai.Text("read"))

	// External edit after subjectRun's Read: run2 must detect the version drift
	// from the restored NodeMeta.File baseline (blocking Write and annotating Edit).
	if err := os.WriteFile(target.Path, []byte("first\nexternal\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	drive("run2", "check baseline",
		fileCall("w1", toolsapp.ToolWriteFile, `{"file_path":"f.txt","content":"clobber\n"}`),
		fileCall("e1", toolsapp.ToolEditFile, `{"file_path":"f.txt","old_string":"first","new_string":"FIRST"}`),
		fileCall("d0", toolsapp.ToolDeleteFile, `{"file_path":"unread.txt"}`),
		fakeoai.Text("edited"),
	)
	got, err := os.ReadFile(target.Path)
	if err != nil || string(got) != "FIRST\nexternal\n" {
		t.Fatalf("f.txt after run2 = %q, %v", got, err)
	}
	if unreadGot, err := os.ReadFile(unreadTarget.Path); err != nil || string(unreadGot) != "keep\n" {
		t.Fatalf("unread.txt after run2 = %q, %v", unreadGot, err)
	}

	// run3 restores run2's persisted Edit baseline and can Delete f.txt without re-reading.
	drive("run3", "delete edited",
		fileCall("d1", toolsapp.ToolDeleteFile, `{"file_path":"f.txt"}`),
		fakeoai.Text("deleted"),
	)
	if _, err := os.Stat(target.Path); !os.IsNotExist(err) {
		t.Fatalf("f.txt still exists after run3 Delete: err=%v", err)
	}

	h, err := s.ReadMessages(t.Context(), subjectBranch)
	if err != nil {
		t.Fatal(err)
	}
	byCall := map[string]string{}
	for _, n := range messagesOf(t, h) {
		if n.Msg.Role == "tool" {
			byCall[n.Msg.ToolCallID] = n.Msg.Content
		}
	}
	if !strings.Contains(byCall["w1"], "modified since read") {
		t.Fatalf("w1 Write = %q, want modified-since-read refusal from restored witness", byCall["w1"])
	}
	if !strings.Contains(byCall["e1"], "changed on disk") {
		t.Fatalf("e1 Edit = %q, want external change note from restored witness", byCall["e1"])
	}
	if !strings.Contains(byCall["d0"], "not been read") {
		t.Fatalf("d0 unread Delete = %q, want not-read refusal", byCall["d0"])
	}
	if !strings.Contains(byCall["d1"], "File deleted successfully") {
		t.Fatalf("d1 Delete = %q, want deletion authorized by restored Edit baseline", byCall["d1"])
	}
}

// startRun hands the branch to run, its own root execution, as admission
// does once the run before it ended; subjectRun is already started.
func (s *subject) startRun(run kernel.RunID) {
	s.t.Helper()
	if run == subjectRun {
		return
	}
	exec := kernel.ExecID(run)
	err := s.d.Stores.Loop().InTx(s.t.Context(), func(ctx context.Context, tx store.Tx, _ *actapp.Listing) error {
		if _, err := query.Of(tx).Exec(`UPDATE execution_executions SET state = 'ended'
			WHERE branch = ? AND kind = 'run' AND id <> ?`, subjectBranch, string(exec)); err != nil {
			return err
		}
		p, err := runapp.EncodeAttempt(runapp.AttemptPayload{Run: run, Exec: exec, Branch: subjectBranch})
		if err != nil {
			return err
		}
		item, _, err := s.d.Stores.Work.EnqueueTx(ctx, tx, workapp.EnqueueReq{Kind: runapp.KindAttempt,
			Key: workdomain.DedupeKey(run), Payload: p})
		if err != nil {
			return err
		}
		_, _, err = s.d.Exec.StartIn(ctx, s.d.Exec.Unit(tx), execapp.StartCmd{ID: exec, Kind: execdomain.KindRun,
			Delivery: execdomain.Foreground, Work: workdomain.ItemID(item), Owner: subjectOwner, Branch: subjectBranch, RootRun: run})
		return err
	})
	if err != nil {
		s.t.Fatal(err)
	}
}

// driver is a Driver on s's stores with its own tool catalog over b.
func (s *subject) driver(t *testing.T, b *fake.Backend, w execenv.World, m upstream) *loopapp.Driver {
	t.Helper()
	cat, err := toolsapp.RegisterTools(t.Context(), toolsapp.Deps{Clock: wallclock.Clock{}, Worlds: b.New()},
		toolsapp.GeneralTools(toolsapp.GeneralDeps{}))
	if err != nil {
		t.Fatal(err)
	}
	p := loopapp.Ports{History: s.d.Stores.Conversation, Inputs: s.d.Stores.Inbox,
		Settlements: loopapp.Settlements{Inbox: s.d.Stores.Inbox, Exec: s.d.Exec}, Tools: cat,
		Worlds: oneWorld{w}, Execs: s.ToolExecs, Models: m, Files: cat, DB: s.d.DB}
	return loopapp.NewDriver(p, s.d.Stores.Loop(), cat.Execute, loopapp.Options{Clock: wallclock.Clock{}})
}
