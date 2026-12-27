// Package httpapi serves the model REST API: channels, the catalog, the
// model listing, route preview, capabilities, model settings, channel probe
// and balance for users, and the same channel and catalog routes plus the
// keyring check and site-wide usage summary for admins under /admin. User
// routes act on Owner(principal); admin routes pass identity.RequireAdmin
// and act on System. Authentication is identity/httpmw's job; host mounts
// the handler behind it.
package httpapi

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/mochyai/mochy/internal/identity"
	identityapp "github.com/mochyai/mochy/internal/identity/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
)

// Services are the use cases the handlers call.
type Services struct {
	Credit                app.ManualCredit
	Channels              *app.Channels
	Catalog               *app.Catalog
	Router                *app.Router
	Remote                *app.Probe
	Keyring               *app.KeyringCheck
	Settings              *app.Settings
	Balance               *usageapp.Balance
	OfficialModels        []string
	SiteStats             *usageapp.SiteStats
	Directory             *identityapp.Directory
	ClientExecutorEnabled bool
	Clock                 kernel.Clock
	Log                   *slog.Logger
}

// caller is the authenticated principal and the scope a route acts on.
type caller struct {
	owner kernel.OwnerID
	scope domain.Scope
}

// scopeFunc resolves the caller of one route group.
type scopeFunc func(ctx context.Context) (caller, error)

func userScope(ctx context.Context) (caller, error) {
	p, ok := identity.PrincipalFrom(ctx)
	if !ok || p.Owner == "" {
		return caller{}, errUnauthenticated
	}
	return caller{owner: p.Owner, scope: domain.OwnerScope(p.Owner)}, nil
}

func adminScope(ctx context.Context) (caller, error) {
	p, ok := identity.PrincipalFrom(ctx)
	if !ok {
		return caller{}, errUnauthenticated
	}
	if err := identity.RequireAdmin(ctx); err != nil {
		return caller{}, err
	}
	return caller{owner: p.Owner, scope: domain.SystemScope()}, nil
}

func officialModelSet(keys []string) map[string]bool {
	out := make(map[string]bool, len(keys))
	for _, k := range keys {
		out[k] = true
	}
	return out
}

// Register adds the model routes to mux.
func Register(mux *http.ServeMux, s Services) {
	log := s.Log
	if log == nil {
		log = slog.Default()
	}
	mux.HandleFunc("POST /admin/channels/{id}/credits", handle(adminScope, log, s.credit))
	official := officialModelSet(s.OfficialModels)
	for _, g := range []struct {
		prefix string
		scope  scopeFunc
		user   bool
	}{{"", userScope, true}, {"/admin", adminScope, false}} {
		ch := channelRoutes{
			svc:      s.Channels,
			catalog:  s.Catalog,
			settings: s.Settings,
			balance:  s.Balance,
			remote:   s.Remote,
			scope:    g.scope,
			user:     g.user,
			log:      log,
		}
		ch.register(mux, g.prefix+"/channels")
		cat := catalogRoutes{
			svc:      s.Catalog,
			channels: s.Channels,
			settings: s.Settings,
			official: official,
			scope:    g.scope,
			user:     g.user,
			log:      log,
		}
		cat.register(mux, g.prefix+"/catalog")
	}
	models := modelRoutes{
		catalog:  s.Catalog,
		channels: s.Channels,
		settings: s.Settings,
		router:   s.Router,
		official: official,
		log:      log,
	}
	models.register(mux)
	if s.Remote != nil {
		probe := probeRoutes{
			catalog:        s.Catalog,
			official:       official,
			remote:         s.Remote,
			channels:       s.Channels,
			settings:       s.Settings,
			browserEnabled: s.ClientExecutorEnabled,
			log:            log,
		}
		probe.register(mux)
	}
	if s.Settings != nil {
		settingsRoutes{settings: s.Settings, log: log}.register(mux)
		routingPolicyRoutes{svc: s.Settings, log: log}.register(mux)
	}
	admin := adminRoutes{keyring: s.Keyring, log: log}
	admin.register(mux)
	if s.SiteStats != nil {
		usageRoutes{
			stats:     s.SiteStats,
			directory: s.Directory,
			catalog:   s.Catalog,
			clock:     s.Clock,
			log:       log,
		}.register(mux)
	}
}
