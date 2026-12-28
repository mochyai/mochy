package execenv

import (
	"context"
	"fmt"
)

// Driver bundles a provider's required Provisioner with its optional
// provider-level capabilities. Unsupported optional capabilities are left nil.
type Driver struct {
	Provisioner   Provisioner
	Inventory     Inventory
	Suspender     Suspender
	VolumeCleaner VolumeCleaner
	Dialer        Dialer
	DaemonInfo    DaemonInfo
	Deferrer      Deferrer
}

// Registry opens a world with the provider its Ref names: the providers a
// deployment links, by Ref.Provider.
type Registry map[string]Driver

// Open opens ref with its provider; a provider the registry does not hold
// is ErrNotFound.
func (r Registry) Open(ctx context.Context, ref Ref) (World, error) {
	d, ok := r[ref.Provider]
	if !ok || d.Provisioner == nil {
		return nil, fmt.Errorf("%w: provider %q", ErrNotFound, ref.Provider)
	}
	return d.Provisioner.Open(ctx, ref)
}

// Deferrer is a provider whose worlds may be unreachable for a while, which
// keeps a release of key for when its world is reachable again. It works
// from ref alone, without reaching the world.
type Deferrer interface {
	DeferRelease(ctx context.Context, ref Ref, key StartKey) error
}

// DeferRelease keeps a release of key with ref's provider; one that cannot
// keep it is ErrUnsupported.
func (r Registry) DeferRelease(ctx context.Context, ref Ref, key StartKey) error {
	d, ok := r[ref.Provider]
	if !ok || d.Deferrer == nil {
		return fmt.Errorf("%w: provider %q keeps no release", ErrUnsupported, ref.Provider)
	}
	return d.Deferrer.DeferRelease(ctx, ref, key)
}
