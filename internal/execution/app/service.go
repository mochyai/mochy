package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// Deps are the ports and settings of a Service. Holds is the process
// identity's Hold of the exec keys it takes; ReadBatch bounds a Follow
// range read (default 256). Tail waits are unbounded: a lost wake comes
// back as a Resync (D-r2-8).
type Deps struct {
	Tx      Transactor
	Bind    Binder
	Leases  Leases
	Holds   Holds
	Batcher StreamBatcher
	Tail    Tail
	Hints   Hints
	Work    Work
	Clock   kernel.Clock
	// Runs serves the committed run reads (RunOf, ActiveRun, ...).
	Runs RunReader
	// HiddenRunKinds optionally lists persisted execution_runs.kind values that
	// mark legacy rows as hidden when ConfigBody lacks a "hidden" field.
	HiddenRunKinds []string

	ReadBatch int
}

// Service implements the execution use cases. One per process: its LiveHub
// is the in-process view of streams this process writes, its registry the
// attempts this process holds open, its StopWatch the attempts a stop
// reaches.
type Service struct {
	d           Deps
	hub         *LiveHub
	reg         registry
	holds       execHolds
	stops       *StopWatch
	hiddenKinds []string
}

// ErrInvalidDeps: a required port or setting is missing.
var ErrInvalidDeps = errors.New("execution: invalid deps")

// New validates d and builds a Service.
func New(d Deps) (*Service, error) {
	if d.Tx == nil || d.Bind == nil || d.Leases == nil || d.Batcher == nil || d.Tail == nil ||
		d.Hints == nil || d.Work == nil || d.Clock == nil || d.Holds == nil {
		return nil, ErrInvalidDeps
	}
	if d.ReadBatch <= 0 {
		d.ReadBatch = 256
	}
	var hiddenKinds []string
	for _, k := range d.HiddenRunKinds {
		if k != "" && !slices.Contains(hiddenKinds, k) {
			hiddenKinds = append(hiddenKinds, k)
		}
	}
	s := &Service{d: d, hub: NewLiveHub(0), holds: execHolds{h: d.Holds}, hiddenKinds: hiddenKinds}
	s.stops = newStopWatch(s)
	return s, nil
}

// StopWatch is the process's StopWatch; host Starts it before work runs.
func (s *Service) StopWatch() *StopWatch { return s.stops }

// maxTries bounds a rerun: the first try and three retries of a lost CAS.
const maxTries = 4

// do runs fn in one Tx with the Unit bound to it and retries a lost CAS
// (ErrConflict, ErrSeqConflict) or a cut refused by another Tx's
// (ErrCutOutstanding) up to three times; engine failures are InTx's redo
// rule alone (D-r2-6).
func (s *Service) do(ctx context.Context, fn func(u Unit) error) error {
	return s.rerun(ctx, func() error {
		return s.d.Tx.InTx(ctx, func(_ context.Context, tx store.Tx) error { return fn(s.d.Bind(tx)) })
	}, ErrConflict, store.ErrSeqConflict, ErrCutOutstanding)
}

// CutTx runs tx, one Tx of the caller's that cuts the stream of lease's
// attempt, and is what such a caller adds to it. A cut never waits for a
// flush in flight or for another Tx's cut, so it can lose the stream CAS to
// this process's own flush, or be refused by a cut still open
// (ErrCutOutstanding): tx then reruns once that flush has settled or that
// Tx has ended, up to three times. After tx failed for good, the chunks its
// tries held are settled (Unhold). The cuts themselves settle with each
// try's Tx.
func (s *Service) CutTx(ctx context.Context, lease kernel.LeaseRef, tx func() error) error {
	err := s.rerun(ctx, tx, store.ErrSeqConflict, ErrCutOutstanding)
	if err != nil {
		s.Unhold(ctx, lease)
	}
	return err
}

// rerun runs tx again, up to maxTries in all, while it fails with one of
// lost; a lost stream CAS or a refused cut reruns once this process's
// flushes in flight have settled and its open cuts have ended.
func (s *Service) rerun(ctx context.Context, tx func() error, lost ...error) error {
	var err error
	for range maxTries {
		err = tx()
		if !slices.ContainsFunc(lost, func(l error) bool { return errors.Is(err, l) }) || ctx.Err() != nil {
			return err
		}
		if errors.Is(err, store.ErrSeqConflict) || errors.Is(err, ErrCutOutstanding) {
			if s.d.Batcher.Settled(ctx) != nil {
				return err
			}
		}
	}
	return err
}

// Hub is the process's LiveHub.
func (s *Service) Hub() *LiveHub { return s.hub }

// Settlement is the result slot of an execution. Ended is nil until it
// ends. Handle is the opaque background continuation set by SetDelivery.
type Settlement struct {
	Ended     *domain.ExecutionEnded
	Result    domain.ResultRef
	Delivery  domain.Delivery
	Delivered bool
	Handle    []byte
}

// StatusView is what GetStatus shows a caller.
type StatusView struct {
	ID       kernel.ExecID
	Kind     domain.Kind
	Parent   kernel.ExecID
	Root     kernel.ExecID
	Branch   kernel.BranchID
	RootRun  kernel.RunID
	Delivery domain.Delivery
	State    domain.State
	Outcome  domain.Outcome
	EndedAt  time.Time
}

func statusOf(e *domain.Execution) StatusView {
	p := e.Placement()
	return StatusView{
		ID: e.ID(), Kind: e.Kind(), Parent: e.Parent(), Root: e.Root(),
		Branch: p.Branch, RootRun: p.RootRun, Delivery: e.Delivery(),
		State: e.State(), Outcome: e.Outcome(), EndedAt: e.EndedAt(),
	}
}

// isHiddenConfig reports whether a run's opaque JSON config marks it hidden.
func isHiddenConfig(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	var c struct {
		Hidden bool `json:"hidden"`
	}
	return json.Unmarshal(body, &c) == nil && c.Hidden
}

func (s *Service) isHiddenRun(kind string, body []byte) bool {
	return isHiddenConfig(body) || (kind != "" && slices.Contains(s.hiddenKinds, kind))
}

func (s *Service) isHiddenRoot(ctx context.Context, u Unit, root kernel.ExecID) (bool, error) {
	if u.Runs() == nil || root == "" {
		return false, nil
	}
	r, err := u.Runs().Get(ctx, root)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if r == nil {
		return false, nil
	}
	return s.isHiddenRun(r.Kind, r.ConfigBody), nil
}

// getVisible reads id and hides it unless owner may see it and its root run is
// not hidden. Deleted visible branches keep their historical executions readable.
func (s *Service) getVisible(ctx context.Context, u Unit, owner kernel.OwnerID, id kernel.ExecID) (*domain.Execution, Version, error) {
	e, v, err := u.Executions().Get(ctx, id)
	if err != nil {
		return nil, 0, err
	}
	if !domain.CanAccess(e, owner) {
		return nil, 0, ErrNotFound
	}
	hidden, err := s.isHiddenRoot(ctx, u, e.Root())
	if err != nil {
		return nil, 0, err
	}
	if hidden {
		return nil, 0, ErrNotFound
	}
	return e, v, nil
}

// parentOf reads e's parent, nil for a root.
func parentOf(ctx context.Context, u Unit, e *domain.Execution) (*domain.Execution, Version, error) {
	if e.Parent() == "" {
		return nil, 0, nil
	}
	return u.Executions().Get(ctx, e.Parent())
}

// Unit is execution's repositories bound to tx, for the writes another
// context composes into its own Tx through the In use cases.
func (s *Service) Unit(tx store.Tx) Unit { return s.d.Bind(tx) }

// CanReadSnapshot reports whether s can read executions directly from a
// store.Snapshot via ByIDsAt without opening a write transaction.
func (s *Service) CanReadSnapshot() bool {
	if s == nil {
		return false
	}
	_, ok := s.d.Tail.(interface {
		ByIDsAt(context.Context, store.Snapshot, []kernel.ExecID) ([]*domain.Execution, error)
	})
	return ok
}

// ByIDsAt reads those of ids that exist inside a caller's read-only snapshot.
func (s *Service) ByIDsAt(ctx context.Context, sn store.Snapshot, ids []kernel.ExecID) ([]*domain.Execution, error) {
	r, ok := s.d.Tail.(interface {
		ByIDsAt(context.Context, store.Snapshot, []kernel.ExecID) ([]*domain.Execution, error)
	})
	if !ok {
		return nil, ErrInvalidDeps
	}
	return r.ByIDsAt(ctx, sn, ids)
}

// Settled returns once every stream flush in flight at the call has
// settled, or with ctx's error.
func (s *Service) Settled(ctx context.Context) error { return s.d.Batcher.Settled(ctx) }
