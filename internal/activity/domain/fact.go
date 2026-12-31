package domain

import (
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// Fact is the closed union of upstream facts activity folds. Each
// producer's writer Tx translates its published types into these; each
// member carries only what the fold needs, and a member's value activity
// neither stores nor gives methods is the producer's type.
type Fact interface{ fact() }

// Origin is why a branch exists.
type Origin string

const (
	OriginUser       Origin = "user"
	OriginDelegation Origin = "delegation"
	OriginImport     Origin = "import"
	OriginHidden     Origin = "hidden"
)

// QuestionID names one inbox question; InputID one pending user_message
// inbox item.
type (
	QuestionID string
	InputID    string
)

// Spawn is where a delegated branch came from; the list marks the entry
// with it and titles it after Task (old BranchOrigin).
type Spawn struct {
	ParentTree   kernel.TreeID
	ParentBranch kernel.BranchID
	RootTree     kernel.TreeID
	Depth        int
	ToolCall     string
	AgentID      string
	AgentName    string
	Task         string
}

// BranchForked is also emitted for a tree's root branch, with no Parent and
// a zero ForkAt. ForkAt is the node it grows from, AtNo that node's message
// number, Run the run that opened it, if any.
type BranchForked struct {
	Branch kernel.BranchID
	Owner  kernel.OwnerID
	Tree   kernel.TreeID
	Parent kernel.BranchID
	ForkAt wire.NodeRef
	AtNo   int64
	Run    kernel.RunID
	Origin Origin
	Spawn  *Spawn
	At     time.Time
}

// MessageCommitted is one append batch; Head is the branch seq of its last
// node.
type MessageCommitted struct {
	Branch kernel.BranchID
	Head   kernel.Seq
	Nodes  []wire.CommittedNode
	At     time.Time
}

type TitleSet struct {
	Branch kernel.BranchID
	Title  string
	Source wire.TitleSource
}

type PinSet struct {
	Branch kernel.BranchID
	Pinned bool
}

type BranchDeleted struct{ Branch kernel.BranchID }

// TreeDeleted removes every Entry of the tree; it routes to no single branch.
type TreeDeleted struct {
	Tree  kernel.TreeID
	Owner kernel.OwnerID
}

// RunStarted: ClientRun is the run id the client shows (the AG-UI runId).
type RunStarted struct {
	Branch    kernel.BranchID
	Run       kernel.RunID
	ClientRun string
	At        time.Time
}

// RunEnded is a run's end; Stop is how a failed run stopped on its
// channels, which its record keeps. FinalNo, when set, is the run's last
// message as another system recorded it; else it is the branch's last
// own visible message when the run ends (Entry.VisibleNo).
type RunEnded struct {
	Branch  kernel.BranchID
	Run     kernel.RunID
	Outcome RunOutcome
	Stop    *wire.RunStop
	FinalNo int64
}

// QuestionAsked routes to RootBranch: a question asked deep in a delegation
// shows on the user's root card (D-act-7).
type QuestionAsked struct {
	Question   QuestionID
	RootRun    kernel.RunID
	RootBranch kernel.BranchID
}

// QuestionSettled is emitted for every terminal state of a question.
type QuestionSettled struct {
	Question   QuestionID
	RootBranch kernel.BranchID
}

// InboxPending is a pending user_message inbox item on a branch; it keeps
// the branch listed (code:conversation#12 b). InboxSettled ends it.
type InboxPending struct {
	Branch kernel.BranchID
	Item   InputID
}

// InboxSettled ends a pending item. Run is the run that claimed it, ""
// when the item was withdrawn.
type InboxSettled struct {
	Branch kernel.BranchID
	Item   InputID
	Run    kernel.RunID
}

// TaskChanged is a change of the branch's tree's task view (a call went
// to the background or a background task ended): it changes no Entry but
// moves the tree's version, which clients reread the task list on.
type TaskChanged struct{ Branch kernel.BranchID }

func (BranchForked) fact()     {}
func (TaskChanged) fact()      {}
func (MessageCommitted) fact() {}
func (TitleSet) fact()         {}
func (PinSet) fact()           {}
func (BranchDeleted) fact()    {}
func (TreeDeleted) fact()      {}
func (RunStarted) fact()       {}
func (RunEnded) fact()         {}
func (QuestionAsked) fact()    {}
func (QuestionSettled) fact()  {}
func (InboxPending) fact()     {}
func (InboxSettled) fact()     {}

// RouteFact is the branch whose Entry a fact folds into. TreeDeleted
// returns "": it folds into every Entry of the tree.
func RouteFact(f Fact) kernel.BranchID {
	switch f := f.(type) {
	case BranchForked:
		return f.Branch
	case MessageCommitted:
		return f.Branch
	case TitleSet:
		return f.Branch
	case PinSet:
		return f.Branch
	case BranchDeleted:
		return f.Branch
	case RunStarted:
		return f.Branch
	case RunEnded:
		return f.Branch
	case QuestionAsked:
		return f.RootBranch
	case QuestionSettled:
		return f.RootBranch
	case InboxPending:
		return f.Branch
	case InboxSettled:
		return f.Branch
	case TaskChanged:
		return f.Branch
	}
	return ""
}

// PrefChanged is a forwarded account-pref-changed Hint; it is never
// stored. Topic "*" asks the client to re-read every preference; Paths
// narrows the topic when non-empty.
type PrefChanged struct {
	Owner kernel.OwnerID
	Topic string
	Paths []string
}
