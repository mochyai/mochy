package wire

import (
	"context"
	"net/http"

	"github.com/mochyai/mochy/internal/egress"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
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
	DB             store.DB
	Clock          kernel.Clock
	Credit         *usageapp.Credit
	Debit          *usageapp.Debit
	Channels       modelapp.MeteredChannels
	Sender         egress.Sender
	Queue          *workapp.Queue
	Kinds          *workapp.Registry
	TrustedProxies httpkit.TrustedProxies
}
type ExtensionRuntime struct {
	Extensions  []string
	SandboxGate envapp.SandboxGate
	// Both muxes are relative to /api. Register only exact method/path
	// pairs with independent authentication on public.
	RegisterRoutes func(authed, public *http.ServeMux)
}
