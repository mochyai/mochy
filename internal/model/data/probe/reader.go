package probe

import (
	"context"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

// catalogTTL is how long a preset's public enrichment catalog is reused: it is
// shared across users and keyed by catalog URL.
const catalogTTL = 10 * time.Minute

type cachedCatalog struct {
	entries map[string]catalogEntry
	at      time.Time
}

// Reader implements app.ChannelReader over an egress.Sender.
type Reader struct {
	sender egress.Sender
	clock  kernel.Clock

	mu       sync.Mutex
	catalogs map[string]cachedCatalog
	statuses map[statusKey]statusEntry
}

var _ app.ChannelReader = (*Reader)(nil)

// NewReader reads through s; clock ages the cached public catalog.
func NewReader(s egress.Sender, clock kernel.Clock) *Reader {
	return &Reader{sender: s, clock: clock}
}

// Probe reads c's model list, the key check, the balance and (for custom
// drafts) supported request protocols.
func (r *Reader) Probe(ctx context.Context, c app.ProbeChannel) domain.ProbeResult {
	var (
		wg              sync.WaitGroup
		models          []domain.ChannelModel
		list, chk, bal  result
		balance         *domain.ChannelBalance
		hasList, hasBal bool
		keyed           = c.Key.Reveal() != ""
		hasChk          = keyed && c.HasPreset && c.Preset.Check != ""
		initKind        = listKind(c)
		initBase        = listBase(c, initKind)
	)
	if initKind != domain.ListNone {
		hasList = true
		wg.Go(func() { models, list = r.models(ctx, c, initKind) })
	}
	if hasChk {
		base := c.Channel.BaseURL()
		wg.Go(func() {
			chk = r.get(ctx, c, request{url: join(base, c.Preset.Check), auth: bearer(c.Key), bound: base, keyed: true})
		})
	}
	if keyed && c.HasPreset && c.Preset.BalancePath != "" && balanceSchemas[c.Preset.BalanceSchema] != nil {
		hasBal = true
		wg.Go(func() { balance, bal = r.balance(ctx, c) })
	}
	wg.Wait()

	buildOut := func() domain.ProbeResult {
		out := domain.ProbeResult{Auth: domain.AuthUnknown, Models: []domain.ChannelModel{}, Balance: balance}
		var all []domain.ProbeOutcome
		if hasList {
			all = append(all, list.ProbeOutcome)
			out.ModelsError = list.Err
			if models != nil {
				out.Models = models
			}
		}
		if hasChk {
			all = append(all, chk.ProbeOutcome)
		}
		if hasBal {
			all = append(all, bal.ProbeOutcome)
		}
		out.Auth, out.Error = domain.JudgeProbe(all)
		return out
	}

	out := buildOut()
	probeBal := keyed && !c.HasPreset && mayProbeRelayBalance(out.Auth, hasList, list)
	probeFmt := c.DetectFormats && mayProbeRelayFormats(out.Auth, hasList, list)
	if probeBal || probeFmt {
		var (
			postWG            sync.WaitGroup
			detectedFormats   []domain.Format
			detectedEndpoints domain.Endpoints
		)
		if probeBal {
			postWG.Go(func() {
				out.Balance, out.BalanceAdapter = r.probeRelayBalance(ctx, c, list.header, out.Auth == domain.AuthOK)
			})
		}
		if probeFmt {
			postWG.Go(func() {
				detectedFormats, detectedEndpoints = r.probeRelayFormats(ctx, c)
			})
		}
		postWG.Wait()

		// If initial model-list read did not succeed and protocol detection found a
		// different native list kind or sub-base URL, fetch that native list once
		// inside this Probe call instead of making the client issue a second probe.
		if len(detectedFormats) > 0 && (!hasList || !list.OK) {
			if updated, ok := channelWithDetected(c, detectedFormats, detectedEndpoints); ok {
				nextKind := listKind(updated)
				nextBase := listBase(updated, nextKind)
				if nextKind != domain.ListNone && (nextKind != initKind || nextBase != initBase) {
					hasList = true
					models, list = r.models(ctx, updated, nextKind)
					balOut, adapterOut := out.Balance, out.BalanceAdapter
					out = buildOut()
					out.Balance, out.BalanceAdapter = balOut, adapterOut
				}
			}
		}
		if out.Auth != domain.AuthInvalid && len(detectedFormats) > 0 {
			out.DetectedFormats = detectedFormats
			out.DetectedEndpoints = detectedEndpoints
		}
	}
	return out
}

// listBase is the resolved base URL that r.models uses for kind.
func listBase(c app.ProbeChannel, kind string) string {
	switch kind {
	case domain.ListAnthropic:
		return baseFor(c.Channel, domain.FormatAnthropic)
	case domain.ListGemini:
		return baseFor(c.Channel, domain.FormatGoogle)
	default:
		return baseFor(c.Channel, openAIFormats...)
	}
}

// listJudgesKey reports whether c's model list tells whether its key
// works: not when the list is public (openrouter format list), nor when the
// channel defines an explicit key check path.
func listJudgesKey(c app.ProbeChannel, kind string) bool {
	return kind != domain.ListOpenRouter && (!c.HasPreset || c.Preset.Check == "")
}

// listKind is how c's models are read: its preset's model_list, else its
// primary format's default list kind.
func listKind(c app.ProbeChannel) string {
	if c.HasPreset {
		return c.Preset.ModelList
	}
	if fs := c.Channel.Formats(); len(fs) > 0 {
		if k := domain.TraitsOf(fs[0]).ModelList; k != "" {
			return k
		}
	}
	return domain.ListOpenAI
}

// baseFor is the base URL c sends the first of formats it lists to; its
// own base URL when it lists none of them or sends that one to a full
// endpoint.
func baseFor(c *domain.Channel, formats ...domain.Format) string {
	listed := c.Formats()
	for _, f := range formats {
		if slices.Contains(listed, f) {
			base, _ := c.Address(f)
			return base
		}
	}
	return c.BaseURL()
}

// origin is u's scheme and host.
func origin(u string) string {
	parsed, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host
}
