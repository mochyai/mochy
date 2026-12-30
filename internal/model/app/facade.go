package app

import (
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/model/app/media"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/obs"
)

// Re-exported control-plane types, constants, errors, and constructors.
// Every type uses a Go type alias so downstream callers see identical types.
type (
	// Ports & options
	ChannelRepo      = control.ChannelRepo
	SealedKey        = control.SealedKey
	CatalogRepo      = control.CatalogRepo
	RouteSource      = control.RouteSource
	RouteInputs      = control.RouteInputs
	RouteRepo        = control.RouteRepo
	SwitchHint       = control.SwitchHint
	ListingQuery     = control.ListingQuery
	ModelEntry       = control.ModelEntry
	CredentialSource = control.CredentialSource
	CredentialSealer = control.CredentialSealer
	Failure          = control.Failure
	Capabilities     = control.Capabilities
	Option           = control.Option
	BundleRefresher  = control.BundleRefresher
	Machines         = control.Machines

	// Control-plane services and inputs/views
	Deployment                = control.Deployment
	DefaultProvider           = control.DefaultProvider
	ModelView                 = control.ModelView
	Catalog                   = control.Catalog
	CreateModelInput          = control.CreateModelInput
	UpdateModelInput          = control.UpdateModelInput
	ChannelView               = control.ChannelView
	Key                       = control.Key
	Channels                  = control.Channels
	CreateChannelInput        = control.CreateChannelInput
	Endpoint                  = control.Endpoint
	UpdateChannelInput        = control.UpdateChannelInput
	Credentials               = control.Credentials
	MeteredChannels           = control.MeteredChannels
	ManualCredit              = control.ManualCredit
	DeploymentDefaults        = control.DeploymentDefaults
	DefaultModel              = control.DefaultModel
	Seed                      = control.Seed
	DefaultsRepo              = control.DefaultsRepo
	Defaults                  = control.Defaults
	ImageModelFailureKind     = control.ImageModelFailureKind
	ImageModelResolution      = control.ImageModelResolution
	KeyringReport             = control.KeyringReport
	KeyringCheck              = control.KeyringCheck
	ProbeChannel              = control.ProbeChannel
	ChannelReader             = control.ChannelReader
	ProbeTarget               = control.ProbeTarget
	ProbeDraft                = control.ProbeDraft
	Probe                     = control.Probe
	SettingsRepo              = control.SettingsRepo
	OwnerSettings             = control.OwnerSettings
	OwnerSettingsPatch        = control.OwnerSettingsPatch
	ChannelModelBinding       = control.ChannelModelBinding
	Settings                  = control.Settings
	BindingSide               = control.BindingSide
	BindingEdit               = control.BindingEdit
	SystemChannel             = control.SystemChannel
	SystemListing             = control.SystemListing
	Price                     = control.Price
	PriceTier                 = control.PriceTier
	PriceAt                   = control.PriceAt
	SourceOrderAt             = control.SourceOrderAt
	ListingPolicy             = control.ListingPolicy
	DeploymentListing         = control.DeploymentListing
	SystemChannels            = control.SystemChannels
	ChannelAccess             = control.ChannelAccess
	ChannelGate               = control.ChannelGate
	OfficialModelPrice        = control.OfficialModelPrice
	OfficialModel             = control.OfficialModel
	OfficialChannel           = control.OfficialChannel
	OfficialModelHealthBucket = control.OfficialModelHealthBucket
	OfficialModelHealth       = control.OfficialModelHealth

	// Media projection types & ports
	Images                   = media.Images
	ImageUndeliverableReason = media.ImageUndeliverableReason
	ImageUndeliverable       = media.ImageUndeliverable
)

const (
	ImageFailureNone            = control.ImageFailureNone
	ImageFailureCallNotFound    = control.ImageFailureCallNotFound
	ImageFailureCallNotImage    = control.ImageFailureCallNotImage
	ImageFailureCallUnavailable = control.ImageFailureCallUnavailable
	ImageFailureRunNotFound     = control.ImageFailureRunNotFound
	ImageFailureRunNotImage     = control.ImageFailureRunNotImage
	ImageFailureNoneAvailable   = control.ImageFailureNoneAvailable
	ProbeTimeout                = control.ProbeTimeout
	SystemKeyPrefix             = control.SystemKeyPrefix

	ImageReasonTooLarge       = media.ImageReasonTooLarge
	ImageReasonPixelsTooLarge = media.ImageReasonPixelsTooLarge
	ImageReasonDecodeFailed   = media.ImageReasonDecodeFailed
	ImageReasonIncompressible = media.ImageReasonIncompressible
	ImageReasonNotFound       = media.ImageReasonNotFound
	ImageReasonForbidden      = media.ImageReasonForbidden
	ImageReasonReadFailed     = media.ImageReasonReadFailed
)

var (
	ErrNotFound                = control.ErrNotFound
	ErrConflict                = control.ErrConflict
	ErrInvalid                 = control.ErrInvalid
	ErrCredentialNotFound      = control.ErrCredentialNotFound
	ErrCredentialUndecryptable = control.ErrCredentialUndecryptable
	ErrUnsupportedRef          = control.ErrUnsupportedRef
	ErrKeyringMismatch         = control.ErrKeyringMismatch
	ErrFileUndeliverable       = media.ErrFileUndeliverable
)

func NewDeployment(defaultModel string, catalog []DefaultModel, providers []DefaultProvider, channels []SystemChannel) Deployment {
	return control.NewDeployment(defaultModel, catalog, providers, channels)
}

func ParseConfigFormat(s string) (domain.Format, error) { return control.ParseConfigFormat(s) }

func NewCatalog(models CatalogRepo, channels ChannelRepo, listing ListingQuery, opts ...Option) *Catalog {
	return control.NewCatalog(models, channels, listing, opts...)
}

func UndeclaredCaps(key string, contextWindow int) domain.Capabilities {
	return control.UndeclaredCaps(key, contextWindow)
}

func FindModel(entries []ModelEntry, ref string) *ModelEntry { return control.FindModel(entries, ref) }

func NewChannels(repo ChannelRepo, sealer CredentialSealer, machines Machines, opts ...Option) *Channels {
	return control.NewChannels(repo, sealer, machines, opts...)
}

func NewCredentials(sealed, env, deploy CredentialSource, sealer CredentialSealer) *Credentials {
	return control.NewCredentials(sealed, env, deploy, sealer)
}

func NewDefaults(cfg DeploymentDefaults, repo DefaultsRepo, opts ...Option) *Defaults {
	return control.NewDefaults(cfg, repo, opts...)
}

func ModelDisplayKey(m *ModelEntry) string { return control.ModelDisplayKey(m) }

func AvailableImageModels(entries []ModelEntry) []ModelEntry {
	return control.AvailableImageModels(entries)
}

func ResolveImageModel(entries []ModelEntry, callModel, runModel, globalDefault string) ImageModelResolution {
	return control.ResolveImageModel(entries, callModel, runModel, globalDefault)
}

func NewKeyringCheck(channels ChannelRepo, creds CredentialSource) *KeyringCheck {
	return control.NewKeyringCheck(channels, creds)
}

func WithClock(c kernel.Clock) Option                      { return control.WithClock(c) }
func WithBackoff(f func(attempt int) time.Duration) Option { return control.WithBackoff(f) }
func WithDefaults(d *Defaults) Option                      { return control.WithDefaults(d) }
func WithBundleRefresher(r BundleRefresher) Option         { return control.WithBundleRefresher(r) }
func WithBundleStore(s *domain.BundleStore) Option         { return control.WithBundleStore(s) }
func WithSystem(s *SystemChannels) Option                  { return control.WithSystem(s) }
func WithCatalog(c *Catalog) Option                        { return control.WithCatalog(c) }
func WithSiteURL(u string) Option                          { return control.WithSiteURL(u) }
func WithRetryPolicy(p domain.RetryPolicy) Option          { return control.WithRetryPolicy(p) }
func WithMetrics(m *obs.Metrics) Option                    { return control.WithMetrics(m) }
func WithTracer(t *obs.Tracer) Option                      { return control.WithTracer(t) }
func NewSettings(repo SettingsRepo, opts ...Option) *Settings {
	return control.NewSettings(repo, opts...)
}
func NewSystemChannels(cs []SystemChannel, hashKey []byte) (*SystemChannels, error) {
	return control.NewSystemChannels(cs, hashKey)
}
func NewProbe(repo ChannelRepo, creds CredentialSource, reader ChannelReader, machines Machines, opts ...Option) *Probe {
	return control.NewProbe(repo, creds, reader, machines, opts...)
}
