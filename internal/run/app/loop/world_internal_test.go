package loop

import (
	"context"
	"errors"
	"testing"

	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
)

type envFake struct {
	w   execenv.World
	err error
}

func (e envFake) Do(context.Context, kernel.BranchID) (execenv.World, error) { return e.w, e.err }

var errBoom = errors.New("boom")

// TestResolveWorld: a branch with no focus has no world; other errors pass.
func TestResolveWorld(t *testing.T) {
	t.Parallel()
	var world execenv.World
	for _, c := range []struct {
		name    string
		env     envFake
		wantErr error
	}{
		{"focused", envFake{w: world}, nil},
		{"no focus has no world", envFake{err: envdomain.ErrNoFocus}, nil},
		{"other errors pass", envFake{err: errBoom}, errBoom},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, err := resolveWorld(t.Context(), c.env, "b")
			if !errors.Is(err, c.wantErr) || w != nil {
				t.Fatalf("= %v, %v; want nil, %v", w, err, c.wantErr)
			}
		})
	}
}
