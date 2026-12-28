package execenv_test

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
)

// opener records the Ref it opened.
type opener struct {
	execenv.Provisioner
	opened *execenv.Ref
}

func (o opener) Open(_ context.Context, ref execenv.Ref) (execenv.World, error) {
	*o.opened = ref
	return nil, nil
}

type stubDeferrer struct {
	gotRef execenv.Ref
	gotKey execenv.StartKey
}

func (d *stubDeferrer) DeferRelease(_ context.Context, ref execenv.Ref, key execenv.StartKey) error {
	d.gotRef, d.gotKey = ref, key
	return nil
}

func TestRegistryOpenAndDeferRelease(t *testing.T) {
	var opened execenv.Ref
	def := &stubDeferrer{}
	r := execenv.Registry{
		"vm":    {Provisioner: opener{opened: &opened}, Deferrer: def},
		"plain": {Provisioner: opener{opened: &opened}},
		"empty": {},
	}
	ref := execenv.Ref{Provider: "vm", Handle: "h1"}
	if _, err := r.Open(context.Background(), ref); err != nil || opened != ref {
		t.Errorf("Open(vm) = %v, provider got %v", err, opened)
	}
	if _, err := r.Open(context.Background(), execenv.Ref{Provider: "gone"}); !errors.Is(err, execenv.ErrNotFound) {
		t.Fatalf("unknown provider: err = %v, want execenv.ErrNotFound", err)
	}
	if _, err := r.Open(context.Background(), execenv.Ref{Provider: "empty"}); !errors.Is(err, execenv.ErrNotFound) {
		t.Fatalf("empty driver: err = %v, want execenv.ErrNotFound", err)
	}
	if err := r.DeferRelease(context.Background(), ref, "k1"); err != nil || def.gotRef != ref || def.gotKey != "k1" {
		t.Fatalf("DeferRelease(vm) = %v, got (%v, %q)", err, def.gotRef, def.gotKey)
	}
	if err := r.DeferRelease(context.Background(), execenv.Ref{Provider: "plain", Handle: "h2"}, "k2"); !errors.Is(err, execenv.ErrUnsupported) {
		t.Fatalf("DeferRelease(plain) = %v, want execenv.ErrUnsupported", err)
	}
	if err := r.DeferRelease(context.Background(), execenv.Ref{Provider: "gone", Handle: "h3"}, "k3"); !errors.Is(err, execenv.ErrUnsupported) {
		t.Fatalf("DeferRelease(gone) = %v, want execenv.ErrUnsupported", err)
	}
}
