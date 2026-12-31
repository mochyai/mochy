package app

import (
	"context"
	"errors"
	"net/http"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
)

// DispatchQueued sends the Queued calls of a machine this process holds.
func (s *Service) DispatchQueued(ctx context.Context, id kernel.MachineID) error {
	c, epoch, ok := s.conns.Get(id)
	if !ok {
		return nil
	}
	calls, err := s.read.ListCalls(ctx, CallFilter{Machine: id, States: []domain.CallState{domain.CallQueuedState}})
	if err != nil {
		return err
	}
	var errs []error
	for _, call := range calls {
		errs = append(errs, s.dispatchOne(ctx, c, id, epoch, call.ID()))
	}
	return errors.Join(errs...)
}

// dispatchOne marks a Queued call Dispatched under a lease check, so a
// superseded process cannot dispatch (D-machine-app-18), then sends it.
func (s *Service) dispatchOne(ctx context.Context, conn Conn, id kernel.MachineID, epoch domain.Epoch, cid domain.CallID) error {
	var send func() error
	err := s.doWithStore(ctx, func(tx Tx, stx store.Tx) error {
		if err := tx.CheckLease(leaseRef(id, epoch)); err != nil {
			return err
		}
		c, ver, err := tx.GetCall(ctx, cid)
		if err != nil {
			return err
		}
		if c.State() != domain.CallQueuedState {
			return nil
		}
		if caller, ok := c.Caller(); ok {
			alive, err := tx.CheckCaller(caller)
			if err != nil {
				return err
			}
			if !alive {
				c.AbortCallerLost(s.clock.Now())
				tx.Emit(CallTopic(cid))
				return tx.SaveCall(c, ver)
			}
		}
		// The lease check passed: this process holds the connection.
		hv := domain.HolderView{Machine: id, State: domain.StateConnected, Epoch: epoch}
		now := s.clock.Now()
		if !now.Before(c.Deadline()) {
			return s.settleCall(ctx, tx, cid, hv)
		}
		op, sealed, _, err := c.Dispatch(hv, now)
		if err != nil {
			return err
		}
		var headers http.Header
		if len(sealed) > 0 {
			if headers, err = s.sealer.Open(string(cid), []byte(sealed)); err != nil {
				return err
			}
		}
		// A retry may find the call canceled. Only the committed attempt
		// can hand the sender its payload, after the transaction ends.
		stx.OnCommit(func() {
			send = func() error {
				return conn.SendCall(ctx, cid, op, headers, epoch, c.Deadline().Sub(s.clock.Now()))
			}
		})
		tx.Emit(CallTopic(cid))
		return tx.SaveCall(c, ver)
	})
	if errors.Is(err, ErrConflict) {
		return nil // another dispatcher, a cancel or a settle took the call first
	}
	if err != nil || send == nil {
		return err
	}
	return send()
}

// resendCancels sends cancel frames for the calls of id whose cancel was
// requested, whichever process asked and whichever holder dispatched
// them; the daemon dedupes and ignores calls it does not have.
func (s *Service) resendCancels(ctx context.Context, id kernel.MachineID) error {
	c, _, ok := s.conns.Get(id)
	if !ok {
		return nil
	}
	calls, err := s.read.ListCalls(ctx, CallFilter{Machine: id, States: []domain.CallState{domain.CallCancelRequestedState}})
	if err != nil {
		return err
	}
	var errs []error
	for _, call := range calls {
		errs = append(errs, c.SendCancel(ctx, call.ID()))
	}
	return errors.Join(errs...)
}

// OnMachineHint reacts to a hint on the machine topic of the connection
// of epoch: it closes the connection when this process no longer holds it,
// else dispatches the queued calls and sends the pending cancels. Every
// hint for the machine's holder goes to that topic, so it reaches whoever
// holds the connection now.
func (s *Service) OnMachineHint(ctx context.Context, id kernel.MachineID, epoch domain.Epoch) error {
	if !s.heldHere(id, epoch) {
		return nil
	}
	h, err := s.read.Holding(ctx, id)
	if err != nil {
		return err
	}
	m, _, err := s.read.GetMachine(ctx, id)
	if err != nil {
		return err
	}
	if m.Revoked() || h.Epoch != epoch || !h.Held {
		reason := CloseSuperseded
		if m.Revoked() {
			reason = CloseRevoked
		}
		if c, ok := s.conns.drop(id, epoch); ok {
			_ = c.Close(reason)
		}
		return nil
	}
	return errors.Join(s.DispatchQueued(ctx, id), s.resendCancels(ctx, id), s.abortDeadCallers(ctx, id))
}

type watchedCall struct {
	id     domain.CallID
	caller kernel.LeaseRef
}

// abortDeadCallers sweeps open Dispatched calls on id that carry a Caller
// lease, batch-checking caller liveness in one read snapshot. Calls whose
// requester lease moved or whose requesting process crashed are aborted and
// cancelled on the daemon even during silent periods before frames arrive.
func (s *Service) abortDeadCallers(ctx context.Context, id kernel.MachineID) error {
	c, _, ok := s.conns.Get(id)
	if !ok {
		return nil
	}
	calls, err := s.read.ListCalls(ctx, CallFilter{Machine: id, States: []domain.CallState{domain.CallDispatchedState}})
	if err != nil {
		return err
	}
	var (
		watched []watchedCall
		refs    []kernel.LeaseRef
	)
	for _, call := range calls {
		if ref, ok := call.Caller(); ok {
			watched = append(watched, watchedCall{id: call.ID(), caller: ref})
			refs = append(refs, ref)
		}
	}
	if len(refs) == 0 {
		return nil
	}
	dead, err := s.read.DeadCallers(ctx, refs)
	if err != nil {
		return err
	}
	var errs []error
	for _, w := range watched {
		if !dead[w.caller] {
			continue
		}
		var aborted bool
		err := s.doJudging(ctx, func(tx Tx) error {
			aborted = false
			cur, ver, err := tx.GetCall(ctx, w.id)
			if errors.Is(err, ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if cur.State() != domain.CallDispatchedState {
				return nil
			}
			caller, ok := cur.Caller()
			if !ok {
				return nil
			}
			alive, err := tx.CheckCaller(caller)
			if err != nil {
				return err
			}
			if alive {
				return nil
			}
			if _, ok := cur.AbortCallerLost(s.clock.Now()); !ok {
				return nil
			}
			aborted = true
			tx.Emit(CallTopic(cur.ID()))
			return tx.SaveCall(cur, ver)
		})
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if aborted {
			s.conns.closeCallCoalescer(id, w.id)
			if err := c.SendCancel(ctx, w.id); err != nil && !errors.Is(err, ErrConnClosed) {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// CancelCall cancels a call. A Queued call ends at once; a Dispatched one
// waits for the daemon's report after the cancel frame reaches the
// machine's holder, hinted on its topic.
func (s *Service) CancelCall(ctx context.Context, id domain.CallID) error {
	var (
		send    bool
		machine kernel.MachineID
	)
	err := s.do(ctx, func(tx Tx) error {
		send, machine = false, ""
		c, ver, err := tx.GetCall(ctx, id)
		if err != nil {
			return err
		}
		before := c.State()
		_, wantSend := c.Cancel(s.clock.Now())
		if c.State() == before {
			return nil
		}
		send, machine = wantSend, c.MachineID()
		tx.Emit(CallTopic(id))
		if send {
			tx.Emit(MachineTopic(machine)) // whoever holds it sends it
		}
		return tx.SaveCall(c, ver)
	})
	if err != nil {
		return err
	}
	if machine != "" {
		s.conns.closeCallCoalescer(machine, id)
	}
	if !send {
		return nil
	}
	return s.sendCancel(ctx, machine, id)
}

// sendCancel delivers a cancel frame immediately when this process holds
// machine's connection; the daemon dedupes against any follow-up hint.
func (s *Service) sendCancel(ctx context.Context, machine kernel.MachineID, id domain.CallID) error {
	if c, _, ok := s.conns.Get(machine); ok {
		return c.SendCancel(ctx, id)
	}
	return nil
}
