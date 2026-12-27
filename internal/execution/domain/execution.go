package domain

import (
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// Execution is the durable identity of a run (a delegated one has a
// parent), tool call, command or question. It is guarded by a version CAS in the data layer.
type Execution struct {
	s Snapshot
}

// Snapshot is the persisted form of an Execution. Root is the ID itself for
// a root execution. CancelReason is set from CancelRequested on; Outcome,
// Result and EndedAt from Ended on; Route only once Delivered.
type Snapshot struct {
	ID           kernel.ExecID
	Kind         Kind
	Parent       kernel.ExecID
	Root         kernel.ExecID
	Placement    Placement
	FenceKey     string
	Work         workdomain.ItemID
	Delivery     Delivery
	State        State
	CancelReason CancelReason
	Outcome      Outcome
	Result       ResultRef
	EndedAt      time.Time
	Route        Route
	// StartedAt is when the row was created, by the DB clock.
	StartedAt time.Time
	// Label names what a tool execution runs, written once at start.
	Label Label
	// CancelRequestedAt is when RequestCancel recorded the stop; zero for
	// an execution created stopping.
	CancelRequestedAt time.Time
	// Read is how far the model has read a command's output.
	Read Read
}

// Read is the model's read of a command a tool execution runs: Offset is
// where the next read starts, Exit that a read returned the command's
// exit, Reader the execution of a read that started and has not committed.
type Read struct {
	Offset int64
	Exit   bool
	Reader kernel.ExecID
}

// Label is what a tool execution runs: the tool and the model's call id
// the task view shows. Other kinds have none.
type Label struct {
	Tool string
	Call string
}

// Restore rebuilds an Execution from its persisted snapshot.
func Restore(s Snapshot) (*Execution, error) {
	ended := s.State == StateEnded || s.State == StateDelivered
	switch {
	case s.ID == "" || s.Root == "" || s.FenceKey == "" || s.Placement.Owner == "":
		return nil, fmt.Errorf("%w: missing identity", ErrInvalidExecution)
	case !s.Kind.valid() || !s.Delivery.valid():
		return nil, fmt.Errorf("%w: kind %q delivery %q", ErrInvalidExecution, s.Kind, s.Delivery)
	case s.State != StateLive && s.State != StateStopping && !ended:
		return nil, fmt.Errorf("%w: state %q", ErrInvalidExecution, s.State)
	case (s.Parent == "") != (s.Root == s.ID):
		return nil, fmt.Errorf("%w: root must be the id exactly when there is no parent", ErrInvalidExecution)
	case s.Work == "" && s.FenceKey != kernel.ExecFenceKey(s.ID):
		return nil, fmt.Errorf("%w: %q", ErrFenceKeyInvalid, s.FenceKey)
	case s.Delivery == Background && s.Work == "":
		return nil, ErrWorkItemRequired
	case ended && s.Outcome.Validate() != nil:
		return nil, fmt.Errorf("%w: ended without outcome", ErrInvalidExecution)
	case s.Kind == KindQuestion && (s.Parent == "" || s.Delivery != Foreground || s.Work != ""):
		return nil, fmt.Errorf("%w: question shape", ErrInvalidExecution)
	case (s.State == StateDelivered) != (s.Route != ""):
		return nil, fmt.Errorf("%w: route set iff delivered", ErrInvalidExecution)
	}
	s.Result.Inline = append([]byte(nil), s.Result.Inline...)
	return &Execution{s: s}, nil
}

// Snapshot returns the persisted form; the caller owns the copy.
func (e *Execution) Snapshot() Snapshot {
	s := e.s
	s.Result.Inline = append([]byte(nil), s.Result.Inline...)
	return s
}

func (e *Execution) ID() kernel.ExecID          { return e.s.ID }
func (e *Execution) Kind() Kind                 { return e.s.Kind }
func (e *Execution) Parent() kernel.ExecID      { return e.s.Parent }
func (e *Execution) Root() kernel.ExecID        { return e.s.Root }
func (e *Execution) Placement() Placement       { return e.s.Placement }
func (e *Execution) FenceKey() string           { return e.s.FenceKey }
func (e *Execution) Work() workdomain.ItemID    { return e.s.Work }
func (e *Execution) Delivery() Delivery         { return e.s.Delivery }
func (e *Execution) State() State               { return e.s.State }
func (e *Execution) CancelReason() CancelReason { return e.s.CancelReason }
func (e *Execution) Outcome() Outcome           { return e.s.Outcome }
func (e *Execution) EndedAt() time.Time         { return e.s.EndedAt }
func (e *Execution) StartedAt() time.Time       { return e.s.StartedAt }

// SetStartedAt stamps the DB-assigned creation time returned when the row is inserted.
func (e *Execution) SetStartedAt(at time.Time) { e.s.StartedAt = at.UTC() }
func (e *Execution) Route() Route              { return e.s.Route }
func (e *Execution) Label() Label              { return e.s.Label }
func (e *Execution) Read() Read                { return e.s.Read }
func (e *Execution) CancelRequestedAt() time.Time {
	return e.s.CancelRequestedAt
}
func (e *Execution) Result() ResultRef { return e.Snapshot().Result }
func (e *Execution) Driver() Driver    { return Driver{Work: e.s.Work, FenceKey: e.s.FenceKey} }

// IsEnded reports Ended or Delivered.
func (e *Execution) IsEnded() bool {
	return e.s.State == StateEnded || e.s.State == StateDelivered
}

// Streamed reports whether e has a stream and a fence holder; a question
// has neither.
func (e *Execution) Streamed() bool { return e.s.Kind != KindQuestion }

// UsesExecKey reports whether the stream is fenced by the execution's own
// exec key, the only key execution releases and forgets itself.
func (e *Execution) UsesExecKey() bool { return e.s.FenceKey == kernel.ExecFenceKey(e.s.ID) }

// Edge projects the lineage edge of e.
func (e *Execution) Edge() EdgeRow {
	return EdgeRow{
		Root: e.s.Root, Parent: e.s.Parent, Child: e.s.ID,
		Owner: e.s.Placement.Owner, Branch: e.s.Placement.Branch, RootRun: e.s.Placement.RootRun,
		Delivery: e.s.Delivery, State: e.s.State, HasWork: e.s.Work != "",
	}
}
