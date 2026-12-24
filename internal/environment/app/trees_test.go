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

func (treesFS) Archive(context.Context, execenv.Target) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("tar")), nil
}
func (treesFS) Extract(context.Context, execenv.Target, io.Reader) error { return nil }

// Once a call's world is opened (e.g. via Resolve), its FS exposes the
// underlying world's execenv.Trees capability honestly: present when the
// opened world streams trees, absent when it moves files one at a time.
func TestCallWorldTrees(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, moves := range []bool{true, false} {
		h := newSandboxHarness(t, true)
		if moves {
			w := Worlds{MachineProvider: h.worlds, fake.ProviderID: treesProvisioner{h.inv}}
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
		if _, ok := cw.FS().(execenv.Trees); ok {
			t.Fatal("unopened lazyFS must not claim execenv.Trees")
		}
		tg, err := cw.FS().Resolve(ctx, ".")
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		tr, hasTrees := cw.FS().(execenv.Trees)
		if hasTrees != moves {
			t.Fatalf("opened FS().(Trees) = %v, want %v", hasTrees, moves)
		}
		if moves {
			rc, err := tr.Archive(ctx, tg)
			if err != nil {
				t.Fatalf("Archive through a world that moves trees: %v", err)
			}
			if err := rc.Close(); err != nil {
				t.Fatalf("Close archive: %v", err)
			}
		}
	}
}
