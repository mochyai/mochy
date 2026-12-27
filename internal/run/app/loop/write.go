package loop

import (
	"encoding/json"
	"github.com/mochyai/mochy/internal/runevent"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/tool"
)

// Write is the fence, position and run of one write. Expected is the
// branch head the write appends after; StreamUpTo is the stream cursor the
// written facts were shown up to, which the Tx flushes first. Model is the
// run's model, which a delivered input records as the old delivery did.
// Exec is the run's root execution, RootRun and RootBranch its lineage and
// AdmitKey the key the run was admitted under: the attempt pushes them down
// from its spec so no write reads the run back.
type Write struct {
	Ref         domain.AttemptRef
	Owner       kernel.OwnerID
	Tree        kernel.TreeID
	Branch      kernel.BranchID
	Exec        kernel.ExecID
	RootRun     kernel.RunID
	RootBranch  kernel.BranchID
	AdmitKey    string
	Expected    kernel.Seq
	StreamUpTo  kernel.Cursor
	Model       string
	EpochAnchor *EpochBoundaryAnchor
}

// EpochBoundaryAnchor instructs CommitBoundary to run AnchorEpochTx inside
// CutTx right before appending a ContextEpoch entry carrying memory fragments.
type EpochBoundaryAnchor struct {
	Contributors       []EpochContributor
	ExpectedResetEpoch int64
}

// Claimed is what ClaimInputs or CommitBoundary appended: the sanitized
// committed entries (input nodes made from claimed items followed by
// contributed/extra entries), each paired with the ref it was committed at.
type Claimed struct {
	Head           kernel.Seq
	Entries        []wire.PathEntry
	MemoryStripped bool
}

// RoundWrite is one RoundCommitted: the facts and the assistant node
// trimmed to them. Salvage commits also carry optional PreNodes (Remnant),
// atomic HeldEvents, a FallbackIncomplete node + FallbackEvents for concurrent
// stops under the root lock, and a NextRoute written in the same Tx.
type RoundWrite struct {
	Round              int
	Facts              domain.RoundFacts
	Node               wire.Node
	PreNodes           []wire.Node
	HeldEvents         [][]byte
	FallbackIncomplete *wire.Node
	FallbackEvents     [][]byte
	NextRoute          *modeldomain.RouteState
}

// CommitResult is returned by CommitRound. Fallback is true when a concurrent
// stop caused CommitRound to persist FallbackIncomplete instead of Node.
// Refs and Nos are where the nodes it wrote were committed, in order: PreNodes
// then Node, or FallbackIncomplete alone.
type CommitResult struct {
	Head     kernel.Seq
	Fallback bool
	Refs     []wire.NodeRef
	Nos      []int64
}

// Recorded is returned by RecordResults: the head after it and the ref,
// message number, and committed node of each result, in order.
type Recorded struct {
	Head  kernel.Seq
	Refs  []wire.NodeRef
	Nos   []int64
	Nodes []wire.Node
}

// NoticeWithdraw names a pending same-branch TaskNotice to withdraw in the
// same Tx as a tool result commit. If the notice is no longer pending (e.g.
// already claimed or withdrawn), Fallback replaces the committed and streamed
// result node so the notice is never delivered twice.
type NoticeWithdraw struct {
	Item     string
	Fallback *wire.Node
}

// ExecStart is an ordinary call whose execution the attempt takes.
type ExecStart struct {
	Key  domain.CallKey
	Exec kernel.ExecID
	Name string
	// Call is the model's id of the call, which the task view shows.
	Call string
}

// Effect is what RecordResults does besides appending the result node.
type Effect int

const (
	// EffectNone appends the node only.
	EffectNone Effect = iota
	// EffectEnd ends the execution and releases its lease.
	EffectEnd
	// EffectBackground enqueues the tools.await continuation, sets the
	// delivery, then releases the lease; the node is the yielded receipt.
	EffectBackground
	// EffectAsk records the question in the inbox and starts its question
	// execution; no node is appended.
	EffectAsk
	// EffectSettleCancelled concludes an asked question as abandoned by the
	// user's stop; the node closes its call and claims its result.
	EffectSettleCancelled
)

// ResultWrite is one ToolResultRecorded. Node is nil for EffectAsk.
// ExecLease is the lease AdoptExecs returned, for EffectEnd and
// EffectBackground. An EffectAsk carries the question's Deferred, or for a
// mount approval the Approval subject instead. Cancelled marks the close a
// stop writes for a call it cut; it is the only result a stopped run
// accepts, and its execution ends cancelled. End, for EffectEnd, is how
// the call's execution ends otherwise; zero is completed, or failed for an
// error node.
//
// WireID is the model's id of the call. Status is an ask_user_question
// value shown first (a settled or closed question), then Events, the
// tool's own events, then the result, and right after it Metadata, the
// result's tool_result_metadata event, if it has one.
// Delivers is the question execution whose result the node settles: its
// delivery to the parent is claimed in the same Tx, once.
type ResultWrite struct {
	Key       domain.CallKey
	Exec      kernel.ExecID
	WireID    string
	ExecLease kernel.LeaseRef
	Effect    Effect
	Node      *wire.Node
	Deferred  *tool.Deferred
	Approval  string
	Cancelled bool
	End       execdomain.Outcome
	Status    json.RawMessage
	Events    []runevent.Event
	Metadata  *runevent.Event
	Delivers  kernel.ExecID
	// Read is how far the call read a command's output, committed with
	// its result.
	Read *tool.ProcessRead
	// WithdrawNotice, when set, names a pending same-branch TaskNotice
	// whose output this result already returned, withdrawn in the same Tx;
	// if it was already taken, WithdrawNotice.Fallback replaces Node.
	WithdrawNotice *NoticeWithdraw
}
