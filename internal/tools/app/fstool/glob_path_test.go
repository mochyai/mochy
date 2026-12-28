package fstool

import (
	"context"
	"errors"
	"io/fs"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/tools/domain"
)

type statErrorFS struct {
	execenv.FS
	err error
}

func (f statErrorFS) Resolve(_ context.Context, p string) (execenv.Target, error) {
	return execenv.Target{Path: p, DisplayPath: p}, nil
}

func (f statErrorFS) Stat(context.Context, execenv.Target) (execenv.Info, error) {
	return execenv.Info{}, f.err
}

func TestGlobPathStatFailure(t *testing.T) {
	t.Parallel()
	want := &fs.PathError{Op: "stat", Path: "blocked", Err: fs.ErrPermission}
	_, _, err := glob(t.Context(), statErrorFS{err: want}, "", nil, domain.GlobArgs{Pattern: "*", Path: "blocked"})
	if !errors.Is(err, want) || err.Error() != want.Error() {
		t.Fatalf("error = %v, want unchanged %v", err, want)
	}
}
