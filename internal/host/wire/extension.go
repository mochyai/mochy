package wire

import (
	"context"
	"net/http"

	"github.com/mochyai/mochy/internal/egress"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/store"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	workapp "github.com/mochyai/mochy/internal/work/app"
)

// Extension is one deployment's optional contribution to server startup.
type Extension struct {
	Migrations []store.Migrations
	Build      func(context.Context, ExtensionDeps) (ExtensionRuntime, error)
}
type ExtensionDeps struct {
	DB                       store.DB
	Clock                    kernel.Clock
	Credit                   *usageapp.Credit
	Debit                    *usageapp.Debit
	Channels                 modelapp.MeteredChannels
	DeploymentChannels       []string
	DeploymentListings       []modelapp.DeploymentListing
	ResolveSourceOrder       func(channel modeldomain.ChannelID, model string, order []modeldomain.BindingRef) ([]modeldomain.BindingRef, error)
	ChannelCurrencies        map[string]string
	ChannelBalances          map[string]string
	AccountTimeZone          func(ctx context.Context, owner kernel.OwnerID) (string, error)
	PositiveCreditedChannels func(ctx context.Context, sn store.Snapshot, owner kernel.OwnerID) ([]string, error)
	Sender                   egress.Sender
	Queue                    *workapp.Queue
	Kinds                    *workapp.Registry
	TrustedProxies           httpkit.TrustedProxies
	Metrics                  *obs.Metrics
	Tracer                   *obs.Tracer
}
type ExtensionRuntime struct {
	Extensions        []string
	SandboxGate       envapp.SandboxGate
	ChannelGate       modelapp.ChannelGate
	ListingPolicies   map[modelapp.ChannelModelBinding]modelapp.ListingPolicy
	OnTimeZoneChanged func(ctx context.Context, tx store.Tx, owner kernel.OwnerID, timeZone string) error
	// WrapAuthed wraps authenticated HTTP handlers after principal resolution.
	WrapAuthed func(http.Handler) http.Handler
	// Both muxes are relative to /api. Register only exact method/path
	// pairs with independent authentication on public.
	RegisterRoutes func(authed, public *http.ServeMux)
}
