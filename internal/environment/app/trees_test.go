//go:build darwin || linux

package app

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fake"
	"github.com/mochyai/mochy/internal/kernel"
)

// treesProvisioner opens worlds whose FS moves trees.
type treesProvisioner struct{ *inventory }

func (p treesProvisioner) Open(ctx context.Context, ref execenv.Ref) (execenv.World, error) {
	w, err := p.inventory.Open(ctx, ref)
	if err != nil {
		return nil, err
	}
	return treesWorld{w}, nil
}

type treesWorld struct{ execenv.World }

func (w treesWorld) FS() execenv.FS { return treesFS{w.World.FS()} }

type treesFS struct{ execenv.FS }

func (f treesFS) Extensions(ctx context.Context) (execenv.FSExtensions, error) {
	ext, err := f.FS.Extensions(ctx)
	if err != nil {
		return execenv.FSExtensions{}, err
	}
	ext.Archiver = f
	ext.Extractor = f
	return ext, nil
}

func (treesFS) Archive(context.Context, execenv.Target) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("tar")), nil
}
func (treesFS) Extract(context.Context, execenv.Target, io.Reader) error { return nil }

// Calling FS().Extensions(ctx) on an unopened CallWorld opens the underlying
// world on demand and exposes its Archiver/Extractor extensions honestly:
// present when the opened world streams trees, nil when it does not.
func TestCallWorldTrees(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, moves := range []bool{true, false} {
		h := newSandboxHarness(t, true)
		if moves {
			drv := h.inv.driver()
			drv.Provisioner = treesProvisioner{h.inv}
			w := Worlds{MachineProvider: execenv.Driver{Provisioner: h.worlds}, fake.ProviderID: drv}
			var err error
			if h.resolve, err = NewResolveWorld(Repos{Branches: h.branches, Trees: &memTrees{granted: map[kernel.TreeID]bool{}}, Defaults: h.defaults},
				w, h.resolve.plan, h.machines, h.status, h.clock); err != nil {
				t.Fatal(err)
			}
		}
		w, err := h.resolve.Do(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		cw := CallWorld(w)
		ext, err := cw.FS().Extensions(ctx)
		if err != nil {
			t.Fatalf("Extensions before Resolve: %v", err)
		}
		if (ext.Archiver != nil) != moves || (ext.Extractor != nil) != moves {
			t.Fatalf("Extensions() = (Archiver=%v, Extractor=%v), want %v", ext.Archiver != nil, ext.Extractor != nil, moves)
		}
		tg, err := cw.FS().Resolve(ctx, ".")
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if moves {
			rc, err := ext.Archiver.Archive(ctx, tg)
			if err != nil {
				t.Fatalf("Archive through a world that moves trees: %v", err)
			}
			if err := rc.Close(); err != nil {
				t.Fatalf("Close archive: %v", err)
			}
		}
	}
}
