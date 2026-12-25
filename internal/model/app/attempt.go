package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

// errKeyRelease: a candidate's key would leave from a location other than
// its channel's. It cannot happen while targets derive from the channel.
var errKeyRelease = errors.New("model: key may not leave from this location")

// maxFailureMessage bounds Failure.Message.
const maxFailureMessage = 512

// candidateModel is the wrapper of one Bound: every instance shares the
// round state, so which instance ADK calls does not matter.
type candidateModel struct {
	c     *call
	tools []*schema.ToolInfo
}

// The chosen SDK emits callbacks for each HTTP attempt. ADK must not add
// a second set around the routing wrapper.
func (*candidateModel) IsCallbacksEnabled() bool { return true }

func (m *candidateModel) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	m.c.mu.Lock()
	m.c.tools = tools
	m.c.mu.Unlock()
	return &candidateModel{c: m.c, tools: tools}, nil
}

// attempt is one candidate try with its usage row open. end, once the
// call is sent, stops watching for a switch and reports whether the user
// made one.
type attempt struct {
	watched   context.Context
	cancel    context.CancelCauseFunc
	sourceID  string
	logicalID string
	sequence  int

	c      *call
	public domain.Candidate
	cand   domain.Candidate
	id     kernel.RequestID
	key    kernel.Secret
	obs    *egress.Observation
	client einomodel.ToolCallingChatModel
	input  []*schema.Message
	linked linkKinds // attachment links projected into this request
	// maxOutput is the output budget an OutputTooLong named; zero is the
	// format's own.
	maxOutput         int
	startedAt         time.Time
	ttftMs            *int64
	mode              string
	inflightDone      func()
	span              *obs.Span
	spanCtx           context.Context
	waitMu            sync.Mutex
	responseWaitStart time.Time
	sendDurShifted    bool
	slowSwitched      bool
	end               func() bool
	timeoutOnce       sync.Once
	resultMu          sync.Mutex
	resultTimers      []func() // untilResult
}

// open runs the per-attempt steps up to the model call: the candidate (a
// retry waits out its backoff), request id, credential, slot, usage Begin,
// media, transport and client. A failure before Begin is judged without a
// usage row, and so is Begin's own (beginFailed).
func (m *candidateModel) open(ctx context.Context, input []*schema.Message, streaming bool) (*attempt, error) {
	m.c.clearSalvage()
	cand, err := m.c.next(ctx, streaming)
	if errors.Is(err, errFirstFrameTimeout) {
		return nil, m.c.failed(ctx, cand, domain.Failure{Class: domain.FailUnavailable, HardTimeout: true},
			&CallError{Class: domain.FailUnavailable, Err: err})
	}
	if errors.Is(err, errSlowTTFT) {
		return nil, m.c.failed(ctx, cand, domain.Failure{Class: domain.FailUnavailable, SlowTTFT: true},
			&CallError{Class: domain.FailUnavailable, Err: err})
	}
	if errors.Is(err, errSkipped) {
		return nil, m.c.failed(ctx, cand, domain.Failure{Class: domain.FailUnavailable, Skipped: true},
			&CallError{Class: domain.FailUnavailable, Err: err})
	}
	if err != nil {
		return nil, err
	}
	mode := "generate"
	if streaming {
		mode = "stream"
	}
	return m.start(ctx, cand, input, 0, mode)
}

// start is open for a chosen candidate, asking for maxOutput (zero: the
// format's own budget).
func (m *candidateModel) start(ctx context.Context, cand domain.Candidate, input []*schema.Message, maxOutput int, mode string) (opened *attempt, startErr error) {
	c := m.c
	r := c.r
	c.mu.Lock()
	c.tries++
	tryNo := c.tries
	c.mu.Unlock()
	a := &attempt{public: c.publicCandidate(cand), c: c, cand: cand, id: kernel.RequestID(mintID("req")), obs: new(egress.Observation), maxOutput: maxOutput, mode: mode}
	ctx, a.span = r.opts.tracer.Start(ctx, "model.attempt "+string(cand.Format), obs.SpanKindClient,
		obs.String("gen_ai.system", string(cand.Format)),
		obs.String("gen_ai.request.model", string(c.model)),
		obs.String("mochy.model.location", string(cand.Location.Kind)),
		obs.String("mochy.model.mode", mode),
		obs.String("mochy.model.request_id", string(a.id)),
		obs.String("mochy.model.channel", string(a.public.Channel)),
		obs.Int("mochy.model.try", int64(tryNo)),
	)
	a.spanCtx = ctx
	creds := r.creds
	system := r.opts.system
	if a.public.Channel != cand.Channel {
		system = system.entry(a.public.Channel).group.sources
		creds = system
		a.sourceID = system.entry(cand.Channel).ID
		if a.sourceID != "" {
			a.span.SetAttrs(obs.String("mochy.model.source", a.sourceID))
		}
		if c.logicalID == "" {
			c.logicalID = mintID("group")
			c.sequence = 0
		}
		c.sequence++
		a.logicalID, a.sequence = c.logicalID, c.sequence
	}
	a.watchResponse(ctx)
	defer func() {
		if opened == nil {
			a.ended()
			a.endSpan("failed", "", 0, usagedomain.TokenUsage{}, startErr)
		}
	}()
	if err := context.Cause(a.watched); err != nil {
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		return nil, a.setupFailed(ctx, domain.Failure{Class: domain.FailUnavailable}, &CallError{Class: domain.FailUnavailable, Err: err})
	}
	key, err := creds.Resolve(a.watched, cand.Binding, cand.Cred)
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		// An unusable key: the channel cannot serve; nothing was sent.
		return nil, a.setupFailed(ctx, domain.Failure{Class: domain.FailUnavailable, Setup: domain.ReasonDecryptFailed},
			&CallError{Class: domain.FailUnavailable, Err: err})
	}
	a.key = key
	t := targetOf(cand.Location, c.spec.Owner, nil)
	if !domain.MayReleaseKey(cand, sendFrom(t)) {
		return nil, errKeyRelease
	}
	if err := sendable(a.watched, r.sender, t); err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		var ee *egress.Error
		offline := errors.As(err, &ee) && ee.Reason == egress.ReasonMachineOffline
		// The user's computer cannot send now: nothing is sent and no usage
		// row opened, as for a key that does not decrypt; it is retried
		// unless it already spent its reconnect grace window offline.
		return nil, a.setupFailed(ctx, domain.Failure{
			Class:        domain.FailUnavailable,
			Path:         domain.ReasonMachineUnavailable,
			GraceExpired: offline && a.c.isAwaitingReconnect(),
		}, &CallError{Class: domain.FailUnavailable, Kind: runevent.FailureMachineUnavailable, Err: err})
	}
	slot, header := r.models.Slot(cand.Format, t.Location)
	lease, err := a.beginUsage(a.watched)
	if err != nil {
		return nil, a.beginFailed(ctx, a.responseError(ctx, err))
	}
	if lease != (kernel.LeaseRef{}) {
		l := lease
		t.Caller = &l
	}
	prepareStart := c.r.opts.clock.Now()
	if a.input, a.linked, err = c.prepareMedia(a.watched, cand, input); err != nil {
		return nil, a.fail(ctx, a.responseError(ctx, err), false)
	}
	// Media reading/fitting is local work before any upstream request is sent;
	// exclude it from an aggregate channel's outer first-frame timer so large
	// images never trigger SlowTTFT or failover.
	if c.inner != nil {
		if prepareDur := c.r.opts.clock.Now().Sub(prepareStart); prepareDur > 0 {
			c.mu.Lock()
			c.innerStarted = c.innerStarted.Add(prepareDur)
			c.mu.Unlock()
		}
	}
	rt := egress.RoundTripper(r.sender, t, egress.RequestTemplate{ID: a.id, BaseURL: egress.RedactURL(cand.BaseURL), Bound: cand.Bound(), Attempt: a.egressAttempt(),
		Auth: egress.Auth{Header: slot.Header, Prefix: slot.Prefix, Value: key}, Slot: slot, Header: header}, a.obs)
	rt = withHeader(rt, channelHeader(cand.ChannelBaseURL, r.opts.site))
	rt = system.transport(rt, cand.Channel, c.spec.Owner)
	var fetchImage func(context.Context, string) ([]byte, string, error)
	if t.Location == egress.LocationServer {
		fetchImage = func(dctx context.Context, rawURL string) ([]byte, string, error) {
			a.resultInHand()
			return egress.DownloadPublicImage(dctx, r.sender, rawURL)
		}
	}
	cfg := ModelConfig{BaseURL: cand.BaseURL, Endpoint: cand.Endpoint, Upstream: cand.Upstream, Params: cand.Params,
		Thinking: cand.Thinking, Family: cand.Family, CustomThinking: cand.CustomThinking, Origin: a.origin(),
		UserID:    system.userID(c.spec.Owner),
		MaxOutput: maxOutput, Effort: c.spec.Effort, Output: c.spec.Output, Search: c.spec.Search,
		Caps: c.caps, ImageParams: c.spec.ImageParams, FetchImage: fetchImage}
	if a.client, err = r.models.New(a.watched, cand.Format, cfg, rt); err != nil {
		return nil, a.failClient(ctx, err)
	}
	if len(m.tools) > 0 && c.caps.ToolsSupported() {
		if a.client, err = a.client.WithTools(m.tools); err != nil {
			return nil, a.fail(ctx, a.responseError(ctx, err), false)
		}
	}
	return a, nil
}

// beginTries bounds usage Begin under transient storage errors.
const beginTries = 3

func (c *call) currentLease(ctx context.Context) (kernel.LeaseRef, error) {
	if c.spec.Lease == nil {
		return kernel.LeaseRef{}, nil
	}
	return c.spec.Lease.CurrentLease(ctx)
}

// beginUsage opens the usage row before the request is sent. Unlike the
// old system, which wrote usage after the call and only logged a failed
// write, Begin stays before the send: each Begin commits before the attempt
// end hook sees it or is refused (03-context-07 usage), so a call whose row
// cannot be opened is not sent (11-04 audit, 14-logic-vs-old). Begin is
// idempotent per request id, so a deadlock or serialization failure of its
// rollups (store.ErrRetryable, which aborted the other side too) is retried
// at once; a lost lease, a conflict or a cancelled call is final at once,
// except when a live LeaseSource advanced across a foreground-to-background
// handoff between reading the lease and committing Begin.
func (a *attempt) beginUsage(ctx context.Context) (kernel.LeaseRef, error) {
	lease, err := a.c.currentLease(ctx)
	if err != nil {
		return kernel.LeaseRef{}, err
	}
	for try := 1; ; try++ {
		err := a.c.r.usage.Begin.Do(ctx, a.usageBegin(lease))
		if errors.Is(err, store.ErrLeaseLost) && try < beginTries {
			next, lerr := a.c.currentLease(ctx)
			if lerr != nil {
				return lease, lerr
			}
			if next != lease {
				lease = next
				continue
			}
		}
		if err == nil || try == beginTries || ctx.Err() != nil || !errors.Is(err, store.ErrRetryable) {
			return lease, err
		}
	}
}

// beginFailed judges a Begin that wrote nothing; the request was not
// sent. A lost lease, a conflicting record and a stop end the call as
// they are. A balance used up refuses the channel, which no retry changes.
// Any other failure is this deployment's storage: retried like a failed
// request, it neither gives the channel up nor marks it failed.
func (a *attempt) beginFailed(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil || errors.Is(err, store.ErrLeaseLost) || errors.Is(err, store.ErrFenceMismatch) ||
		errors.Is(err, usagedomain.ErrBeginConflict) || errors.Is(err, usagedomain.ErrInvalidAttribution):
		return err
	case errors.Is(err, usagedomain.ErrCreditsExhausted):
		return a.setupFailed(ctx, domain.Failure{Class: domain.FailUnavailable, Setup: domain.ReasonCreditsExhausted},
			&CallError{Class: domain.FailUnavailable, Kind: runevent.FailureCreditsExhausted, Err: err})
	}
	return a.setupFailed(ctx, domain.Failure{Class: domain.FailUnavailable, Infra: true}, err)
}

func (a *attempt) setupFailed(ctx context.Context, f domain.Failure, err error) error {
	f.Skipped = a.ended()
	return a.c.failed(ctx, a.cand, f, err)
}

func (a *attempt) egressAttempt() egress.Attempt {
	s := a.c.spec
	return egress.Attempt{Tree: s.Tree, Branch: s.Branch, Run: s.Run, Admit: s.Admit,
		CatalogModelID: string(a.c.model), ChannelID: string(a.cand.Channel), Format: string(a.cand.Format)}
}

func (a *attempt) origin() string {
	if a.public.Channel == a.cand.Channel {
		return originOf(a.cand)
	}
	// Keep endpoint-specific Extras isolated while publishing only the catalog name.
	return fmt.Sprintf("%s%x/%s", wire.PrivateOriginPrefix, sha256.Sum256([]byte(originOf(a.cand))), a.public.ModelKey)
}

// originOf names the endpoint whose provider Extras may travel back to it.
func originOf(c domain.Candidate) string { return string(c.Channel) + "/" + c.Upstream }

// ServedUpstream is the upstream model name of the channel that produced
// m, from the origin a call records on its output; "" when m records none.
// Channel ids hold no '/', so the name is what follows the first.
func ServedUpstream(m *schema.Message) string {
	_, up, _ := strings.Cut(msg.OriginOf(m), "/")
	return up
}

func (a *attempt) beginInflight(mode string) {
	a.mode = mode
	format, loc := string(a.cand.Format), string(a.cand.Location.Kind)
	a.c.r.opts.metrics.ModelInflightInc(format, loc)
	a.inflightDone = sync.OnceFunc(func() {
		a.c.r.opts.metrics.ModelInflightDec(format, loc)
	})
}

func (a *attempt) endInflight() {
	if a.inflightDone != nil {
		a.inflightDone()
	}
}

func (a *attempt) traceCtx(ctx context.Context) context.Context {
	if a.spanCtx != nil {
		return a.spanCtx
	}
	return ctx
}

func (a *attempt) endSpan(outcome, failureClass string, status int, u usagedomain.TokenUsage, err error) {
	if a.span == nil {
		return
	}
	attrs := make([]obs.Attr, 0, 5)
	attrs = append(attrs, obs.String("mochy.model.outcome", outcome))
	if failureClass != "" {
		attrs = append(attrs, obs.String("mochy.model.failure_class", failureClass))
	}
	if status > 0 {
		attrs = append(attrs, obs.Int("http.response.status_code", int64(status)))
	}
	if u.Input > 0 {
		attrs = append(attrs, obs.Int("gen_ai.usage.input_tokens", u.Input))
	}
	if u.Output > 0 {
		attrs = append(attrs, obs.Int("gen_ai.usage.output_tokens", u.Output))
	}
	a.span.SetAttrs(attrs...)
	var spanErr error
	if outcome == "failed" {
		if err != nil {
			spanErr = a.redact(err)
		} else {
			a.span.Fail(outcome)
		}
	}
	a.span.End(spanErr)
}

func (a *attempt) attemptDuration() time.Duration {
	if a.startedAt.IsZero() {
		return 0
	}
	return max(a.c.r.opts.clock.Now().Sub(a.startedAt), 0)
}

// ended stops the watch and reports whether the user switched.
func (a *attempt) ended() bool {
	if a.end == nil {
		return false
	}
	end := a.end
	a.end = nil
	return end()
}

// fail classifies err, finishes the usage row and judges the failure
// (call.failed). A stop is returned as is: it is not a model failure. A
// dial the deployment refuses for the channel's address refuses every
// retry the same way, so the channel is given up at once. A user's computer
// that cannot send, or lost the exchange, is retried, then given up with
// every channel sent from it; it is not the channel's failure.
func (a *attempt) fail(ctx context.Context, err error, midStream bool) error {
	return a.failWithUsage(ctx, err, midStream, usagedomain.TokenUsage{})
}

func (a *attempt) failWithUsage(ctx context.Context, err error, midStream bool, u usagedomain.TokenUsage) error {
	return a.failWithUsageSplit(ctx, err, midStream, u, nil)
}

func (a *attempt) failWithUsageSplit(ctx context.Context, err error, midStream bool, u usagedomain.TokenUsage, split *StreamSplit) error {
	err = a.redact(err)
	f := a.failure(ctx, err)
	var df domain.Failure
	if f.Class != domain.FailCanceled {
		df.SlowTTFT = errors.Is(err, errSlowTTFT)
		df.SendTimeout = errors.Is(err, errSendTimeout)
		df.HardTimeout = errors.Is(err, errFirstFrameTimeout)
		if errors.Is(err, errFileUnsupported) {
			df.Setup = domain.ReasonFileUnsupported
		}
		if privateNetwork(err) {
			f.Class, df.Setup = domain.FailUnavailable, domain.ReasonPrivateNetwork
		}
		if e := pathFailure(err, a.obs.Err()); e != nil {
			switch {
			case e.Reason == egress.ReasonCallerLost:
				df.CallerLost = true
			case e.Kind == egress.KindNotReady:
				f.Class, df.Path = domain.FailUnavailable, domain.ReasonMachineUnavailable
				df.InGrace = e.Reason == egress.ReasonDispatchTimeout && a.c.isAwaitingReconnect()
				df.GraceExpired = e.Reason == egress.ReasonMachineOffline
			default:
				df.Path = domain.ReasonRetriesExhausted
				df.ExecutorLost = e.Reason == egress.ReasonExecutorLost
			}
		}
	}
	return a.failAsSplit(ctx, err, f, df, midStream, u, split)
}

// pathFailure is the send failure among errs that was the location's, not
// the upstream's (egress.Reason.Path); nil for none. The body's error is
// looked at too: an SDK may not wrap it into the error it returns.
func pathFailure(errs ...error) *egress.Error {
	for _, err := range errs {
		var e *egress.Error
		if errors.As(err, &e) && e.Reason.Path() {
			return e
		}
	}
	return nil
}

// privateNetwork reports a send the egress policy refused because the
// address is on a private network.
func privateNetwork(err error) bool {
	var e *egress.Error
	return errors.As(err, &e) && e.Kind == egress.KindBlocked && e.Reason == egress.ReasonPrivateNetwork
}

// failClient fails an attempt whose client cannot be built: the channel's
// own config is at fault, which no retry changes, so the next channel is
// tried at once.
func (a *attempt) failClient(ctx context.Context, err error) error {
	err = a.redact(err)
	f := a.failure(ctx, err)
	if f.Class == domain.FailBadRequest {
		f.Class = domain.FailUnavailable
	}
	return a.failAs(ctx, err, f, domain.Failure{Setup: domain.ReasonModelCreateFailed}, false, usagedomain.TokenUsage{})
}

// failAs judges failure f of the attempt, with what df says beyond its
// class: a failure before any round trip is the request's own, which no
// channel changes; a call the user ended is a skip.
func (a *attempt) failAs(ctx context.Context, err error, f Failure, df domain.Failure, midStream bool,
	u usagedomain.TokenUsage) error {
	return a.failAsSplit(ctx, err, f, df, midStream, u, nil)
}

func (a *attempt) failAsSplit(ctx context.Context, err error, f Failure, df domain.Failure, midStream bool,
	u usagedomain.TokenUsage, split *StreamSplit) error {
	ended := a.ended()
	df.Skipped = df.Skipped || ended
	if df.Skipped {
		// Cancellation may cut off the body after an upstream rejection.
		// An ordinary 2xx response waiting for output is not an error.
		_, protocolErr := errors.AsType[*ProtocolError](err)
		df.FaultBeforeSkip = (f.Status >= 400 || protocolErr) && f.Class != domain.FailContextOverflow && f.Class != domain.FailCanceled
		f.Class = domain.FailInterrupted
	}
	if !df.Skipped && f.Class != domain.FailCanceled && a.linkRefused(err) {
		// A mixed request gives no evidence which link failed. Try images
		// inline first. Once only file links remain, the next attempt must
		// inline them or fail locally instead of resending the same link.
		if a.linked&imageLinks != 0 {
			if a.linked&fileLinks != 0 {
				a.c.media.refuseLinks(a.cand.Channel, mixedRefusal)
			}
			df.LinkRefused = true
		} else {
			a.c.media.refuseLinks(a.cand.Channel, fileLinks)
			err = fmt.Errorf("%w，上游无法读取附件链接", ErrFileUndeliverable)
			f.Message = err.Error()
		}
	}
	a.endInflight()
	outcome := "failed"
	switch {
	case f.Class == domain.FailCanceled:
		outcome = "canceled"
	case df.Skipped:
		outcome = "skipped"
	}
	a.c.r.opts.metrics.ObserveModelAttempt(string(a.cand.Format), string(a.cand.Location.Kind), a.mode, outcome, string(f.Class), a.attemptDuration())
	a.finishUsage(a.traceCtx(ctx), u, &f)
	a.endSpan(outcome, string(f.Class), f.Status, u, err)
	if f.Class == domain.FailCanceled {
		return err
	}
	df.Class = f.Class
	df.NonIdempotent = a.c.caps.OutputsImage()
	df.Sent = a.obs.Sent
	df.Local = df.Local || !isAttemptTimeout(err) && df.Setup == "" && !df.Skipped && !a.obs.Sent && a.obs.Err() == nil && a.obs.Status == 0
	return a.c.failedSplit(ctx, a.cand, df, &CallError{Class: f.Class, Kind: failureKind(df, err), Status: f.Status, MidStream: midStream, Err: err}, split, a.timingLogAttrs(a.c.r.opts.clock.Now()))
}

// timingLogAttrs formats per-stage transport timing fields for structured
// failure and slow-TTFT logs.
func (a *attempt) timingLogAttrs(now time.Time) []any {
	t := a.obs.Timing()
	start := t.StartAt
	if start.IsZero() {
		start = a.startedAt
	}
	elapsedMs := int64(-1)
	if !start.IsZero() {
		elapsedMs = max(now.Sub(start).Milliseconds(), 0)
	}
	connMs, wroteMs, headMs := int64(-1), int64(-1), int64(-1)
	switch {
	case t.RelayConnMs != nil:
		connMs = *t.RelayConnMs
	case !t.ConnAt.IsZero() && !start.IsZero():
		connMs = max(t.ConnAt.Sub(start).Milliseconds(), 0)
	}
	switch {
	case t.RelayWroteMs != nil:
		wroteMs = *t.RelayWroteMs
	case !t.WroteAt.IsZero() && !start.IsZero():
		wroteMs = max(t.WroteAt.Sub(start).Milliseconds(), 0)
	}
	switch {
	case t.RelayHeadMs != nil:
		headMs = *t.RelayHeadMs
	case !t.HeadAt.IsZero() && !start.IsZero():
		headMs = max(t.HeadAt.Sub(start).Milliseconds(), 0)
	}
	headSeen := t.HeadSeen || !t.HeadAt.IsZero() || t.RelayHeadMs != nil
	wroteSeen := !t.WroteAt.IsZero() || t.RelayWroteMs != nil
	phase := "setup"
	switch {
	case headSeen:
		phase = "head"
	case wroteSeen:
		phase = "wrote"
	case !t.ConnAt.IsZero() || t.RelayConnMs != nil:
		phase = "sending"
	case !start.IsZero():
		phase = "connecting"
	}
	attrs := []any{
		"req_bytes", t.ReqBytes,
		"phase", phase,
		"conn_ms", connMs,
		"wrote_ms", wroteMs,
		"head_ms", headMs,
		"elapsed_ms", elapsedMs,
		"conn_reused", t.ConnReused,
	}
	if t.WroteUnobserved && t.WroteAt.IsZero() && t.RelayWroteMs == nil {
		attrs = append(attrs, "wrote_unobserved", true)
	}
	return attrs
}

// failureKind picks the CallError Kind for a failed attempt: an undeliverable
// input image carries FailureImageUndeliverable, otherwise any path failure
// kind applies.
func failureKind(f domain.Failure, err error) runevent.FailureKind {
	var imgErr *ImageUndeliverable
	if errors.As(err, &imgErr) {
		return runevent.FailureImageUndeliverable
	}
	return pathKind(f)
}

// sendable asks a machine target's computer whether it can send now; the
// server always can. A stop during the question is the stop.
func sendable(ctx context.Context, s egress.Sender, t egress.Target) error {
	if t.Location != egress.LocationMachine {
		return nil
	}
	if err := s.Ready(ctx, t).Err(); err != nil {
		return cmp.Or(context.Cause(ctx), err)
	}
	return nil
}

// pathKind names a failed path the way a run's error does: the computer
// could not send, or lost the exchange.
func pathKind(f domain.Failure) runevent.FailureKind {
	switch f.Path {
	case "":
		return ""
	case domain.ReasonMachineUnavailable:
		return runevent.FailureMachineUnavailable
	}
	return runevent.FailureMachineDisconnected
}

func (a *attempt) failure(ctx context.Context, err error) Failure {
	class := domain.FailCanceled
	if ctx.Err() == nil {
		var pe *ProtocolError
		if errors.As(err, &pe) && pe.Class != "" {
			class = pe.Class
		} else {
			body := a.obs.ErrBody
			if a.obs.Status/100 == 2 {
				// A stream that broke after a 2xx head carries the upstream's
				// error event in err, not in a body (a Responses stream reports
				// context_length_exceeded so).
				body = []byte(err.Error())
			}
			class = domain.ClassifyHTTPFor(a.obs.Status, a.obs.RetryAfter, body, !a.obs.Sent, a.c.caps.OutputsImage())
			if isAttemptTimeout(err) {
				class = domain.FailUnavailable
			} else if !a.obs.Sent && a.obs.Err() == nil && a.obs.Status == 0 {
				// Failed before any round trip (media, SDK request building):
				// switching to another channel does not help.
				class = domain.FailBadRequest
			}
		}
	}
	msg := err.Error()
	if len(msg) > maxFailureMessage {
		msg = msg[:maxFailureMessage]
	}
	return Failure{Class: class, Status: a.obs.Status, Message: msg}
}

func (a *attempt) finish(ctx context.Context, u usagedomain.TokenUsage) {
	a.endInflight()
	dur := a.attemptDuration()
	a.c.r.opts.metrics.ObserveModelAttempt(string(a.cand.Format), string(a.cand.Location.Kind), a.mode, "succeeded", "", dur)
	a.finishUsage(a.traceCtx(ctx), u, nil)
	a.endSpan("succeeded", "", a.obs.Status, u, nil)
	ttftMs := a.ttftMs
	if a.mode != "stream" {
		d := max(dur.Milliseconds(), 0)
		ttftMs = &d
	}
	pub := a.public
	if pub.Channel == "" {
		pub = a.cand
	}
	modelKey := pub.ModelKey
	if modelKey == "" {
		modelKey = a.c.modelKey
	}
	a.c.r.opts.system.RecordSuccess(pub.Channel, modelKey, a.c.r.opts.clock.Now(), ttftMs)
}

func (m *candidateModel) Generate(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.Message, error) {
	a, err := m.open(ctx, input, false)
	if err != nil {
		return nil, err
	}
	defer func() {
		if a != nil {
			a.endSpan("canceled", string(domain.FailCanceled), a.obs.Status, usagedomain.TokenUsage{}, nil)
		}
	}()
	out, err := a.generate(ctx, opts)
	if fit := fitOutput(a, err); fit > 0 {
		if a, err = m.reopenFitted(ctx, a, err, usagedomain.TokenUsage{}, input, fit); err != nil {
			return nil, err
		}
		out, err = a.generate(ctx, opts)
	}
	if err != nil {
		cause := a.responseError(ctx, err)
		if a.c.caps.OutputsImage() {
			// The two limits of an image reply can end it together; the
			// failure names the one generate resolved the tie to.
			cause = a.beginTimeoutError(cause)
		}
		var billedErr *UsageError
		if errors.As(err, &billedErr) {
			return nil, a.failWithUsage(ctx, cause, false, partialUsage(billedErr.Usage))
		}
		return nil, a.fail(ctx, cause, false)
	}
	out = billed(out)
	out, split := extractStreamSplit(out)
	if class, serr := retryableSearchFailure(a.c.spec, out); serr != nil {
		serr = a.redact(serr)
		return nil, a.failAs(ctx, serr, Failure{Class: class, Status: a.obs.Status, Message: serr.Error()},
			domain.Failure{}, false, usageOf(out))
	}
	ended := a.ended()
	var keepUsage *schema.TokenUsage
	if out != nil && out.ResponseMeta != nil && out.ResponseMeta.Usage != nil {
		keepUsage = out.ResponseMeta.Usage
	}
	if a.c.servedOrSkipped(ctx, a.cand, a.public, a.startedAt, split, keepUsage, ended) {
		return nil, a.failAs(ctx, errSkipped, Failure{Class: domain.FailInterrupted, Message: errSkipped.Error()},
			domain.Failure{Skipped: true}, false, usageOf(out))
	}
	a.finish(ctx, usageOf(out))
	return out, nil
}

func usageOf(m *schema.Message) usagedomain.TokenUsage {
	if m == nil || m.ResponseMeta == nil {
		return usagedomain.TokenUsage{}
	}
	return usageFrom(m.ResponseMeta.Usage)
}

// generate bounds the reply by the per-request first-frame limit. An
// image-output reply is its first frame, so the channel's hard first-frame
// timeout bounds it too, as it bounds a streamed one, until the result is in
// hand; a tie between the two resolves as in begin.
func (a *attempt) generate(ctx context.Context, opts []einomodel.Option) (*schema.Message, error) {
	a.beginInflight("generate")
	defer a.endInflight()
	a.startedAt = a.c.r.opts.clock.Now()
	image := a.c.caps.OutputsImage()
	_, stop := a.startWaitTimers(image)
	a.untilResult(stop)
	out, err := a.client.Generate(a.watched, a.input, opts...)
	stop()
	cause := a.endedBy(ctx)
	if cause == nil {
		return out, err
	}
	if image {
		cause = a.beginTimeoutError(cause)
	}
	// The call was cancelled or timed out: that reason ends it, and a reply
	// that billed first, failed or whole, keeps its usage for the
	// settlement.
	var billedErr *UsageError
	switch {
	case errors.As(err, &billedErr):
		return out, &UsageError{Usage: billedErr.Usage, Err: cause}
	case err == nil && out != nil && out.ResponseMeta != nil && out.ResponseMeta.Usage != nil:
		return out, &UsageError{Usage: *out.ResponseMeta.Usage, Err: cause}
	}
	return out, cause
}
