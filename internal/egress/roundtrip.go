package egress

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

var closedWrote = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

// ErrBindingUsed: a RoundTripper binding already made its one round trip.
var ErrBindingUsed = errors.New("egress: round tripper binding already used")

// MaxErrBody bounds Observation.ErrBody.
const MaxErrBody = 64 << 10

// RequestTemplate is what one binding adds to the SDK's *http.Request.
type RequestTemplate struct {
	ID kernel.RequestID
	// BaseURL is the channel's base URL, redacted (RedactURL); Bound is
	// what the request must stay within (Request.Bound).
	BaseURL string
	Bound   string
	Attempt Attempt
	Auth    Auth
	Slot    AuthSlot
	Header  http.Header // location-specific headers, no credential
}

// ObservationTiming is a point-in-time snapshot of an attempt's transport
// timestamps and diagnostic counters for logging and stage attribution.
type ObservationTiming struct {
	ReqBytes        int64
	HeadSeen        bool
	ConnReused      bool
	StartAt         time.Time
	ConnAt          time.Time
	WroteAt         time.Time
	HeadAt          time.Time
	WroteUnobserved bool
	RelayConnMs     *int64
	RelayWroteMs    *int64
	RelayHeadMs     *int64
}

// Observation is what the RoundTripper saw, for model/domain.ClassifyHTTP.
// It is complete once the SDK has closed or drained the response body.
// The fields are final when RoundTrip returns; only the error that cuts a
// body is recorded later, on the goroutine reading it, so it is read with Err.
type Observation struct {
	Sent       bool
	Status     int
	RetryAfter string
	ErrBody    []byte // first MaxErrBody bytes of a non-2xx body
	mu         sync.Mutex
	err        error
	timing     ObservationTiming
	wroteCh    chan struct{}
	wroteDone  bool
	// timeoutCause holds the sentinel error passed to context.CancelCauseFunc
	// when an internal attempt timer cancels the request context. Relay paths
	// compare context.Cause(ctx) against this pointer so a winning user cancel
	// or other non-timer cancel never triggers timeout attribution even if the
	// timer races immediately after.
	timeoutCause atomic.Pointer[error]
}

// Wrote returns a channel closed when the request write completes,
// a response head arrives, or single-stage timing is selected.
// A successful RoundTrip also closes it if still open.
// A RoundTrip error alone does not close it. Waiters must also
// observe a separate stop or cancellation signal.
// Safe to call concurrently with RoundTrip on a zero-value Observation.
func (o *Observation) Wrote() <-chan struct{} {
	if o == nil {
		return closedWrote
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.wroteCh == nil {
		o.wroteCh = make(chan struct{})
		if o.wroteDone {
			close(o.wroteCh)
		}
	}
	return o.wroteCh
}

// RecordWrote stamps when the request body finished writing to upstream and
// closes Wrote() at most once.
func (o *Observation) RecordWrote(at time.Time) {
	if o == nil || at.IsZero() {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.timing.WroteAt.IsZero() {
		o.timing.WroteAt = at
		o.timing.WroteUnobserved = false
	}
	o.closeWroteLocked()
}

// MarkWroteUnobserved closes Wrote() at most once without stamping WroteAt,
// signalling a single-stage timing fallback (e.g. a protocol < 1.4 daemon).
func (o *Observation) MarkWroteUnobserved() {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.timing.WroteAt.IsZero() {
		o.timing.WroteUnobserved = true
	}
	o.closeWroteLocked()
}

func (o *Observation) closeWroteLocked() {
	if !o.wroteDone {
		o.wroteDone = true
		if o.wroteCh != nil {
			close(o.wroteCh)
		}
	}
}

func (o *Observation) setReqBytes(n int64) {
	o.mu.Lock()
	o.timing.ReqBytes = n
	o.mu.Unlock()
}

// RecordStart stamps when the transport started sending the request.
func (o *Observation) RecordStart(at time.Time) {
	if o == nil || at.IsZero() {
		return
	}
	o.mu.Lock()
	if o.timing.StartAt.IsZero() {
		o.timing.StartAt = at
	}
	o.mu.Unlock()
}

// RecordConn stamps when the upstream connection was acquired.
func (o *Observation) RecordConn(at time.Time, reused bool) {
	if o == nil || at.IsZero() {
		return
	}
	o.mu.Lock()
	if o.timing.ConnAt.IsZero() {
		o.timing.ConnAt = at
		o.timing.ConnReused = reused
	}
	o.mu.Unlock()
}

// RecordHead stamps when the first response byte or relay head arrived and
// ends Stage 1 (closing Wrote() without fabricating WroteAt or marking a
// single-stage fallback, so an early response head such as HTTP 413 anchors
// Stage 2 to head arrival rather than request start).
func (o *Observation) RecordHead(at time.Time) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.timing.HeadSeen = true
	if !at.IsZero() && o.timing.HeadAt.IsZero() {
		o.timing.HeadAt = at
	}
	o.closeWroteLocked()
}

// finishHead completes Stage 1 on a successful RoundTrip: if a non-instrumented
// Sender returned a response without calling RecordWrote or RecordHead, it
// falls back to single-stage timing (WroteUnobserved = true).
func (o *Observation) finishHead() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.timing.WroteAt.IsZero() && !o.timing.HeadSeen {
		o.timing.WroteUnobserved = true
	}
	o.timing.HeadSeen = true
	o.closeWroteLocked()
}

// RecordRelayDiag stores daemon-reported relay diagnostics from RelayHead or
// a RelayError carrying partial timings.
func (o *Observation) RecordRelayDiag(reused bool, connMs, wroteMs, headMs *int64) {
	if o == nil {
		return
	}
	o.mu.Lock()
	o.timing.ConnReused = reused
	o.timing.RelayConnMs = connMs
	o.timing.RelayWroteMs = wroteMs
	o.timing.RelayHeadMs = headMs
	o.mu.Unlock()
}

// Timing returns a race-free snapshot of the attempt's transport timings.
func (o *Observation) Timing() ObservationTiming {
	if o == nil {
		return ObservationTiming{}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.timing
}

// SetTimeoutCause records the sentinel cause an internal attempt timer is
// about to pass to context.CancelCauseFunc. It must be called before
// cancelling ctx; first writer wins so concurrent timers do not overwrite a
// latched cause.
func (o *Observation) SetTimeoutCause(cause error) {
	if o == nil || cause == nil {
		return
	}
	c := cause
	o.timeoutCause.CompareAndSwap(nil, &c)
}

// TimeoutCause returns the atomic pointer set by SetTimeoutCause, or nil on a
// nil Observation.
func (o *Observation) TimeoutCause() *atomic.Pointer[error] {
	if o == nil {
		return nil
	}
	return &o.timeoutCause
}

type observationKey struct{}

// WithObservation attaches obs to ctx so downstream senders can inspect or
// populate request-scoped observation state.
func WithObservation(ctx context.Context, obs *Observation) context.Context {
	if obs == nil {
		return ctx
	}
	return context.WithValue(ctx, observationKey{}, obs)
}

// ObservationFrom returns the Observation attached to ctx, or nil when none
// was attached.
func ObservationFrom(ctx context.Context) *Observation {
	obs, _ := ctx.Value(observationKey{}).(*Observation)
	return obs
}

// Err is the error that failed the send or cut the body; nil for none.
func (o *Observation) Err() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.err
}

func (o *Observation) setErr(err error) {
	o.mu.Lock()
	o.err = err
	o.mu.Unlock()
}

// RoundTripper wraps s as the HTTPClient.Transport of a model client.
// The returned value is one binding and allows one RoundTrip. The client
// must not follow redirects itself: a 3xx is returned to it as is, and a
// followed redirect would be a second RoundTrip, which fails.
func RoundTripper(s Sender, t Target, tpl RequestTemplate, obs *Observation) http.RoundTripper {
	if obs == nil {
		obs = new(Observation)
	}
	return &binding{s: s, t: t, tpl: tpl, obs: obs}
}

type binding struct {
	s    Sender
	t    Target
	tpl  RequestTemplate
	obs  *Observation
	used atomic.Bool
}

func (b *binding) RoundTrip(hr *http.Request) (*http.Response, error) {
	if !b.used.CompareAndSwap(false, true) {
		closeBody(hr)
		return nil, &Error{Kind: KindBlocked, Reason: ReasonInvalidRequest,
			Err: fmt.Errorf("%w: %w", domain.ErrInvalidRequest, ErrBindingUsed)}
	}
	r, err := b.request(hr)
	if err != nil {
		b.obs.setErr(err)
		return nil, err
	}
	b.obs.setReqBytes(int64(len(r.Body)))
	resp, err := b.s.Send(WithObservation(hr.Context(), b.obs), b.t, r)
	b.obs.Sent = !NotSent(err)
	if err != nil {
		b.obs.setErr(err)
		return nil, err
	}
	b.obs.Status = resp.Status
	b.obs.RetryAfter = resp.Header.Get("Retry-After")
	b.obs.finishHead()
	body := newBodyReader(resp.Body, b.obs)
	if resp.Status < 200 || resp.Status > 299 {
		body.mirror()
	}
	return httpResponse(hr, resp, body), nil
}

// request assembles the Request: the SDK's request minus the placeholder,
// plus the template. The real credential is only in Auth.
func (b *binding) request(hr *http.Request) (Request, error) {
	defer closeBody(hr)
	h := hr.Header.Clone()
	if h == nil {
		h = http.Header{}
	}
	u := *hr.URL
	q, err := b.tpl.Slot.TakePlaceholder(h, u.RawQuery)
	if err != nil {
		return Request{}, err
	}
	u.RawQuery = q
	for k, v := range b.tpl.Header {
		h[http.CanonicalHeaderKey(k)] = append([]string(nil), v...)
	}
	var body []byte
	if hr.Body != nil {
		if body, err = io.ReadAll(hr.Body); err != nil {
			return Request{}, &Error{Kind: KindBlocked, Reason: ReasonInvalidRequest,
				Err: fmt.Errorf("%w: read request body: %w", domain.ErrInvalidRequest, err)}
		}
	}
	return Request{ID: b.tpl.ID, Method: hr.Method, URL: u.String(), BaseURL: b.tpl.BaseURL, Bound: b.tpl.Bound, Header: h, Body: body,
		Auth: b.tpl.Auth, Attempt: b.tpl.Attempt}, nil
}

func closeBody(hr *http.Request) {
	if hr.Body != nil {
		hr.Body.Close()
	}
}

func httpResponse(hr *http.Request, resp *Response, body io.ReadCloser) *http.Response {
	h := resp.Header
	if h == nil {
		h = http.Header{}
	}
	return &http.Response{
		Status:        fmt.Sprintf("%d %s", resp.Status, http.StatusText(resp.Status)),
		StatusCode:    resp.Status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        h,
		Body:          body,
		ContentLength: -1,
		Request:       hr,
	}
}
