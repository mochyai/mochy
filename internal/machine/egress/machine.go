package egress

import (
	"context"
	"errors"
	"iter"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	machineapp "github.com/mochyai/mochy/internal/machine/app"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
)

// Machines is the machine context's service: an owner's machine and the
// relay of a model request from it.
type Machines interface {
	GetStatus(ctx context.Context, owner kernel.OwnerID, id kernel.MachineID) (machinedomain.StatusView, error)
	Relay(ctx context.Context, c machineapp.RelayCall) (*machineapp.Relayed, error)
}

// MachineSender is the machine location's egress.Sender: the request
// leaves from the owner's paired computer. Plain http goes anywhere, the
// computer's own LAN included; everything else is bounded by g.
type MachineSender struct {
	machines Machines
	guard    domain.Guard
	clock    kernel.Clock
}

// NewMachineSender builds the machine Sender. g bounds every request;
// host sets its limits from the frame budget of the daemon connection.
func NewMachineSender(m Machines, g domain.Guard, clock kernel.Clock) *MachineSender {
	return &MachineSender{machines: m, guard: g, clock: clock}
}

// Ready reads the machine's stored state: someone else's, unknown or
// revoked is MachineRevoked, neither online nor reconnecting within grace is
// MachineOffline, a client too old to relay MachineNoRelay. A target without
// an owner is refused.
func (s *MachineSender) Ready(ctx context.Context, t egress.Target) egress.Readiness {
	if err := domain.ValidateTarget(t); err != nil || t.Location != domain.LocationMachine {
		return domain.NotReady(domain.ReasonLocationInvalid, string(t.Location))
	}
	if t.Owner == "" {
		return domain.NotReady(domain.ReasonMachineRevoked, "no principal")
	}
	v, err := s.machines.GetStatus(ctx, t.Owner, t.Machine)
	switch {
	case errors.Is(err, machinedomain.ErrNotOwner):
		return domain.NotReady(domain.ReasonMachineRevoked, "")
	case err != nil:
		return domain.NotReady(domain.ReasonMachineOffline, err.Error())
	}
	return domain.MachineReadiness(domain.MachineStatus{
		Online:       v.Presence == machinedomain.PresenceOnline,
		Reconnecting: v.Presence == machinedomain.PresenceReconnecting,
		Revoked:      v.Presence == machinedomain.PresenceRevoked,
		HasHttpRelay: v.Capabilities.HTTPRelay,
	})
}

// Send checks r against the guard and relays it once. The machine's
// ownership is checked again by the relay itself; a target without an
// owner never reaches it. A machine reconnecting within its grace is
// waited for; one offline is NotReady.
func (s *MachineSender) Send(ctx context.Context, t egress.Target, r egress.Request) (*egress.Response, error) {
	if t.Location != domain.LocationMachine {
		return nil, domain.Refuse(domain.ReasonLocationInvalid, string(t.Location))
	}
	if err := domain.ValidateTarget(t); err != nil {
		return nil, err
	}
	if t.Owner == "" {
		return nil, domain.Refuse(domain.ReasonMachineRevoked, "no principal")
	}
	if err := domain.ValidateRequest(r); err != nil {
		return nil, err
	}
	if err := s.guard.Check(r); err != nil {
		return nil, err
	}
	h := domain.CleanHeader(r.Header)
	r.Auth.Apply(h)
	obs := egress.ObservationFrom(ctx)
	obs.RecordStart(s.clock.Now())
	c := machineapp.RelayCall{
		Owner:        t.Owner,
		Machine:      t.Machine,
		RequestID:    r.ID,
		Header:       h,
		Deadline:     s.deadline(ctx),
		Request:      machinedomain.RelayRequest{Method: r.Method, URL: r.URL, Body: r.Body},
		TimeoutCause: obs.TimeoutCause(),
	}
	if t.Caller != nil {
		c.Caller = *t.Caller
	}
	var stopWrote, wroteDone chan struct{}
	if obs != nil {
		wroteCh := make(chan bool, 1)
		stopWrote = make(chan struct{})
		wroteDone = make(chan struct{})
		c.Wrote = wroteCh
		applyWrote := func(observed bool) {
			if observed {
				obs.RecordWrote(s.clock.Now())
			} else {
				obs.MarkWroteUnobserved()
			}
		}
		go func() {
			defer close(wroteDone)
			select {
			case observed := <-wroteCh:
				applyWrote(observed)
			case <-stopWrote:
				select {
				case observed := <-wroteCh:
					applyWrote(observed)
				default:
				}
			}
		}()
	}
	finishWrote := func() {
		if stopWrote != nil {
			close(stopWrote)
			<-wroteDone
			stopWrote = nil
		}
	}
	defer finishWrote()

	res, err := s.machines.Relay(ctx, c)
	finishWrote()
	if err != nil {
		if obs != nil {
			var re *machinedomain.RelayError
			if errors.As(err, &re) && (re.ConnReused || re.ConnMs != nil || re.WroteMs != nil || re.HeadMs != nil) {
				obs.RecordRelayDiag(re.ConnReused, re.ConnMs, re.WroteMs, re.HeadMs)
			}
		}
		return nil, machineFailure(ctx, err)
	}
	if obs != nil {
		obs.RecordRelayDiag(res.ConnReused, res.ConnMs, res.WroteMs, res.HeadMs)
		obs.RecordHead(s.clock.Now())
	}
	return &egress.Response{Status: res.Status, Header: domain.CleanHeader(res.Header), Body: relayBody(ctx, res.Body)}, nil
}

// deadline is ctx's, or the longest a relayed exchange may run.
func (s *MachineSender) deadline(ctx context.Context) time.Time {
	if d, ok := ctx.Deadline(); ok {
		return d
	}
	return s.clock.Now().Add(machinedomain.RelayMaxDuration)
}

// machineFailure classifies a relay failure. Only a refusal before the
// call was made, or the daemon's word that no connection was made,
// proves nothing was sent. Classified machine-path RelayErrors (busy,
// caller lost, offline before dispatch, executor lost) are preserved even
// when ctx has been cancelled by an internal attempt timer; parent user
// cancellation is still handled first by model/app.
func machineFailure(ctx context.Context, err error) error {
	var re *machinedomain.RelayError
	if errors.As(err, &re) {
		switch {
		case re.Busy:
			return domain.Refuse(domain.ReasonMachineBusy, re.Detail)
		case re.CallerLost:
			return wrap(domain.Refuse(domain.ReasonCallerLost, ""), err)
		case re.Path && !re.Sent && re.InGrace:
			return domain.Refuse(domain.ReasonDispatchTimeout, re.Detail)
		case re.Path && !re.Sent:
			return domain.Refuse(domain.ReasonMachineOffline, re.Detail)
		case re.Path && re.Sent:
			return wrap(domain.Refuse(domain.ReasonExecutorLost, ""), err)
		case ctx.Err() != nil:
			return &domain.Error{Kind: domain.KindInterrupted, MaybeSent: true, Err: err}
		case !re.Sent:
			return &domain.Error{Kind: domain.KindUnreachable, Err: err}
		default:
			return &domain.Error{Kind: domain.KindInterrupted, MaybeSent: true, Err: err}
		}
	}
	switch {
	case errors.Is(err, machinedomain.ErrCallerLost):
		return wrap(domain.Refuse(domain.ReasonCallerLost, ""), err)
	case errors.Is(err, machinedomain.ErrNotOwner), errors.Is(err, machinedomain.ErrMachineRevoked):
		return domain.Refuse(domain.ReasonMachineRevoked, "")
	case errors.Is(err, machinedomain.ErrMachineOffline):
		return domain.Refuse(domain.ReasonMachineOffline, "")
	case errors.Is(err, machinedomain.ErrCapabilityMissing):
		return domain.Refuse(domain.ReasonMachineNoRelay, "")
	case ctx.Err() != nil:
		return &domain.Error{Kind: domain.KindInterrupted, MaybeSent: true, Err: err}
	}
	return &domain.Error{Kind: domain.KindInterrupted, MaybeSent: true, Err: err}
}

// wrap keeps cause reachable from the classified e.
func wrap(e *domain.Error, cause error) *domain.Error {
	e.Err = errors.Join(e.Err, cause)
	return e
}

// relayBody classifies a body that broke off: the head arrived, so the
// request reached the machine and may have reached the upstream.
func relayBody(ctx context.Context, body iter.Seq2[[]byte, error]) iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		for chunk, err := range body {
			if err != nil {
				yield(nil, machineFailure(ctx, err))
				return
			}
			if !yield(chunk, nil) {
				return
			}
		}
	}
}
