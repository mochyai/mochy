package app

import (
	"context"
	"log/slog"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

// UsageLog is usage's Begin and Finish use cases. Begin checks the lease
// in its tx, admits a metered request against the owner's balance and
// opens the row before the request is sent; a lost or zero lease is an
// error. Finish takes no lease and charges the request. Both are
// idempotent per RequestID.
type UsageLog struct {
	Begin interface {
		Do(ctx context.Context, in usageapp.BeginInput) error
	}
	Finish interface {
		Do(ctx context.Context, in usageapp.FinishInput) error
	}
}

// usageBegin opens the attempt's row at the price its channel serves the
// upstream at, against the owner's balance there when it has one. The row
// records the thinking level the attempt sends.
func (a *attempt) usageBegin(lease kernel.LeaseRef) usageapp.BeginInput {
	s := a.c.spec
	pub := a.public
	if pub.Channel == "" {
		pub = a.cand
	}
	price, metered := a.c.r.opts.System.Terms(pub.Channel, pub.ModelKey, pub.Upstream, a.c.r.opts.Clock.Now())
	in := usageapp.BeginInput{RequestID: a.id, Lease: lease, Metered: metered, Attribution: usagedomain.Attribution{
		Owner: s.Owner, TreeID: s.Tree, BranchID: s.Branch,
		Lineage: usagedomain.Lineage{RunID: s.Run, RootRunID: s.Root, ParentRunID: s.Parent},
		Purpose: s.Purpose, CatalogModelID: string(a.c.model), ChannelID: string(pub.Channel),
		UpstreamModel: pub.Upstream, ThinkingLevel: a.cand.Thinking, Price: price}}
	if a.logicalID != "" {
		in.Attribution.LogicalID = a.logicalID
		in.Attribution.SourceAttempt = a.sequence
		in.Attribution.SourceID = a.sourceID
		in.Attribution.SourceModel = a.cand.Upstream
	}
	return in
}

// finishUsage closes the attempt's usage row and adds settled token counts to
// the router's metrics registry.
func (a *attempt) finishUsage(ctx context.Context, u usagedomain.TokenUsage, f *Failure) {
	a.c.r.opts.Metrics.AddModelTokens(string(a.cand.Format), u.Input, u.Output, u.Reasoning, u.CachedInput)
	a.c.r.finishUsage(ctx, a.id, u, f)
}

// finishUsage closes the attempt's row; f nil means the call succeeded. A
// failure records the tokens it reported, and usage is known when the call
// succeeded or reported any. A failed write is logged; the row stays open
// and is closed as interrupted when the attempt ends.
func (r *Router) finishUsage(ctx context.Context, id kernel.RequestID, u usagedomain.TokenUsage, f *Failure) {
	u.Known = f == nil || u != usagedomain.TokenUsage{}
	in := usageapp.FinishInput{RequestID: id, Usage: u}
	if f != nil {
		in.Failure = &usageapp.Failure{Cancelled: f.Class == domain.FailCanceled}
	}
	if err := r.usage.Finish.Do(context.WithoutCancel(ctx), in); err != nil {
		slog.WarnContext(ctx, "model: finish usage", "request", id, "err", err)
	}
}
