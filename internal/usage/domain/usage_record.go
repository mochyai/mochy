package domain

import (
	"fmt"
	"time"
)

// UsageRecord is the aggregate of one RequestID. Attribution is fixed at
// Begin; Usage and Outcome are fixed once terminal, except that a late
// Finish upgrades an Interrupted record and sets Late.
type UsageRecord struct {
	id        RequestID
	attr      Attribution
	startedAt time.Time
	status    Status
	usage     TokenUsage
	late      bool
	endedAt   time.Time
}

// Snapshot is the persisted form of a UsageRecord. EndedAt is zero while
// Open. CostMicro is the micro-credit charge computed from Attribution.Price
// and Usage when Usage.Known is true, or the sum across folded physical
// attempts in a request listing.
type Snapshot struct {
	ID          RequestID
	Attribution Attribution
	StartedAt   time.Time
	Status      Status
	Usage       TokenUsage
	CostMicro   int64
	Late        bool
	EndedAt     time.Time
}

// Begin opens the record of request id, started at at.
func Begin(id RequestID, a Attribution, at time.Time) (*UsageRecord, Change, error) {
	if err := validateID(id); err != nil {
		return nil, Change{}, err
	}
	if err := a.Validate(); err != nil {
		return nil, Change{}, err
	}
	a.Price = a.Price.Clone()
	r := &UsageRecord{id: id, attr: a, startedAt: at.UTC(), status: StatusOpen}
	return r, r.change(UsageBegun, State{}), nil
}

// Restore rebuilds a record from its snapshot, rejecting shapes no command
// produces.
func Restore(s Snapshot) (*UsageRecord, error) {
	if err := validateID(s.ID); err != nil {
		return nil, err
	}
	if err := s.Attribution.Validate(); err != nil {
		return nil, err
	}
	if err := s.Usage.Validate(); err != nil {
		return nil, err
	}
	switch {
	case s.Status == StatusOpen || s.Status == StatusInterrupted:
		if s.Usage != (TokenUsage{}) || s.Late {
			return nil, fmt.Errorf("%w: %s record with usage or late", ErrInvalidUsage, s.Status)
		}
	case s.Status.Terminal():
	default:
		return nil, fmt.Errorf("%w: status %q", ErrInvalidUsage, s.Status)
	}
	attr := s.Attribution
	attr.Price = attr.Price.Clone()
	return &UsageRecord{id: s.ID, attr: attr, startedAt: s.StartedAt.UTC(),
		status: s.Status, usage: s.Usage, late: s.Late, endedAt: s.EndedAt.UTC()}, nil
}

// Snapshot returns the persisted form.
func (r *UsageRecord) Snapshot() Snapshot {
	attr := r.attr
	attr.Price = attr.Price.Clone()
	s := Snapshot{ID: r.id, Attribution: attr, StartedAt: r.startedAt,
		Status: r.status, Usage: r.usage, Late: r.late, EndedAt: r.endedAt}
	if s.Usage.Known {
		s.CostMicro = s.Attribution.Price.Cost(s.Usage)
	}
	return s
}

func (r *UsageRecord) ID() RequestID { return r.id }
func (r *UsageRecord) Attribution() Attribution {
	attr := r.attr
	attr.Price = attr.Price.Clone()
	return attr
}
func (r *UsageRecord) Status() Status { return r.status }

// MatchBegin handles a repeated Begin: the same Attribution is a no-op, any
// other is ErrBeginConflict.
func (r *UsageRecord) MatchBegin(a Attribution) error {
	if !a.Equal(r.attr) {
		return fmt.Errorf("%w: request %s", ErrBeginConflict, r.id)
	}
	return nil
}

// Finish ends the record with f. changed is false when the record already
// holds the same Finish.
func (r *UsageRecord) Finish(f Finish, at time.Time) (Change, bool, error) {
	if err := f.validate(); err != nil {
		return Change{}, false, err
	}
	if r.status.Terminal() {
		if SameFinish(f, Finish{Outcome(r.status), r.usage}) {
			return Change{}, false, nil
		}
		return Change{}, false, fmt.Errorf("%w: request %s is %s", ErrFinishConflict, r.id, r.status)
	}
	from, ev := r.state(), UsageFinished
	if r.status == StatusInterrupted {
		ev, r.late = UsageUpgraded, true
	}
	r.status, r.usage, r.endedAt = Status(f.Outcome), f.Usage, at.UTC()
	return r.change(ev, from), true, nil
}

// Interrupt marks an Open record of attempt as Interrupted. It is a no-op
// on Interrupted and terminal records (D-usage-4).
func (r *UsageRecord) Interrupt(attempt AttemptID, at time.Time) (Change, bool, error) {
	if attempt != r.attr.AttemptID {
		return Change{}, false, fmt.Errorf("%w: request %s", ErrAttemptMismatch, r.id)
	}
	if r.status != StatusOpen {
		return Change{}, false, nil
	}
	from := r.state()
	r.status, r.endedAt = StatusInterrupted, at.UTC()
	return r.change(UsageInterrupted, from), true, nil
}

func (r *UsageRecord) state() State { return State{Status: r.status, Usage: r.usage} }

func (r *UsageRecord) change(ev EventKind, from State) Change {
	return Change{Event: ev, Transition: Transition{
		From: from, To: r.state(), Attribution: r.Attribution(), StartedAt: r.startedAt,
	}}
}

func validateID(id RequestID) error {
	if id == "" || len(id) > MaxRequestIDLen {
		return fmt.Errorf("%w: request id length %d", ErrInvalidAttribution, len(id))
	}
	return nil
}
