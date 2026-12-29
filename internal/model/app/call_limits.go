package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/model/domain"
)

var (
	errResponseTimeout   = errors.New("model response timed out")
	errSendTimeout       = errors.New("model request send timed out")
	errSlowTTFT          = errors.New("model first token was slow")
	errFirstFrameTimeout = errors.New("model first token timed out")
)

// imageTimeFloor is the least time a positive first-frame limit grants an
// image-output call; zero stays no limit. Such a call is one paid request
// that renders for minutes before it returns anything, so a slow first
// token says nothing about the channel either: it gets no slow-TTFT notice
// or switch. routingTiming and retryTiming apply this where an attempt's
// timers are armed.
const imageTimeFloor = 180 * time.Second

func (c *call) routingTiming(p domain.RoutingPolicy) domain.RoutingPolicy {
	if c.caps.OutputsImage() {
		p.SlowTTFT, p.SlowTTFTAuto = 0, false
		p.FirstFrameTimeout = imageLimit(p.FirstFrameTimeout)
	}
	return p
}

func (c *call) retryTiming(p domain.RetryPolicy) domain.RetryPolicy {
	if c.caps.OutputsImage() {
		p.FirstFrameTimeout = imageLimit(p.FirstFrameTimeout)
	}
	return p
}

func imageLimit(d time.Duration) time.Duration {
	if d > 0 {
		return max(d, imageTimeFloor)
	}
	return d
}

// requestLimits are the per-request limits an attempt runs under: the
// aggregate source chain's inside one, else the call's.
func (c *call) requestLimits() domain.RetryPolicy {
	if c.inner != nil {
		return c.retryTiming(c.inner.Policy)
	}
	return c.retryTiming(c.Policy)
}

func (a *attempt) watchResponse(ctx context.Context) {
	watched, end := a.c.skip.watch(ctx, a.public.Key)
	p, pub := a.c.requestLimits(), a.c.routingTiming(a.public.Policy)
	if p.FirstFrameTimeout == 0 && p.IdleTimeout == 0 && pub.SlowTTFT == 0 && pub.FirstFrameTimeout == 0 {
		a.watched, a.end = watched, end
		return
	}
	watched, a.cancel = context.WithCancelCause(watched)
	a.watched = watched
	a.end = func() bool { skip := end(); a.cancel(nil); return skip }
}

// idleTimer bounds one outstanding stream receive after the first frame:
// the deployment's per-request IdleTimeout when configured, else the
// channel's effective FirstFrameTimeout (zero disables both). Stop
// synchronizes with a firing callback so it cannot cancel the next receive.
func (a *attempt) idleTimer() func() {
	d := a.c.requestLimits().IdleTimeout
	if d == 0 {
		d = a.c.routingTiming(a.public.Policy).FirstFrameTimeout
	}
	if d == 0 {
		return func() {}
	}
	return a.timer(d, errResponseTimeout)
}

// timer's stop is idempotent: one registered with untilResult also runs
// where it was armed.
func (a *attempt) timer(d time.Duration, cause error) func() {
	timer := a.c.r.opts.Clock.NewTimer(d)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-stop:
		case <-timer.C():
			a.cancelTimeout(cause)
		}
	}()
	return sync.OnceFunc(func() { close(stop); timer.Stop(); <-done })
}

// cancelTimeout binds the observation's timeout cause before cancelling
// a.watched so relay paths only run timeout attribution when this attempt
// timer won the cancellation.
func (a *attempt) cancelTimeout(cause error) {
	a.timeoutOnce.Do(func() {
		a.obs.SetTimeoutCause(cause)
		a.cancel(cause)
	})
}

// untilResult registers the stop of a timer that bounds an image-output call
// only until its paid result is in hand (resultInHand). Other calls stop
// their timers only where they were armed.
func (a *attempt) untilResult(stop func()) {
	if !a.c.caps.OutputsImage() {
		return
	}
	a.resultMu.Lock()
	a.resultTimers = append(a.resultTimers, stop)
	a.resultMu.Unlock()
}

// resultInHand stops the timers registered with untilResult: the reply was
// read in full and the result is paid for, so failing it over or cutting it
// off would only lose it. Downloading its image URLs is bounded by the
// download's own timeout and a stop. Later calls do nothing.
func (a *attempt) resultInHand() {
	a.resultMu.Lock()
	stops := a.resultTimers
	a.resultTimers = nil
	a.resultMu.Unlock()
	for _, stop := range stops {
		stop()
	}
}

func isAttemptTimeout(err error) bool {
	return errors.Is(err, errResponseTimeout) || errors.Is(err, errSendTimeout) || errors.Is(err, errSlowTTFT) || errors.Is(err, errFirstFrameTimeout)
}

func (a *attempt) responseError(ctx context.Context, err error) error {
	if cause := a.endedBy(ctx); cause != nil {
		return cause
	}
	return err
}

// endedBy is the reason the call was ended from outside, a cancel or one
// of the attempt's own limits, or nil while it was not.
func (a *attempt) endedBy(ctx context.Context) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if a.watched != nil {
		switch cause := context.Cause(a.watched); cause {
		case errSlowTTFT, errSendTimeout, errFirstFrameTimeout, errResponseTimeout:
			return cause
		}
	}
	return nil
}
