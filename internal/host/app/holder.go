package app

import (
	"context"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/store"
)

// Readiness is the /readyz answer. Ready is Serving with a live store
// identity; State is the Process state alone, which draining
// reads.
type Readiness struct {
	Ready bool
	State string
	// StoreAlive is the store's liveness judgment once Serving handed the
	// store over; false before.
	StoreAlive bool
	// SchemaAhead lists the components whose database holds migrations
	// this binary does not know, as found at open: a rollback onto a
	// database a newer release migrated. It is reported only and does not
	// make the process unready, or no rollback would pass its gate.
	SchemaAhead []store.SchemaAhead
}

// ProcessHolder guards the one Process of this process with a mutex and
// derives Boot's ctx, cancelled when draining begins. It also holds the
// resources Boot hands over to Drain.
type ProcessHolder struct {
	mu     sync.Mutex
	proc   *domain.Process
	rt     Runtime
	db     store.DB
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

func newProcessHolder() *ProcessHolder {
	return &ProcessHolder{proc: domain.NewProcess(), done: make(chan struct{})}
}

// CheckReadiness reads the state under the lock. A serving process whose
// store identity self-stopped is not ready until it re-registers: the
// store renews every TTL/3 and stops the identity after 2/3 TTL without
// a renewal, so readiness costs no query of its own.
func (h *ProcessHolder) CheckReadiness() Readiness {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := Readiness{State: string(h.proc.State()), SchemaAhead: []store.SchemaAhead{}}
	if h.db != nil {
		r.StoreAlive = h.db.Process().Alive()
		r.SchemaAhead = append(r.SchemaAhead, h.db.SchemaAhead()...)
	}
	r.Ready = h.proc.Ready() && r.StoreAlive
	return r
}

// Plan is the plan Boot accepted; zero before.
func (h *ProcessHolder) Plan() domain.DeploymentPlan {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.proc.Plan()
}

// Done is closed once the process is Stopped.
func (h *ProcessHolder) Done() <-chan struct{} { return h.done }

// Reason is the stop reason; empty until Done is closed.
func (h *ProcessHolder) Reason() domain.StopReason {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.proc.Reason()
}

// bootCtx derives the ctx Boot runs under.
func (h *ProcessHolder) bootCtx(parent context.Context) context.Context {
	ctx, cancel := context.WithCancel(parent)
	h.mu.Lock()
	h.cancel = cancel
	h.mu.Unlock()
	return ctx
}

func (h *ProcessHolder) boot(plan domain.DeploymentPlan) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.proc.Boot(plan)
}

func (h *ProcessHolder) draining() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.proc.State() == domain.StateDraining
}

// markServing hands rt and db over and moves to Serving.
func (h *ProcessHolder) markServing(rt Runtime, db store.DB) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.proc.MarkServing(); err != nil {
		return err
	}
	h.rt, h.db = rt, db
	return nil
}

// beginDrain moves to Draining with the deadline now plus the process's
// drain grace (capped by maxGrace when positive) and cancels Boot's ctx. It
// returns the state before the call and the timings used; a repeat call
// changes nothing.
func (h *ProcessHolder) beginDrain(now time.Time, maxGrace time.Duration) (domain.State, domain.Timings, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	prev, tm := h.proc.State(), h.proc.Timings()
	if maxGrace > 0 && maxGrace < tm.DrainGrace {
		tm.DrainGrace = maxGrace
		if tm.DrainProbeDelay >= tm.DrainGrace {
			tm.DrainProbeDelay = 0
		}
	}
	if err := h.proc.BeginDrain(now.Add(tm.DrainGrace)); err != nil {
		return prev, tm, err
	}
	if h.cancel != nil {
		h.cancel()
	}
	return prev, tm, nil
}

// drainGrace is the process's drain grace.
func (h *ProcessHolder) drainGrace() time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.proc.Timings().DrainGrace
}

// handedOver returns what Drain releases and the drain deadline.
func (h *ProcessHolder) handedOver() (Runtime, store.DB, time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rt, h.db, h.proc.Deadline()
}

// stopBoot ends a boot that did not reach Serving: boot-failed from
// Booting, drained once a drain began (nothing new was admitted anyway).
// The reason is chosen under the lock so a racing drain cannot strand Done.
func (h *ProcessHolder) stopBoot() domain.StopReason {
	h.mu.Lock()
	defer h.mu.Unlock()
	reason := domain.StopBootFailed
	if h.proc.State() == domain.StateDraining {
		reason = domain.StopDrained
	}
	if h.proc.MarkStopped(reason) != nil {
		return h.proc.Reason() // a repeated Run: the first one owns the process
	}
	h.finishLocked()
	return reason
}

// stop moves Draining to Stopped and closes Done.
func (h *ProcessHolder) stop(reason domain.StopReason) error {
	h.mu.Lock()
	err := h.proc.MarkStopped(reason)
	if err == nil {
		h.finishLocked()
	}
	h.mu.Unlock()
	return err
}

func (h *ProcessHolder) finishLocked() {
	if h.cancel != nil {
		h.cancel()
	}
	h.once.Do(func() { close(h.done) })
}
