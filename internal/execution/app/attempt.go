package app

import (
	"context"
	"errors"
	"sync"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// Attempt is this process's write handle on one gen of a stream. It
// numbers chunks against its in-memory head, so one attempt is the single
// numbering source of its stream. Done is closed when the attempt can no
// longer write: its lease was lost, it ended, or it handed over.
type Attempt struct {
	s     *Service
	exec  kernel.ExecID
	fence string
	lease kernel.LeaseRef

	// CancelRequested is the cancel flag the attempt opened with.
	CancelRequested bool

	mu       sync.Mutex
	head     domain.StreamHead
	err      error // sticky: why the attempt stopped
	done     chan struct{}
	children map[kernel.ExecID]*Attempt
	// unhold ends the Hold of the exec key this attempt keeps, if any.
	unhold func()
	// held are chunks numbered past the batcher's queue that neither the
	// batcher nor the LiveHub has: from an EmitHeld until the cut that
	// writes them commits, with every chunk numbered after them.
	held []domain.Chunk
	// holds are the seqs in held that EmitHeld wrote, and heldBase the
	// head before held[0], so Unhold can drop the frames of a rolled-back
	// commit and renumber the rest.
	holds    []int64
	heldBase domain.StreamHead
	// heldTx is the Tx whose EmitHeldIn staged the current held frames, so a
	// rerun in a fresh Tx drops the rolled-back try's holds before numbering
	// its own. heldIn is the Tx whose cut last wrote held, up to seq heldTo,
	// so a second cut in that Tx does not write them again.
	heldTx store.Tx
	heldIn store.Tx
	heldTo int64
	// closingTx is the Tx currently ending this attempt; while its Done channel
	// is open, concurrent writes return ErrAttemptClosed so head cannot advance
	// between cutAttempt and closeIn. Automatically clears once closingTx ends.
	closingTx store.Tx
	// pending is the latest write the batcher has not answered, watching
	// whether watch runs for it (enqueue).
	pending  pendingWrite
	watching bool
}

// ErrAttemptClosed: the attempt ended or handed its stream over.
var ErrAttemptClosed = errors.New("execution: attempt closed")

func (a *Attempt) Exec() kernel.ExecID    { return a.exec }
func (a *Attempt) Lease() kernel.LeaseRef { return a.lease }
func (a *Attempt) Done() <-chan struct{}  { return a.done }

// Head is the attempt's in-memory stream head.
func (a *Attempt) Head() domain.StreamHead {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.head
}

// Err is why the attempt stopped, nil while it can write.
func (a *Attempt) Err() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.err
}

// stop closes the attempt and its live children with err and drops it from
// the registry, once. It leaves the registry before Done closes, so whoever
// sees Done no longer finds it by Live.
func (a *Attempt) stop(err error) {
	a.mu.Lock()
	if a.err != nil {
		a.mu.Unlock()
		return
	}
	a.err = err
	a.s.reg.remove(a)
	close(a.done)
	kids := make([]*Attempt, 0, len(a.children))
	for _, c := range a.children {
		kids = append(kids, c)
	}
	a.mu.Unlock()
	for _, c := range kids {
		c.stop(err)
	}
	a.s.hub.Drop(a.exec)
	if a.unhold != nil {
		a.unhold()
	}
}

// OpenAttempt runs OpenAttemptIn in its own Tx.
func (s *Service) OpenAttempt(ctx context.Context, exec kernel.ExecID, lease kernel.LeaseRef, round int, canceled bool, parent *Attempt) (a *Attempt, err error) {
	err = s.do(ctx, func(u Unit) error {
		a, err = s.OpenAttemptIn(ctx, u, exec, lease, round, canceled, parent, "")
		return err
	})
	return a, err
}

// OpenAttemptIn is the only way to open a gen, for takeover and
// continuation alike. round 0 continues after the head; round > 0 is the
// caller's CommittedRounds+1. It writes the GenStart before any live
// delivery, and only after commit registers the gen with the batcher, so a
// write in an uncommitted gen fails with ErrNoGenStart. parent, when set,
// adopts the new attempt: it stops with its parent and its appends need the
// parent's lease. An attempt under an exec key this process took keeps its
// Hold until it stops.
// kept, when set, is the node holding the output this gen replaced: readers
// are told it is kept instead of reset.
// The commit also registers the attempt, so Live finds it.
func (s *Service) OpenAttemptIn(ctx context.Context, u Unit, exec kernel.ExecID, lease kernel.LeaseRef, round int, canceled bool, parent *Attempt, kept kernel.NodeID) (*Attempt, error) {
	e, _, err := u.Executions().Get(ctx, exec)
	if err != nil {
		return nil, err
	}
	h, err := u.Stream().Head(ctx, exec)
	if err != nil {
		return nil, err
	}
	g, err := domain.BeginAttempt(e, h, lease, round)
	if err != nil {
		return nil, err
	}
	g.Kept = kept
	cs := []domain.Chunk{g}
	if err := u.Stream().Append(ctx, exec, h.Tail, lease, cs); err != nil {
		return nil, err
	}
	a := &Attempt{
		s: s, exec: exec, fence: e.FenceKey(), lease: lease,
		CancelRequested: canceled || e.State() == domain.StateStopping,
		head:            h.Advance(cs), done: make(chan struct{}),
		children: map[kernel.ExecID]*Attempt{},
	}
	if e.UsesExecKey() {
		a.unhold = s.holds.keep(u.Tx(), lease)
	}
	u.OnCommit(func() {
		s.reg.add(a)
		s.hub.Publish(exec, cs)
		s.hub.Durable(exec, g.Seq)
		s.d.Batcher.Opened(exec, lease, e.Kind())
		if parent != nil {
			s.d.Batcher.Adopt(parent.exec, exec, lease)
			parent.adopt(a)
		}
	})
	return a, nil
}

// Child is exec's attempt adopted under a, while it can still write.
func (a *Attempt) Child(exec kernel.ExecID) (*Attempt, bool) {
	a.mu.Lock()
	c, ok := a.children[exec]
	a.mu.Unlock()
	if !ok || c.Err() != nil {
		return nil, false
	}
	return c, true
}

func (a *Attempt) adopt(c *Attempt) {
	a.mu.Lock()
	stopped := a.err
	if stopped == nil {
		a.children[c.exec] = c
	}
	a.mu.Unlock()
	if stopped != nil {
		c.stop(stopped)
	}
}
