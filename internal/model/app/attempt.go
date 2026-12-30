package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/model/app/media"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

// maxFailureMessage bounds Failure.Message.
const maxFailureMessage = 512

// candidateModel is the wrapper of one Bound: every instance shares the
// round state, so which instance a caller invokes does not matter.
type candidateModel struct {
	c     *call
	tools []*llm.ToolInfo
}

func (m *candidateModel) WithTools(tools []*llm.ToolInfo) (llm.ToolCallingChatModel, error) {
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
	client llm.ToolCallingChatModel
	input  []*llm.Message
	linked media.LinkKinds // attachment links projected into this request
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
func (m *candidateModel) open(ctx context.Context, input []*llm.Message, streaming bool) (*attempt, error) {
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
func (m *candidateModel) start(ctx context.Context, cand domain.Candidate, input []*llm.Message, maxOutput int, mode string) (opened *attempt, startErr error) {
	c := m.c
	r := c.r
	c.mu.Lock()
	c.tries++
	tryNo := c.tries
	c.mu.Unlock()
	a := &attempt{public: c.publicCandidate(cand), c: c, cand: cand, id: kernel.RequestID(control.MintID("req")), obs: new(egress.Observation), maxOutput: maxOutput, mode: mode}
	ctx, a.span = r.opts.Tracer.Start(ctx, "model.attempt "+string(cand.Format), obs.SpanKindClient,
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
	system := r.opts.System
	if a.public.Channel != cand.Channel {
		system, a.sourceID = system.GroupSource(a.public.Channel, cand.Channel)
		creds = system
		if a.sourceID != "" {
			a.span.SetAttrs(obs.String("mochy.model.source", a.sourceID))
		}
		if c.logicalID == "" {
			c.logicalID = control.MintID("group")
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
	if r.opts.System.HasChannel(a.public.Channel) {
		allowed, err := r.opts.System.Allows(a.watched, c.spec.Owner, string(a.public.Channel))
		if err != nil {
			if ctx.Err() != nil {
				return nil, err
			}
			return nil, a.setupFailed(ctx, domain.Failure{Class: domain.FailUnavailable, Infra: true}, &CallError{Class: domain.FailUnavailable, Err: err})
		}
		if !allowed {
			return nil, a.setupFailed(ctx, domain.Failure{Class: domain.FailUnavailable, Setup: domain.ReasonChannelUnavailable},
				&CallError{Class: domain.FailUnavailable, Err: errChannelHidden})
		}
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
	t := control.TargetOf(cand.Location, c.spec.Owner, nil)
	if !domain.MayReleaseKey(cand, control.SendFrom(t)) {
		return nil, control.ErrKeyRelease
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
	prepareStart := c.r.opts.Clock.Now()
	if a.input, a.linked, err = c.media.Prepare(a.watched, c.mediaCtx(), cand, input); err != nil {
		return nil, a.fail(ctx, a.responseError(ctx, err), false)
	}
	// Media reading/fitting is local work before any upstream request is sent;
	// exclude it from an aggregate channel's outer first-frame timer so large
	// images never trigger SlowTTFT or failover.
	if c.inner != nil {
		if prepareDur := c.r.opts.Clock.Now().Sub(prepareStart); prepareDur > 0 {
			c.mu.Lock()
			c.innerStarted = c.innerStarted.Add(prepareDur)
			c.mu.Unlock()
		}
	}
	rt := egress.RoundTripper(r.sender, t, egress.RequestTemplate{ID: a.id, BaseURL: egress.RedactURL(cand.BaseURL), Bound: cand.Bound(), Attempt: a.egressAttempt(),
		Auth: egress.Auth{Header: slot.Header, Prefix: slot.Prefix, Value: key}, Slot: slot, Header: header}, a.obs)
	rt = control.WithHeader(rt, control.ChannelHeader(cand.ChannelBaseURL, r.opts.Site))
	rt = system.Transport(rt, cand.Channel, c.spec.Owner)
	var fetchImage func(context.Context, string) ([]byte, string, error)
	if t.Location == egress.LocationServer {
		fetchImage = func(dctx context.Context, rawURL string) ([]byte, string, error) {
			a.resultInHand()
			return egress.DownloadPublicImage(dctx, r.sender, rawURL)
		}
	}
	cfg := ModelConfig{BaseURL: cand.BaseURL, Endpoint: cand.Endpoint, Upstream: cand.Upstream, Params: cand.Params,
		Thinking: cand.Thinking, Family: cand.Family, CustomThinking: cand.CustomThinking, Origin: a.origin(),
		UserID:    system.UserID(c.spec.Owner),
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
func ServedUpstream(m *llm.Message) string {
	_, up, _ := strings.Cut(msg.OriginOf(m), "/")
	return up
}

func (m *candidateModel) Generate(ctx context.Context, input []*llm.Message, opts ...llm.ModelOption) (*llm.Message, error) {
	a, err := m.open(ctx, input, false)
	if err != nil {
		return nil, err
	}
	defer func() {
		if a != nil {
			a.ended()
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
			u := partialUsage(billedErr.Usage)
			u.Searches = billedErr.Searches
			return nil, a.failWithUsage(ctx, cause, false, u)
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
	var keepUsage *llm.TokenUsage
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

func searchQueriesOf(m *llm.Message) int64 {
	if m == nil {
		return 0
	}
	if found, ok := m.Extra[SearchFoundExtra].(SearchFound); ok && found.Queries > 0 {
		return int64(found.Queries)
	}
	return 0
}

func usageOf(m *llm.Message) usagedomain.TokenUsage {
	if m == nil {
		return usagedomain.TokenUsage{}
	}
	var u usagedomain.TokenUsage
	if m.ResponseMeta != nil {
		u = usageFrom(m.ResponseMeta.Usage)
	}
	u.Searches = searchQueriesOf(m)
	return u
}

// generate bounds the reply by the per-request first-frame limit. An
// image-output reply is its first frame, so the channel's hard first-frame
// timeout bounds it too, as it bounds a streamed one, until the result is in
// hand; a tie between the two resolves as in begin.
func (a *attempt) generate(ctx context.Context, opts []llm.ModelOption) (*llm.Message, error) {
	a.beginInflight("generate")
	defer a.endInflight()
	a.startedAt = a.c.r.opts.Clock.Now()
	image := a.c.caps.OutputsImage()
	_, stop := a.startWaitTimers(image)
	defer stop()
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
	searches := searchQueriesOf(out)
	switch {
	case errors.As(err, &billedErr):
		return out, &UsageError{Usage: billedErr.Usage, Searches: max(billedErr.Searches, searches), Err: cause}
	case err == nil && out != nil && ((out.ResponseMeta != nil && out.ResponseMeta.Usage != nil) || searches > 0):
		var tok llm.TokenUsage
		if out.ResponseMeta != nil && out.ResponseMeta.Usage != nil {
			tok = *out.ResponseMeta.Usage
		}
		return out, &UsageError{Usage: tok, Searches: searches, Err: cause}
	}
	return out, cause
}
