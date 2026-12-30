package app

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
)

// Router resolves routes for RoutePreview and turns a CallSpec into a
// Bound model for Bind. live holds the calls of this process by branch,
// for SwitchNow.
type Router struct {
	routes    RouteSource
	states    RouteRepo
	sender    egress.Sender
	models    ChatModels
	creds     CredentialSource
	images    Images
	usage     UsageLog
	publicURL bool
	opts      control.Config
	live      liveCalls
}

// NewRouter: publicURLReachable says whether upstreams can fetch this
// deployment's signed URLs; it is fixed per deployment (D-model-app-14).
func NewRouter(routes RouteSource, states RouteRepo, sender egress.Sender, models ChatModels, creds CredentialSource,
	images Images, usage UsageLog, publicURLReachable bool, opts ...Option) *Router {
	return &Router{routes: routes, states: states, sender: sender, models: models, creds: creds, images: images,
		usage: usage, publicURL: publicURLReachable, opts: control.Collect(opts...)}
}

// resolve loads the route inputs, asks Ready once per distinct location
// and resolves the candidates. An empty model is the deployment default model
// when defaults are configured; the model resolved is returned. search picks
// each binding's first allowed format that has a built-in web search.
func (r *Router) resolve(ctx context.Context, owner kernel.OwnerID, model domain.ModelID, branch kernel.BranchID,
	want kernel.ThinkingLevel, search bool) (domain.Route, RouteInputs, domain.ModelID, domain.ModelBundle, ChannelAccess, error) {
	bundle := r.opts.Bundle()
	var acc ChannelAccess
	var hasAcc bool
	if model == "" && r.opts.Defaults != nil {
		if r.opts.System.ModelGated() && r.opts.System.IsOfficialOnly(r.opts.Defaults.DefaultModelKey()) {
			var err error
			if acc, err = r.opts.System.Access(ctx, owner); err != nil {
				return domain.Route{}, RouteInputs{}, model, bundle, ChannelAccess{}, err
			}
			hasAcc = true
		}
		var err error
		if model, err = r.opts.Defaults.DefaultModelFor(ctx, owner, r.opts.System, acc); err != nil {
			return domain.Route{}, RouteInputs{}, model, bundle, ChannelAccess{}, err
		}
	}
	in, err := r.routes.Load(ctx, owner, model, branch)
	if err != nil {
		return domain.Route{}, in, model, bundle, ChannelAccess{}, err
	}
	needAccess := (in.Model != nil && r.opts.System.InvolvesModel(in.Model.ClientKey())) ||
		(in.Route != nil && (r.opts.System.HasChannel(in.Route.Channel.ID) ||
			(in.Route.Stopped != nil && r.opts.System.HasChannel(in.Route.Stopped.Channel.ID))))
	if needAccess && !hasAcc {
		if acc, err = r.opts.System.Access(ctx, owner); err != nil {
			return domain.Route{}, in, model, bundle, ChannelAccess{}, err
		}
	}
	if in.Model != nil && !r.opts.System.ModelVisibleOf(acc, in.Model.ClientKey(), in.Model.Personal()) {
		return domain.Route{}, in, model, bundle, acc, ErrNotFound
	}
	system, chans := r.opts.System.BindingsAllowed(in.Model.ClientKey(), acc)
	if len(chans) > 0 && in.Channels == nil {
		in.Channels = map[domain.ChannelID]*domain.Channel{}
	}
	for id, c := range chans {
		in.Channels[id] = c
	}
	ready := map[domain.Location]domain.Readiness{}
	for _, b := range append(in.Model.Bindings(), system...) {
		loc := domain.Location{Kind: egress.LocationServer}
		if c := in.Channels[b.Channel]; c != nil {
			loc = c.Location()
		} else if !r.opts.System.HasChannel(b.Channel) {
			continue
		}
		if _, done := ready[loc]; done {
			continue
		}
		if ready[loc], err = r.readiness(ctx, owner, loc); err != nil {
			return domain.Route{}, in, model, bundle, acc, err
		}
	}
	groups := r.opts.System.ResolveGroups(bundle, in.Model, system, ready, owner, want, search, in.RoutingPolicy, r.opts.Clock.Now())
	var route domain.Route
	if search {
		route, err = domain.ResolveSearchWithGroups(bundle, in.Model, in.Channels, in.Order, system, ready, owner, want, groups, in.RoutingPolicy)
	} else {
		route, err = domain.ResolveWithGroups(bundle, in.Model, in.Channels, in.Order, system, ready, owner, want, groups, in.RoutingPolicy)
	}
	return route, in, model, bundle, acc, err
}

// readiness is the location's verdict for both previews and calls. A browser
// channel asks sender.Ready (not ready when browser execution is disabled or
// the owner has no active browser executor lease); a machine channel with no
// computer chosen is skipped, and bound machine channels ask sender.Ready.
func (r *Router) readiness(ctx context.Context, owner kernel.OwnerID, loc domain.Location) (domain.Readiness, error) {
	if loc.Unbound() {
		return domain.Readiness{Skip: domain.SkipMachineUnavailable}, nil
	}
	v := r.sender.Ready(ctx, control.TargetOf(loc, owner, nil))
	if ctx.Err() != nil {
		return domain.Readiness{}, context.Cause(ctx)
	}
	switch {
	case v.OK:
		return domain.Readiness{Ready: true}, nil
	case loc.Kind == egress.LocationBrowser:
		return domain.Readiness{Reason: string(v.Reason), Skip: domain.SkipClientUnavailable}, nil
	case loc.Kind == egress.LocationMachine:
		return domain.Readiness{Reason: string(v.Reason), Skip: domain.SkipMachineUnavailable}, nil
	}
	return domain.Readiness{Reason: string(v.Reason)}, nil
}

// PreviewCandidate is a candidate without its credential.
type PreviewCandidate struct {
	Channel  domain.ChannelID
	Upstream string
	Format   domain.Format
	Location domain.Location
}

// PreviewHop is one binding in try order with its channel's name and
// client key, usable or with the reason it is not.
type PreviewHop struct {
	Channel           domain.ChannelID
	Key               string
	Name              string
	Upstream          string
	Location          domain.Location
	Available         bool
	Reason            domain.SkipReason
	Sticky            bool
	StickyExpiresInMs int64
}

type Preview struct {
	Candidates []PreviewCandidate
	Skipped    []domain.Skipped
	Hops       []PreviewHop
	Thinking   kernel.ThinkingLevel
}

func hopsOf(hs []domain.Hop) []PreviewHop {
	out := make([]PreviewHop, len(hs))
	for i, h := range hs {
		out[i] = PreviewHop{Key: h.Key, Name: h.Name, Channel: h.Channel, Upstream: h.Upstream, Location: h.Location,
			Available: h.Available, Reason: h.Reason}
	}
	return out
}

func stickyExpiresInMs(d time.Duration) int64 {
	if d <= 0 {
		return 0
	}
	return int64((d + time.Millisecond - 1) / time.Millisecond)
}

// promotePreview moves the at-th available hop (and candidate[at]) to the
// front of the preview and marks whether it was selected by cache stickiness.
func promotePreview(p *Preview, at int, sticky bool, stickyRemaining time.Duration) {
	avail := -1
	hopIdx := -1
	for i := range p.Hops {
		if !p.Hops[i].Available {
			continue
		}
		avail++
		if avail == at {
			hopIdx = i
			break
		}
	}
	if hopIdx < 0 {
		return
	}
	p.Hops[hopIdx].Sticky = sticky
	if sticky {
		p.Hops[hopIdx].StickyExpiresInMs = stickyExpiresInMs(stickyRemaining)
	}
	chosenHop := p.Hops[hopIdx]
	copy(p.Hops[1:hopIdx+1], p.Hops[0:hopIdx])
	p.Hops[0] = chosenHop

	if at < len(p.Candidates) {
		chosenCand := p.Candidates[at]
		copy(p.Candidates[1:at+1], p.Candidates[0:at])
		p.Candidates[0] = chosenCand
	}
}

// Preview shows the candidates from the top, where a call's chain starts.
// When branch is non-empty, it reflects that branch's active cache stickiness
// or manual channel selection. When every channel is skipped it returns the
// skipped list, not ErrNoReadyCandidate.
func (r *Router) Preview(ctx context.Context, owner kernel.OwnerID, model domain.ModelID,
	branch kernel.BranchID, thinking kernel.ThinkingLevel) (Preview, error) {
	route, in, resolvedModel, bundle, _, err := r.resolve(ctx, owner, model, branch, thinking, false)
	var nr *domain.NoReadyError
	if errors.As(err, &nr) {
		t := domain.ResolveThinking(thinking, in.Model.Thinking(bundle))
		return Preview{Skipped: nr.Skipped, Hops: hopsOf(nr.Hops), Thinking: t}, nil
	}
	if err != nil {
		return Preview{}, err
	}
	p := Preview{Skipped: route.Skipped, Hops: hopsOf(route.Hops), Thinking: route.Thinking}
	for _, c := range route.Candidates {
		p.Candidates = append(p.Candidates, PreviewCandidate{Channel: c.Channel, Upstream: c.Upstream,
			Format: c.Format, Location: c.Location})
	}
	if branch != "" && len(route.Candidates) > 0 && in.Route != nil {
		st, serr := domain.StartChain(route.Candidates, in.Route, domain.Caller{
			Model:  resolvedModel,
			Manual: in.Manual,
			Now:    r.opts.Clock.Now(),
		})
		if serr == nil && st.At > 0 {
			promotePreview(&p, st.At, st.Sticky, st.StickyRemaining)
		}
	}
	return p, nil
}

// SaveRouteIn persists a branch's route state inside the caller's transaction
// so a round commit and its routing decision land atomically.
func (r *Router) SaveRouteIn(ctx context.Context, tx store.Tx, owner kernel.OwnerID, branch kernel.BranchID, s domain.RouteState) error {
	if branch == "" || s.Run == "" {
		slog.WarnContext(ctx, "model: skipping SaveRouteIn with empty branch or run", "branch", branch, "run", s.Run)
		return nil
	}
	return r.states.SaveRouteIn(ctx, tx, owner, branch, s)
}

// ForgetBranchesIn deletes the channel chains of bs inside the caller's
// transaction: the chains of purged branches go with them.
func (r *Router) ForgetBranchesIn(ctx context.Context, tx store.Tx, bs []kernel.BranchID) error {
	return r.states.ForgetBranchesIn(ctx, tx, bs)
}

// PendingStop returns the deferred channel stop recorded for run on branch, or
// nil when none is pending.
func (r *Router) PendingStop(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, run kernel.RunID) (*CallError, error) {
	if branch == "" || run == "" {
		return nil, nil
	}
	s, _, err := r.states.Route(ctx, owner, branch)
	if err != nil || s == nil || s.Run != run || s.Stopped == nil {
		return nil, err
	}
	if r.opts.System.HasChannel(s.Stopped.Channel.ID) {
		allowed, err := r.opts.System.Allows(ctx, owner, string(s.Stopped.Channel.ID))
		if err != nil {
			return nil, err
		}
		if !allowed {
			return noChannel(domain.ErrNoReadyCandidate), nil
		}
	}
	return routeStopToCallError(s.Stopped), nil
}
