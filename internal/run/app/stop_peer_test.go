//go:build darwin || linux

package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fake"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
)

// peers runs fn with two instances over one PG database: each its own
// store (pool, process identity, LISTEN/NOTIFY Hint bus), as two server
// processes are. SQLite takes one process per state directory.
func peers(t *testing.T, fn func(t *testing.T, a, b fx)) {
	matrix.Reopen(t, migrations, "", func(t *testing.T, open func(*testing.T) store.DB) {
		first := open(t)
		if first.Engine() == store.EngineSQLite {
			t.Skip("SQLite runs one process per state directory")
		}
		fn(t, newDepsAs(t, first, nil), newDepsAs(t, open(t), nil))
	})
}

// unread is a command nobody has read yet.
type unread struct{}

func (unread) WaitRead(context.Context, kernel.ExecID) (execapp.ReadState, error) {
	return execapp.ReadState{}, nil
}

func (unread) ReadOf(context.Context, kernel.ExecID) (execapp.ReadState, bool, error) {
	return execapp.ReadState{}, false, nil
}

// sleepShell is a real foreground exec_command call on a fake world that
// runs on this host; the command writes its pid to pidFile, then sleeps as
// that pid.
func sleepShell(t *testing.T, root kernel.ExecID, pidFile string) (*toolsapp.Catalog, toolrt.Invocation) {
	t.Helper()
	b := fake.NewBackend(t.TempDir())
	p := b.New()
	ref, err := p.Ensure(t.Context(), "w", execenv.Spec{Owner: owner, Label: "t"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Destroy(context.Background(), ref) })
	w, err := p.Open(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	clock := logicalclock.New(time.Now())
	cat, err := toolsapp.RegisterTools(t.Context(), toolsapp.Deps{Clock: clock, Worlds: p},
		toolsapp.GeneralTools(toolsapp.GeneralDeps{Reads: unread{}, Clock: clock}))
	if err != nil {
		t.Fatal(err)
	}
	pos := tool.Pos{Path: "t", Round: 1}
	exec := kernel.DeriveExecID(string(root), pos)
	args, _ := json.Marshal(struct {
		Cmd string `json:"cmd"`
	}{"echo $$ > " + pidFile + "; exec sleep 600"})
	return cat, toolrt.Invocation{
		Scope: toolrt.Scope{Owner: owner, Run: "r1", RunExec: root, Branch: "b1", Exec: exec, Pos: pos,
			Lease:     &kernel.LeaseRef{Key: kernel.ExecFenceKey(exec), Gen: 1},
			Selection: tool.Selection{Mode: "agent", Groups: []string{toolsapp.GroupShell}}, World: w},
		Name: toolsapp.ToolExecCommand, Args: string(args),
	}
}

// TestDeleteBranchKillsSleepOnPeer: instance A runs `sleep 600` for a
// run's attempt; instance B deletes the branch. Within 2s the attempt's
// ctx ends with the deleted stop, the sleep process is gone and its call
// returns as stopped; a later append on the branch is refused as deleted.
func TestDeleteBranchKillsSleepOnPeer(t *testing.T) {
	t.Parallel()
	peers(t, func(t *testing.T, a, b fx) {
		w, _ := claimed(t, a, "1", time.Minute)
		open(t, a, w)
		root := rootExec(t, a, w)
		a.Exec.StopWatch().Start(t.Context())
		actx, release := a.Exec.Watch(t.Context(), root, owner)
		defer release()
		pidFile := filepath.Join(t.TempDir(), "pid")
		cat, inv := sleepShell(t, root, pidFile)
		type ran struct {
			out toolrt.Outcome
			err error
		}
		done := make(chan ran, 1)
		go func() {
			o, err := cat.Execute(actx, inv)
			done <- ran{o, err}
		}()
		pid := waitPid(t, pidFile)

		if _, err := deleteBranch(b).Do(ctx, owner, w.Branch); err != nil {
			t.Fatalf("delete on B: %v", err)
		}
		deleted := time.Now()
		var r ran
		select {
		case r = <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("the sleep on A outlived the delete on B by 10s")
		}
		t.Logf("stopped %v after the delete", time.Since(deleted))
		if got := context.Cause(actx); !errors.Is(got, execdomain.ErrStopped) || got.Error() != execdomain.Stopped(execdomain.StopDeleted).Error() {
			t.Fatalf("attempt cause %v, want the deleted stop", got)
		}
		if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
			t.Fatalf("sleep pid %d still exists: %v", pid, err)
		}
		if r.err == nil && !r.out.IsError {
			t.Fatalf("killed call = %+v, want a stopped result", r.out)
		}
		_, err := writes(a).CommitRound(ctx, w, assistant(w, "late"))
		if !errors.Is(err, wire.ErrBranchDeleted) && !errors.Is(err, convdomain.ErrBranchDeleted) {
			t.Fatalf("append after the delete = %v, want ErrBranchDeleted", err)
		}
	})
}

// waitPid reads the pid the running shell wrote to file.
func waitPid(t *testing.T, file string) int {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		b, err := os.ReadFile(file)
		if n, _ := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && n > 0 {
			return n
		}
	}
	t.Fatal("the shell never wrote its pid")
	return 0
}
