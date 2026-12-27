package app

import (
	"context"
	"fmt"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/hintbus"
)

// ProviderCatalog is the only place form-selected providers appear. cmd
// fills it with the packages its binary may link; it is not changed after.
// Boot and wire share one catalog.
type ProviderCatalog struct {
	// Store values are store/pg.OpenWith or store/sqlite.OpenWith; a nil
	// newBus keeps the engine's own transport. The provider takes its
	// state-directory lock and migrates under the global migration lock.
	Store map[domain.EngineKind]func(newBus hintbus.New) func(ctx context.Context, dsn string, migs []store.Migrations) (store.DB, error)
	// Bus has the hint transports that are not an engine's own; Boot hands
	// the plan's to the store.
	Bus  map[domain.HintTransport]func(cfg domain.RawConfig) (hintbus.New, error)
	Blob map[domain.BlobKind]func(cfg domain.RawConfig) (BlobProvider, error)
	// Identity is called once per process by wire during Assemble; local and
	// oidc ignore d.
	Identity map[domain.IdentityKind]func(cfg domain.RawConfig, d identity.BuiltinDeps) (IdentityProvider, error)
	Exec     map[domain.SandboxProviderID]func(plan domain.DeploymentPlan) (execenv.Driver, error)
}

// Check returns ErrProviderNotLinked when the Store, hint bus, Blob,
// Identity or sandbox provider plan needs is missing.
func (c ProviderCatalog) Check(plan domain.DeploymentPlan) error {
	if _, ok := c.Store[plan.Engine]; !ok {
		return fmt.Errorf("%w: store %s", ErrProviderNotLinked, plan.Engine)
	}
	if _, ok := c.Bus[plan.Hints]; !ok && !plan.Hints.Builtin() {
		return fmt.Errorf("%w: hint bus %s", ErrProviderNotLinked, plan.Hints)
	}
	if _, ok := c.Blob[plan.Blob]; !ok {
		return fmt.Errorf("%w: blob %s", ErrProviderNotLinked, plan.Blob)
	}
	if _, ok := c.Identity[plan.Identity]; !ok {
		return fmt.Errorf("%w: identity %s", ErrProviderNotLinked, plan.Identity)
	}
	if _, ok := c.Exec[plan.Sandbox]; !ok && plan.Sandbox != "" {
		return fmt.Errorf("%w: sandbox %s", ErrProviderNotLinked, plan.Sandbox)
	}
	return nil
}
