// Package egress adapts clientexec/app.Service onto the L0 egress.Sender seam
// for egress.LocationBrowser.
package egress

import (
	"context"
	"errors"
	"iter"
	"time"

	clientapp "github.com/mochyai/mochy/internal/clientexec/app"
	clientdomain "github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// BrowserSender sends model HTTP requests through an active browser executor
// owned by t.Owner.
type BrowserSender struct {
	svc   *clientapp.Service
	guard domain.Guard
	clock kernel.Clock
}

var _ egress.Sender = (*BrowserSender)(nil)

// NewBrowserSender builds the browser location egress.Sender.
func NewBrowserSender(svc *clientapp.Service, clock kernel.Clock) *BrowserSender {
	return &BrowserSender{
		svc: svc,
		guard: domain.Guard{
			AnyHTTP:          false,
			BrowserForbidden: true,
			MaxRequestBytes:  clientdomain.MaxRequestBodyBytes,
			MaxHeaderBytes:   clientdomain.MaxHeaderBytes,
		},
		clock: clock,
	}
}

// Ready checks committed durable session and lease state for t.Owner.
func (s *BrowserSender) Ready(ctx context.Context, t egress.Target) egress.Readiness {
	if err := domain.ValidateTarget(t); err != nil || t.Location != domain.LocationBrowser {
		return domain.NotReady(domain.ReasonLocationInvalid, string(t.Location))
	}
	if t.Owner == "" {
		return domain.NotReady(domain.ReasonNoBrowserExecutor, "no principal")
	}
	ok, err := s.svc.HasActiveLease(ctx, t.Owner)
	if err != nil {
		return domain.NotReady(domain.ReasonNoBrowserExecutor, err.Error())
	}
	if !ok {
		return domain.NotReady(domain.ReasonNoBrowserExecutor, "")
	}
	return domain.Ready()
}

// Send validates r against browser security rules and relays it once through
// the owner's browser executor.
func (s *BrowserSender) Send(ctx context.Context, t egress.Target, r egress.Request) (*egress.Response, error) {
	if t.Location != domain.LocationBrowser {
		return nil, domain.Refuse(domain.ReasonLocationInvalid, string(t.Location))
	}
	if err := domain.ValidateTarget(t); err != nil {
		return nil, err
	}
	if t.Owner == "" {
		return nil, domain.Refuse(domain.ReasonNoBrowserExecutor, "no principal")
	}
	if err := domain.ValidateRequest(r); err != nil {
		return nil, err
	}
	if err := s.guard.Check(r); err != nil {
		return nil, err
	}

	var caller kernel.LeaseRef
	if t.Caller != nil {
		caller = *t.Caller
	}

	h := domain.CleanHeader(r.Header)
	r.Auth.Apply(h)

	obs := egress.ObservationFrom(ctx)
	obs.RecordStart(s.clock.Now())

	var timeout time.Duration
	if d, ok := ctx.Deadline(); ok {
		timeout = d.Sub(s.clock.Now())
	}
	if timeout <= 0 {
		timeout = clientdomain.RelayMaxDuration
	}

	res, err := s.svc.Relay(ctx, t.Owner, clientdomain.CallSpec{
		RequestID:      r.ID,
		Method:         r.Method,
		URL:            r.URL,
		AllowedBaseURL: r.Bound,
		Header:         h,
		Body:           r.Body,
		Timeout:        timeout,
		Caller:         caller,
		TimeoutCause:   obs.TimeoutCause(),
	})
	if err != nil {
		return nil, browserFailure(err)
	}
	obs.RecordHead(s.clock.Now())
	return &egress.Response{
		Status: res.Status,
		Header: domain.CleanHeader(res.Header),
		Body:   relayBody(res.Body),
	}, nil
}

func browserFailure(err error) error {
	var re *clientdomain.RelayError
	if errors.As(err, &re) {
		switch {
		case re.CallerLost:
			e := domain.Refuse(domain.ReasonCallerLost, "")
			e.Err = errors.Join(e.Err, err)
			return e
		case re.NoExecutor && !re.Sent:
			return domain.Refuse(domain.ReasonNoBrowserExecutor, re.Message)
		case re.Busy && !re.Sent:
			return domain.Refuse(domain.ReasonDispatchTimeout, re.Message)
		case re.RateLimited && !re.Sent:
			return domain.Refuse(domain.ReasonDispatchTimeout, re.Message)
		case re.Timeout && !re.Sent:
			return domain.Refuse(domain.ReasonDispatchTimeout, re.Message)
		case !re.Sent && re.ExecutorLost:
			return domain.Refuse(domain.ReasonNoBrowserExecutor, re.Message)
		case !re.Sent:
			return domain.Refuse(domain.ReasonInvalidRequest, re.Message)
		case re.ExecutorLost:
			return &domain.Error{Kind: domain.KindInterrupted, MaybeSent: true, Reason: domain.ReasonExecutorLost, Err: err}
		case re.Timeout:
			return &domain.Error{Kind: domain.KindInterrupted, MaybeSent: true, Reason: domain.ReasonDispatchTimeout, Err: err}
		}
	}
	return &domain.Error{Kind: domain.KindInterrupted, MaybeSent: true, Err: err}
}

func relayBody(body iter.Seq2[[]byte, error]) iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		for chunk, err := range body {
			if err != nil {
				yield(nil, browserFailure(err))
				return
			}
			if !yield(chunk, nil) {
				return
			}
		}
	}
}
