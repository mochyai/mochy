package control

import (
	"context"
	"errors"
	"time"

	machineapp "github.com/mochyai/mochy/internal/machine/app"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/obs"
)

// ErrInvalid: a request the old compat contract answers with 400 (missing
// id or name, a reorder that is not the owner's exact set). Domain
// validation errors wrap it where app reports them.
var ErrInvalid = errors.New("model: invalid request")

// Option configures Catalog, Channels, Router and Settings; every option
// is additive and the zero configuration is the default behaviour.
type Option func(*options)

type options struct {
	defaults  *Defaults
	system    *SystemChannels
	refresher BundleRefresher
	bundles   *domain.BundleStore
	catalog   *Catalog
	site      string
	clock     kernel.Clock
	policy    domain.RetryPolicy
	backoff   func(attempt int) time.Duration
	metrics   *obs.Metrics
	tracer    *obs.Tracer
}

// Config holds the collected Option values for cross-subpackage callers
// (such as root model/app Router).
type Config struct {
	Defaults  *Defaults
	System    *SystemChannels
	Refresher BundleRefresher
	Bundles   *domain.BundleStore
	Catalog   *Catalog
	Site      string
	Clock     kernel.Clock
	Policy    domain.RetryPolicy
	Backoff   func(attempt int) time.Duration
	Metrics   *obs.Metrics
	Tracer    *obs.Tracer
}

// Bundle returns the current model bundle snapshot.
func (c Config) Bundle() domain.ModelBundle { return c.Bundles.Current() }

// Collect applies opts onto defaults and returns the resulting Config.
func Collect(opts []Option) Config {
	o := collect(opts)
	return Config{
		Defaults:  o.defaults,
		System:    o.system,
		Refresher: o.refresher,
		Bundles:   o.bundles,
		Catalog:   o.catalog,
		Site:      o.site,
		Clock:     o.clock,
		Policy:    o.policy,
		Backoff:   o.backoff,
		Metrics:   o.metrics,
		Tracer:    o.tracer,
	}
}

func (o options) bundle() domain.ModelBundle { return o.bundles.Current() }

func collect(opts []Option) options {
	o := options{clock: wallclock.Clock{}, policy: domain.DefaultRetryPolicy(), system: &SystemChannels{}}
	for _, f := range opts {
		f(&o)
	}
	return o
}

// WithClock is the clock the Router waits out retries and judges channel
// health and cache warmth by; the wall clock by default.
func WithClock(c kernel.Clock) Option { return func(o *options) { o.clock = c } }

// WithBackoff replaces the wait before each retry of a model call
// (domain.Backoff); a test harness uses it to retry at once.
func WithBackoff(f func(attempt int) time.Duration) Option { return func(o *options) { o.backoff = f } }

// WithDefaults materialises the deployment defaults for an owner on the
// owner's first catalog or channel read and resolves an empty model to the
// deployment default model.
func WithDefaults(d *Defaults) Option { return func(o *options) { o.defaults = d } }

// BundleRefresher refreshes the in-memory built-in model bundle on demand
// (for example, when an owner resets their catalog). Implementations are
// best-effort and leave the active bundle untouched on failure.
type BundleRefresher interface {
	Refresh(ctx context.Context)
}

// WithBundleRefresher attaches an on-demand model bundle refresher.
func WithBundleRefresher(r BundleRefresher) Option {
	return func(o *options) { o.refresher = r }
}

// WithBundleStore attaches the stack's live ModelBundle store. When unset or
// nil, callers read domain.EmbeddedModelBundle().
func WithBundleStore(s *domain.BundleStore) Option {
	return func(o *options) { o.bundles = s }
}

// WithSystem serves the deployment's channels to every owner: routing
// merges them into each model they list, and the channel order places
// them; without it there are none.
func WithSystem(s *SystemChannels) Option { return func(o *options) { o.system = s } }

// WithCatalog gives Settings read access to the owner's model catalog so
// UpdateOwnerSettings validates and canonicalizes default_image_model.
func WithCatalog(c *Catalog) Option { return func(o *options) { o.catalog = c } }

// Machines is machine's status service: a machine the owner does not own
// is its ErrNotOwner, an unknown one its ErrNotFound.
type Machines interface {
	GetStatus(ctx context.Context, owner kernel.OwnerID, id kernel.MachineID) (machinedomain.StatusView, error)
}

// machineOnline reports whether the owner's machine id is online; a
// machine that is not the owner's, or is revoked, is ErrNotFound.
func machineOnline(ctx context.Context, m Machines, owner kernel.OwnerID, id kernel.MachineID) (bool, error) {
	v, err := m.GetStatus(ctx, owner, id)
	if errors.Is(err, machinedomain.ErrNotOwner) || errors.Is(err, machineapp.ErrNotFound) ||
		(err == nil && v.Presence == machinedomain.PresenceRevoked) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, err
	}
	return v.Presence == machinedomain.PresenceOnline, nil
}

// WithSiteURL is this deployment's site address, which a known channel's
// headers may carry (such as HTTP-Referer); without it such a header is not sent.
func WithSiteURL(u string) Option { return func(o *options) { o.site = u } }

// ensure materialises the owner's defaults; it is a no-op without
// defaults or for the System scope.
func (o options) ensure(ctx context.Context, owner kernel.OwnerID) error {
	if o.defaults == nil || owner == "" {
		return nil
	}
	return o.defaults.Ensure(ctx, owner)
}

func WithRetryPolicy(p domain.RetryPolicy) Option { return func(o *options) { o.policy = p } }

// WithMetrics attaches the metrics registry used to record model routing,
// attempt, TTFT, failover, and token metrics.
func WithMetrics(m *obs.Metrics) Option { return func(o *options) { o.metrics = m } }

// WithTracer attaches the tracer used to record client spans for upstream
// model attempts.
func WithTracer(t *obs.Tracer) Option { return func(o *options) { o.tracer = t } }
