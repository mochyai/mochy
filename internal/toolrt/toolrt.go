package toolrt

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	einotool "github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/tool"
)

// ErrNotAwaitable is returned by an AwaitFunc for a Deferred that is not a
// background continuation.
var ErrNotAwaitable = errors.New("toolrt: deferred is not awaitable")

// Tool is an eino tool with its static traits.
type Tool interface {
	einotool.BaseTool
	Traits() tool.Traits
}

// OutcomeRunner is a tool that executes directly and returns a full Outcome
// (such as structured display metadata alongside text). Implementors must
// follow toolrt.Exec error semantics: validation and domain errors return
// (ErrorOutcome(err), nil); canceled or infrastructure errors return
// (Outcome{}, err).
type OutcomeRunner interface {
	Tool
	Run(ctx context.Context, sc Scope, args string) (Outcome, error)
}

// Intent is a tool that only encodes what its owner should do later (a
// question or a delegation). Execute calls Intent instead of running it.
type Intent interface {
	Tool
	Intent(ctx context.Context, sc Scope, args string) (tool.Deferred, error)
}

// Resumable is a tool whose work is a process in the World, so it can go to
// the background and be awaited again by StartKey from any process. args
// are the call's arguments, which the background handle keeps. Start returns
// the key of every command it sent, with its error when it could not tell
// whether the command started; only a start refused before the send has no
// key.
type Resumable interface {
	Tool
	Start(ctx context.Context, sc Scope, args string) (execenv.StartKey, error)
	Await(ctx context.Context, sc Scope, key execenv.StartKey, args string) (Outcome, error)
	Stop(ctx context.Context, sc Scope, key execenv.StartKey) error
}

// Scope is everything one tool call runs under. It is built per call.
// Lease is nil when the call holds no fence (a continuation). A zero
// YieldAfter with a nil YieldNow never goes to the background. Files is
// what the model currently sees of files, the read witness; nil means
// nothing. Call is the model's id of the call, the one its card shows;
// Tree is the run's tree.
type Scope struct {
	Owner     kernel.OwnerID
	Run       kernel.RunID
	RootRun   kernel.RunID
	ParentRun kernel.RunID
	RunExec   kernel.ExecID
	Branch    kernel.BranchID
	Tree      kernel.TreeID
	Exec      kernel.ExecID
	Pos       tool.Pos
	Call      string
	Lease     *kernel.LeaseRef
	// LeaseSource, when set for a detachable in-process call, reads the
	// call's current lease across a foreground-to-background handoff.
	LeaseSource kernel.LeaseSource
	// Model is the catalog model id of the call's round, empty for the
	// deployment default: whose built-in search WebSearch may use.
	Model     string
	Selection tool.Selection
	// ImageGenUsed is the number of generate_image calls already recorded in
	// this run (committed history plus earlier calls in the current round),
	// supplied by the loop so the per-run cap survives takeovers and restarts.
	ImageGenUsed int
	World        execenv.World
	Emit         Emitter
	YieldAfter   time.Duration
	YieldNow     <-chan struct{}
	// Drain closes when this process begins to drain. A wait on a World
	// process ends as its yield would, so the call's result commits here
	// and the next process reads the same process on; a call running in
	// this process's memory ignores it, for it cannot move.
	Drain <-chan struct{}
	Files *tool.FileContext
	// Todos is the branch's open todo list before this call runs, folded from
	// committed history and any earlier update_plan call in the same round.
	Todos []tool.TodoItem
	// PathPolicy constrains which world or cloud-space paths file tools may
	// write for this run (for example, env_locked space:/ read-only fencing);
	// nil imposes no extra restriction.
	PathPolicy *PathPolicy
	// Hidden marks a background internal run (not a user-visible conversation
	// turn), allowing tools such as memory writes to enforce maintenance
	// admission invariants.
	Hidden bool
	// Hint reports, in a background continuation, that the command may be
	// waiting for input, quoting its latest output; nil elsewhere.
	Hint func(tail string)
}

// AwaitScope identifies a background continuation; Hint and Lease are set
// by the continuation's runner and never stored.
type AwaitScope struct {
	Owner   kernel.OwnerID
	Run     kernel.RunID
	RunExec kernel.ExecID
	Exec    kernel.ExecID
	Hint    func(tail string) `json:"-"`
	Lease   *kernel.LeaseRef  `json:"-"`
}

// NoticeWithdraw names a pending same-branch TaskNotice whose output a tool
// result already returned, withdrawn atomically when the result commits. If
// the notice was already claimed or withdrawn before commit, Fallback (an
// error result text) replaces the result so the notice is never delivered
// twice.
type NoticeWithdraw struct {
	Item     string
	Fallback string
}

// Outcome is the end of one tool call: a Result (an error result when
// IsError), or a Deferred settled later. Failed marks a result that is not
// an error to the model but whose work failed, a command that exited
// non-zero: the call's execution so ended ends failed. Err is the error
// an error result reports, which decides how the execution ends
// (cancelled, timed out or failed); a producer of an error result that an
// error ended sets it, or the execution ends failed. Spill is set when the full result was
// written elsewhere and Result holds only a preview. File is the file
// state a file tool observed or wrote, persisted with the result; Notices
// are the change notices it delivered. Display is the result's
// display-only metadata, a JSON object of tool_result_metadata fields the
// model never sees; Sources name the external content the result
// carries. Both are persisted on the result.
type Outcome struct {
	Result   *schema.ToolResult
	IsError  bool
	Failed   bool
	Err      error
	Spill    *tool.SpillRef
	Deferred *tool.Deferred
	File     *tool.FileState
	Notices  []tool.FileNotice
	Display  json.RawMessage
	Sources  []wire.SourceID
	// Running marks a Resumable's result for a command that still runs
	// once its wait ended: the call goes to the background with this
	// result as its receipt. Read is how far the call read a command's
	// output, committed with its result. WithdrawNotice, when set, names a
	// pending same-branch TaskNotice whose output this result already
	// returned (and the fallback error text if it was already taken),
	// withdrawn in the same Tx so it is not delivered twice.
	Running        bool
	Read           *tool.ProcessRead
	WithdrawNotice *NoticeWithdraw
	// Events are custom stream events the run shows right before the
	// call's result, not kept in history.
	Events []runevent.Event
	// Release, set on a Resumable's final result, frees what its world
	// keeps of the call's process (its output and start record). The
	// caller calls it once the result is durable, or once the call can no
	// longer be dispatched again; until then a redispatch reattaches. It
	// returns at once.
	Release func(ctx context.Context) `json:"-"`
}

// Invocation is one call of the tool Name with raw JSON Args.
type Invocation struct {
	Scope
	Name string
	Args string
}

// Exec runs one tool call. A returned error is not a tool result: the call
// did not end and the caller decides from Traits.Idempotent.
type Exec func(ctx context.Context, inv Invocation) (Outcome, error)

// AwaitFunc continues a background Deferred, reporting progress to emit.
type AwaitFunc func(ctx context.Context, sc AwaitScope, d tool.Deferred, emit Emitter) (Outcome, error)

// Emitter publishes a running tool's progress for exec. Output appends a
// chunk of the tool's own output; it is kept only where a background read
// can see it, and is otherwise dropped.
type Emitter interface {
	Progress(exec kernel.ExecID, p tool.Progress) error
	Output(exec kernel.ExecID, data []byte) error
}
