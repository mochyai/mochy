// Package app holds the run use cases and the ports they need: admission,
// send-now, attempts, delegation, wake-ups and run queries.
package app

import (
	"context"
	"errors"
	"time"

	agentapp "github.com/mochyai/mochy/internal/agent/app"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/tool"
)

var (
	// ErrAdmitKeyTaken: an admission lost the (owner, admit_key) unique race.
	ErrAdmitKeyTaken = errors.New("run: admit key taken by a concurrent admission")
	// ErrBranchHeld: the branch's writer key is held although no run of
	// the branch is active (a run end lets it go in its own commit, so
	// only an attempt that never reached it holds it now), so a wake has
	// nothing it may move into history; the wake item retries.
	ErrBranchHeld = errors.New("run: branch writer key still held")
	// ErrCanceled: the run end found the root stopping under an outcome
	// that is not stopped; nothing written.
	ErrCanceled = errors.New("run: cancellation committed")
	// ErrRunNotEnded: a RunEndPlan whose outcome is not a terminal one.
	ErrRunNotEnded = errors.New("run: run end plan carries no outcome")
	// ErrBadIntent: a deferred delegation call carries no decodable intent.
	ErrBadIntent = errors.New("run: invalid delegation intent")
	// ErrUnsupportedContent: a message carries a part other than text; files
	// are not linked in this server, so it is rejected rather than dropped (as M27).
	ErrUnsupportedContent = errors.New("run: message part not supported")
	// ErrTurnQueued: StopByKey found no execution under a key's derived
	// root, because the admission under the key queued its message.
	ErrTurnQueued = errors.New("run: admission under the key queued its turn")
	// ErrEnvPolicyMismatch: an isolated preset was selected on an existing
	// personal conversation; boundaries are fixed at tree creation.
	ErrEnvPolicyMismatch = errors.New("run: isolated agent preset cannot run in an existing personal conversation; start a new conversation")
)

// RunStore reads committed runs: execution's run rows. Get
// returns domain.ErrRunNotFound; Active, Last and ByAdmitKey return nil
// when there is none.
type RunStore interface {
	Origin(ctx context.Context, b kernel.BranchID) (*execapp.SubagentOrigin, error)
	Get(ctx context.Context, id kernel.RunID) (domain.Record, error)
	Active(ctx context.Context, b kernel.BranchID) (*domain.Record, error)
	Last(ctx context.Context, b kernel.BranchID) (*domain.Record, error)
	LastAgent(ctx context.Context, tree kernel.TreeID, b kernel.BranchID) (*domain.Record, error)
	ByAdmitKey(ctx context.Context, o kernel.OwnerID, k domain.AdmitKey) (*domain.Record, error)
	ListActive(ctx context.Context, o kernel.OwnerID) ([]domain.Record, error)
}

// AgentSelection is the client's agent choice; agent interprets it.
type AgentSelection = agentapp.RunSelection

// InlineAgent is an agent spec a request carries (the old agent_config).
type InlineAgent = agentapp.InlineAgent

// ConfigResolver freezes a run's config; Configs is the one implementation
// outside tests.
type ConfigResolver interface {
	Resolve(ctx context.Context, o kernel.OwnerID, b kernel.BranchID, sel *AgentSelection) (domain.ConfigSnapshot, error)
	ResolveWithLast(ctx context.Context, o kernel.OwnerID, b kernel.BranchID, last *domain.Record) (domain.ConfigSnapshot, error)
}

// BranchReader is conversation's committed state: its store outside a Tx,
// its BranchReads inside one.
type BranchReader interface {
	Status(ctx context.Context, b kernel.BranchID) (convdomain.BranchStatus, error)
	TreeOwner(ctx context.Context, tree kernel.TreeID) (kernel.OwnerID, error)
	Tail(ctx context.Context, b kernel.BranchID) (convdomain.Tail, error)
	Leaf(ctx context.Context, b kernel.BranchID) (kernel.NodeID, error)
}

// AdmissionPlan is what Stores.Admit commits. A plan with a nil Run only
// queues Message in the branch inbox.
type AdmissionPlan struct {
	Peer *inboxdomain.PeerSource
	// Owner admits the plan, and owns the branch it writes (place checked
	// it): a queued message is Owner's, and on a new tree its only
	// statement of the tree's owner.
	Owner       kernel.OwnerID
	Run         *domain.Record
	WorkItemID  string
	Branch      kernel.BranchID
	Tree        kernel.TreeID
	RootBranch  kernel.BranchID
	Key         domain.AdmitKey
	RequestHash []byte
	SentHash    []byte
	Target      domain.AdmitTarget
	Message     *msg.Message
	// ClientID is the client's id of Message, empty when it gave none.
	ClientID string
	// Channel selection for a continue is applied only if the run is admitted.
	SwitchChannel bool
	Channel       string
	// Config is the config the request resolved; a queued Message stores
	// it, so the wake run that delivers it starts with it.
	Config      domain.ConfigSnapshot
	QueueIfBusy bool
	// Mode is the inbox mode of a queued Message; empty defaults to NextCall.
	Mode inboxdomain.Mode
	// PureImage marks an isolated single-turn pure-image run or queued turn.
	PureImage bool
	// Isolated marks a turn that must run alone under its own resolved config
	// (pure-image turns and >64M-pixel turns relying on cloud_pull exemption).
	Isolated bool
	// WakeHead, WakeSeq, and WakeConfig carry the expected head item and turn
	// config planned by WakeOnFacts so admission verifies them inside the Tx.
	WakeHead   inboxdomain.ItemID
	WakeSeq    inboxdomain.Seq
	WakeConfig []byte
	// ToolCall is the parent's call a delegated Run answers; the parent's
	// park admits it in a Tx fenced by the parent attempt's lease.
	ToolCall domain.ToolCallID
	// Stop is the root execution a stop by the client's key names; an
	// EarlyStop on it refuses the whole plan with domain.ErrRunCancelled.
	// Zero for a server-keyed admission.
	Stop StopRef
	// Mount is the mount change the request carries onto the run's
	// branch, checked before the Tx; nil keeps the mount.
	Mount *envapp.SendMount
	// InitialEnv is the validated multi-mount and focus specification applied
	// atomically when opening a brand-new conversation tree; nil otherwise.
	InitialEnv *envapp.InitialBranchEnv
	// Boundary is the explicit trust boundary to initialize on a new tree or
	// propagate into a delegated child branch. Zero inherits the parent branch's
	// boundary (or defaults to personal for a new tree).
	Boundary envdomain.Boundary
	// RequireIsolated rejects admission when the resolved branch is not isolated
	// (e.g. selecting an isolated preset on an existing personal conversation).
	RequireIsolated bool
	// Delegate is a delegated run's sub-agent: its title, origin and the
	// hidden note it starts with. Nil for any other run.
	Delegate *SubagentPlan
	// First claims the run's first attempt for this process in the Tx;
	// nil leaves it to the claim loops (a delegated run).
	First FirstAttempt
}

// SubagentPlan is what a sub-agent's admission writes beyond its run: a
// new sub-agent's title, who started it (the call's model id and the
// parent's agent) for the list, the hidden context naming the parent's
// branch (Fork: a fork of it), and whether it starts in the background.
// A follow-up (Context false) only writes its prompt.
type SubagentPlan struct {
	Title        string
	Call         string
	Agent        string
	Context      bool
	ParentTree   kernel.TreeID
	ParentBranch kernel.BranchID
	Fork         bool
	Background   bool
}

// StopRef is owner's root execution of a client-keyed admission.
type StopRef struct {
	Owner kernel.OwnerID
	Exec  kernel.ExecID
}

// AdmitCommitted reports a plan that only queued its message: Item is the
// receipt, Replayed when an earlier request under the same key queued it.
// A request under the key of a queued receipt with another request hash
// returns domain.ErrIdempotencyConflict; one under the key of an admitted
// run returns ErrAdmitKeyTaken, so the caller replays that run.
type AdmitCommitted struct {
	Queued   bool
	Replayed bool
	Item     string
	// StartedAt is the DB-stamped creation time of a newly admitted run's
	// root execution, zero when queued or replayed.
	StartedAt time.Time
	// Tree and Branch are those of a replayed receipt's item, set when
	// they differ from the plan's (a new tree minted again on a retry).
	Tree   kernel.TreeID
	Branch kernel.BranchID
}

// ReleasePlan is what send-now commits in one Tx: Message, when set, is
// queued on Branch under Key; Run is the branch's active run it takes
// over.
type ReleasePlan struct {
	Run         domain.Record
	Branch      kernel.BranchID
	Message     *msg.Message
	Key         domain.AdmitKey
	RequestHash []byte
	SentHash    []byte
}

// RunEndPlan ends Run with Outcome under Lease. FinishReason is the
// provider's finish reason of a round cut short that failed it.
type RunEndPlan struct {
	Run          domain.Record
	Lease        kernel.LeaseRef
	Outcome      execdomain.Outcome
	FinishReason string
	// Stop is how a failed run stopped on its channels: its failure entry
	// and its list entry keep it (old conversation_runs.stop).
	Stop *wire.RunStop
	// StoppedBy is the reason the attempt's ctx was stopped with, "" when
	// no stop reached it. The root's stop record, when there is one, says
	// why instead; this is what a stopped end knows when that record was
	// never written: its Tx was redone or failed after it had already
	// stopped the attempt here.
	StoppedBy execdomain.CancelReason
}

// RootStops is execution's stop path as an attempt sees it (D-r4-2,
// D-r4-16); execution's Service has it. Watch derives the attempt ctx, run
// for owner, cancelled with execdomain.ErrStopped's cause once exec is stopping.
type RootStops interface {
	Watch(ctx context.Context, exec kernel.ExecID, owner kernel.OwnerID) (context.Context, func())
}

// DelegationCall is a deferred delegation tool call with its call ID.
type DelegationCall struct {
	ToolCall domain.ToolCallID
	Deferred tool.Deferred
}
