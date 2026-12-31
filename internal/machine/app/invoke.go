package app

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"net/http"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/domain"
	relayapp "github.com/mochyai/mochy/internal/relay/app"
)

// InvokeRequest is one call to a machine. CallID is chosen by the caller, so
// a retry attaches to the original call (D-machine-app-20). Caller, when
// set, is the requester's lease: the call aborts once it is lost.
type InvokeRequest struct {
	Owner    kernel.OwnerID
	Machine  kernel.MachineID
	CallID   domain.CallID
	Op       domain.Op
	Headers  http.Header
	Caller   kernel.LeaseRef
	Deadline time.Time
}

// Invoke runs a call and streams its body. Chunks carry daemon seqs; the
// last one carries End. When this process holds the connection the call is
// sent directly; otherwise its row is queued and the machine's holder is
// hinted.
func (s *Service) Invoke(ctx context.Context, req InvokeRequest) iter.Seq2[domain.BodyChunk, error] {
	return s.invoke(ctx, req, nil)
}

func (s *Service) invoke(ctx context.Context, req InvokeRequest, wrote chan<- bool) iter.Seq2[domain.BodyChunk, error] {
	return func(yield func(domain.BodyChunk, error) bool) {
		wake, unsubscribe := s.wake.Subscribe(ctx, CallTopic(req.CallID))
		defer unsubscribe()
		w, err := s.start(ctx, req, wrote)
		if err != nil {
			yield(domain.BodyChunk{}, err)
			return
		}
		// A call the consumer leaves before its End, its ctx ended or it
		// stopped reading, is cancelled on the machine whatever its op, so a
		// long poll does not hold the machine until its deadline. The cancel
		// never makes the caller wait: on a silent connection it may block up
		// to its own timeout.
		ended := false
		defer func() {
			if ended {
				return
			}
			if w != nil && w.ephemeral {
				go s.cancelEphemeral(ctx, w, req.CallID)
				return
			}
			go s.cancelDetached(ctx, req.CallID)
		}()
		ephemeral := w != nil && w.ephemeral
		resync := streamResync
		if ephemeral {
			resync = 0
		}
		st := &stream{
			s:         s,
			id:        req.CallID,
			wake:      wake,
			yield:     yield,
			waiter:    relayapp.NewStreamWaiter(s.clock, req.Deadline, resync),
			wrote:     wrote,
			ephemeral: ephemeral,
		}
		defer st.stop()
		if w != nil {
			defer s.conns.removeWaiter(req.CallID, w)
			ended = st.fromMemory(ctx, w)
			return
		}
		ended = st.follow(ctx)
	}
}

// Defer queues op on owner's machine as a deferred order: it is sent to the
// daemon whenever one is connected, until domain.DeferredTTL. id makes it
// idempotent: deferring an id again changes nothing.
func (s *Service) Defer(ctx context.Context, owner kernel.OwnerID, machine kernel.MachineID, id domain.CallID, op domain.Op) error {
	m, _, err := s.owned(ctx, s.read, owner, machine)
	if err != nil {
		return err
	}
	err = s.do(ctx, func(tx Tx) error {
		c, _, err := domain.NewDeferredCall(id, m, op, s.clock.Now())
		if err != nil {
			return err
		}
		if err := tx.CreateCall(c); err != nil {
			return err
		}
		tx.Emit(MachineTopic(machine)) // its holder, if any, sends it
		return nil
	})
	if errors.Is(err, ErrConflict) {
		return nil // deferred before
	}
	if err != nil {
		return err
	}
	return s.DispatchQueued(ctx, machine) // a no-op unless held here
}

// cancelTimeout bounds the cancel of a call whose consumer is gone.
const cancelTimeout = 5 * time.Second

// cancelDetached cancels a call whose consumer is gone, within
// cancelTimeout; it runs on its own goroutine, so a failure is logged, and
// the machine settles the call (it reaches its deadline or its holder's end).
func (s *Service) cancelDetached(ctx context.Context, id domain.CallID) {
	c, done := relayapp.DetachedContext(ctx, s.clock, cancelTimeout)
	defer done()
	if err := s.CancelCall(c, id); err != nil {
		slog.WarnContext(c, "machine: cancel of an abandoned call", "call_id", id, "err", err)
	}
}

// cancelEphemeral cancels an in-memory ephemeral call directly on its
// connection without touching machine_calls.
func (s *Service) cancelEphemeral(ctx context.Context, w *waiter, id domain.CallID) {
	c, done := relayapp.DetachedContext(ctx, s.clock, cancelTimeout)
	defer done()
	if err := w.conn.SendCancel(c, id); err != nil && !errors.Is(err, ErrConnClosed) {
		slog.WarnContext(c, "machine: cancel of an abandoned ephemeral call", "call_id", id, "err", err)
	}
}

// isEphemeralOp reports high-frequency streaming/interactive ops that run
// entirely in memory on RouteLocal without inserting machine_calls rows.
func isEphemeralOp(kind domain.OpKind) bool {
	return kind == domain.OpPreview || kind == "process.input" || kind == "process.resize"
}

// errAttach reports that the CallID exists: follow the original call.
var errAttach = errors.New("machine: attach to existing call")

// start creates the call and, for a Local route, sends it. It returns the
// memory waiter of a Local call (else nil).
func (s *Service) start(ctx context.Context, req InvokeRequest, wrote chan<- bool) (*waiter, error) {
	var err error
	for range 2 { // one retry when the holder changes under us
		var w *waiter
		w, err = s.startOnce(ctx, req, wrote)
		if errors.Is(err, domain.ErrMachineOffline) && s.awaitStartup(ctx, req) {
			w, err = s.startOnce(ctx, req, wrote)
		}
		if errors.Is(err, errAttach) {
			return nil, nil
		}
		if !errors.Is(err, ErrLeaseLost) {
			return w, err
		}
	}
	return nil, errors.Join(domain.ErrStaleEpoch, err)
}

// awaitStartup waits, within the startup window, for an offline machine's
// daemon to dial back, so a call resumed right after a restart finds the
// machine it was using; afterwards it returns false at once. It is true
// once the machine is no longer offline.
func (s *Service) awaitStartup(ctx context.Context, req InvokeRequest) bool {
	until := s.startupUntil
	if req.Deadline.Before(until) {
		until = req.Deadline
	}
	wake, unsubscribe := s.wake.Subscribe(ctx, MachineTopic(req.Machine))
	defer unsubscribe()
	for {
		left := until.Sub(s.clock.Now())
		if left <= 0 {
			return false
		}
		_, hv, err := s.viewOf(ctx, s.read, req.Machine)
		if err != nil {
			return false
		}
		if hv.State != domain.StateOffline {
			return true
		}
		t := s.clock.NewTimer(min(left, startupPoll))
		select {
		case <-ctx.Done():
			t.Stop()
			return false
		case <-wake:
		case <-t.C():
		}
		t.Stop()
	}
}

// startupPoll bounds one wait for the machine topic: a hint may be lost,
// and the wall clock counts awake time only.
const startupPoll = time.Second

func (s *Service) startOnce(ctx context.Context, req InvokeRequest, wrote chan<- bool) (*waiter, error) {
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	var (
		m  *domain.Machine
		hv domain.HolderView
	)
	err := s.read.Snapshot(ctx, func(r Reader) error {
		var err error
		if m, _, err = s.owned(ctx, r, req.Owner, req.Machine); err != nil {
			return err
		}
		_, hv, err = s.view(ctx, r, m)
		return err
	})
	if err != nil {
		return nil, err
	}
	if !s.clock.Now().Before(req.Deadline) {
		return nil, fmt.Errorf("%w: deadline passed", domain.ErrInvalid)
	}
	conn, epoch, held := s.conns.Get(req.Machine)
	route, err := domain.RouteCall(m, hv, held && epoch == hv.Epoch)
	if err != nil {
		return nil, err
	}
	if route.Kind == domain.RouteLocal {
		w, err := s.startLocal(ctx, req, m, conn, route)
		if err == nil && wrote != nil && m.ProtocolVersion().Major > 0 && !m.ProtocolVersion().AtLeast(domain.ProtoRelayWrote) {
			select {
			case wrote <- false:
			default:
			}
		}
		return w, err
	}
	// Held elsewhere, in Grace, or taken here but not in the table yet: the
	// row is queued, and the holder dispatches it on the hint. Protocol-version
	// fallback for queued calls is decided once dispatched in stream.follow.
	return nil, s.startRemote(ctx, req, m, route)
}

// startLocal checks the holder lease, stores the call already Dispatched and
// sends it with plaintext headers; nothing needs sealing on this route. Its
// reader waits in this process, so the body goes to it in memory and is
// stored only once the waiter falls behind or leaves. High-frequency ephemeral
// ops without a caller lease bypass machine_calls entirely on RouteLocal.
func (s *Service) startLocal(ctx context.Context, req InvokeRequest, m *domain.Machine, conn Conn, route domain.Route) (*waiter, error) {
	now := s.clock.Now()
	hv := domain.HolderView{Machine: m.ID(), State: domain.StateConnected, Epoch: route.Epoch}
	if req.Caller.Key == "" && isEphemeralOp(req.Op.Kind) {
		c, _, err := domain.NewCall(req.CallID, m, route, req.Op, req.Caller, nil, req.Deadline)
		if err != nil {
			return nil, err
		}
		if _, _, _, err := c.Dispatch(hv, now); err != nil {
			return nil, err
		}
		held, _, ok := s.conns.heldCtx(m.ID(), route.Epoch)
		if !ok || held.Err() != nil {
			return nil, ErrLeaseLost
		}
		w := newEphemeralWaiter(m.ID(), route.Epoch, conn)
		if !s.conns.addWaiter(req.CallID, w) {
			return nil, ErrConflict
		}
		if err := conn.SendCall(ctx, req.CallID, req.Op, req.Headers, route.Epoch, req.Deadline.Sub(now)); err != nil {
			s.conns.removeWaiter(req.CallID, w)
			return nil, fmt.Errorf("%w: %w", ErrConnClosed, err)
		}
		return w, nil
	}
	err := s.do(ctx, func(tx Tx) error {
		if err := tx.CheckLease(leaseRef(m.ID(), route.Epoch)); err != nil {
			return err
		}
		if req.Caller != (kernel.LeaseRef{}) {
			alive, err := tx.CheckCaller(req.Caller)
			if err != nil {
				return err
			}
			if !alive {
				return domain.ErrCallerLost
			}
		}
		c, _, err := domain.NewCall(req.CallID, m, route, req.Op, req.Caller, nil, req.Deadline)
		if err != nil {
			return err
		}
		if _, _, _, err := c.Dispatch(hv, now); err != nil {
			return err
		}
		return tx.CreateCall(c)
	})
	if errors.Is(err, ErrConflict) {
		return nil, s.attach(ctx, req)
	}
	if err != nil {
		return nil, err
	}
	w := newWaiter(m.ID(), route.Epoch, req.Caller)
	s.conns.addWaiter(req.CallID, w)
	if err := conn.SendCall(ctx, req.CallID, req.Op, req.Headers, route.Epoch, req.Deadline.Sub(now)); err != nil {
		s.conns.removeWaiter(req.CallID, w)
		// The frame did not go out; the daemon may never have the call. The
		// caller sees a closed connection, which it retries, instead of the
		// transport's write error, which it would settle as the call's own.
		return nil, fmt.Errorf("%w: %w", ErrConnClosed, err)
	}
	return w, nil
}

// startRemote queues the call row with sealed headers and hints the
// machine's holder on its topic, whichever process it is by now.
func (s *Service) startRemote(ctx context.Context, req InvokeRequest, m *domain.Machine, route domain.Route) error {
	var sealed domain.SealedHeaders
	if len(req.Headers) > 0 {
		raw, err := s.sealer.Seal(string(req.CallID), req.Headers)
		if err != nil {
			return err
		}
		sealed = domain.SealedHeaders(raw)
	}
	err := s.do(ctx, func(tx Tx) error {
		if req.Caller != (kernel.LeaseRef{}) {
			alive, err := tx.CheckCaller(req.Caller)
			if err != nil {
				return err
			}
			if !alive {
				return domain.ErrCallerLost
			}
		}
		c, _, err := domain.NewCall(req.CallID, m, route, req.Op, req.Caller, sealed, req.Deadline)
		if err != nil {
			return err
		}
		if err := tx.CreateCall(c); err != nil {
			return err
		}
		tx.Emit(MachineTopic(m.ID()))
		return nil
	})
	if errors.Is(err, ErrConflict) {
		return s.attach(ctx, req)
	}
	return err
}

// attach accepts an existing call only when it is on the same machine, so a
// CallID cannot be used to read another owner's call.
func (s *Service) attach(ctx context.Context, req InvokeRequest) error {
	c, _, err := s.read.GetCall(ctx, req.CallID)
	if err != nil {
		return err
	}
	if c.MachineID() != req.Machine {
		return ErrConflict
	}
	return errAttach
}
