package shelltool

import (
	"context"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
)

// Sessions are the background tasks of a conversation as write_stdin and
// TaskStop reach them; execution's ToolExecs satisfies it.
type Sessions interface {
	BeginRead(ctx context.Context, sc execapp.ToolScope, id, reader kernel.ExecID) (execapp.Session, error)
	Running(ctx context.Context, sc execapp.ToolScope, tool string) ([]execapp.Session, error)
	StopTask(ctx context.Context, sc execapp.ToolScope, id kernel.ExecID) (execapp.TaskStopped, error)
}

// Reads say how far the model has read a command exec runs; execution's
// ToolExecs satisfies it.
type Reads interface {
	WaitRead(ctx context.Context, exec kernel.ExecID) (execapp.ReadState, error)
	ReadOf(ctx context.Context, exec kernel.ExecID) (execapp.ReadState, bool, error)
}

// Notices looks up a pending completion notice on a branch by idempotency key;
// inbox/app.PendingNotice satisfies it.
type Notices interface {
	Do(ctx context.Context, p kernel.Principal, branch kernel.BranchID, key inboxdomain.IdempotencyKey) (inboxdomain.Item, bool, error)
}

// Deps are the ports the shell tools use.
type Deps struct {
	Sessions    Sessions
	Reads       Reads
	Notices     Notices
	Worlds      toolbase.Worlds
	Resolve     *envapp.ResolveWorld
	TaskStopper toolrt.TaskStopper
	Clock       kernel.Clock
}

// Tools returns exec_command, write_stdin, and TaskStop.
func Tools(d Deps) []toolrt.Tool {
	return []toolrt.Tool{
		execCommand{reads: d.Reads, clock: d.Clock},
		writeStdin(d.Sessions, d.Worlds, d.Resolve, d.Notices, d.Clock),
		taskStop(d.Sessions, d.TaskStopper),
	}
}
