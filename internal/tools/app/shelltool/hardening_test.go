package shelltool

import (
	"context"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/tools/domain"
)

type fakeWinWorld struct {
	execenv.World
	cwd string
}

type fakeWinFS struct {
	execenv.FS
	cwd string
}

func (w fakeWinWorld) Capabilities() execenv.Capabilities { return execenv.Capabilities{FS: true} }
func (w fakeWinWorld) FS() execenv.FS                     { return fakeWinFS{cwd: w.cwd} }
func (f fakeWinFS) Resolve(_ context.Context, p string) (execenv.Target, error) {
	if p == "." {
		return execenv.Target{Path: f.cwd, DisplayPath: "."}, nil
	}
	return execenv.Target{Path: p, DisplayPath: p}, nil
}

func TestExecSpillPathTargetOS(t *testing.T) {
	t.Parallel()
	winUser := execSpillPath(t.Context(), fakeWinWorld{cwd: `C:\Users\alice\work`}, "s1", 0)
	if want := `C:\Users\alice\AppData\Local\Temp\tool-results\s1-0.txt`; winUser != want {
		t.Fatalf("win user spill path = %q, want %q", winUser, want)
	}
	winDrive := execSpillPath(t.Context(), fakeWinWorld{cwd: `D:\repo`}, "s1", 42)
	if want := `D:\repo\.tool-results\s1-42.txt`; winDrive != want {
		t.Fatalf("win drive spill path = %q, want %q", winDrive, want)
	}
	unixPath := execSpillPath(t.Context(), fakeWinWorld{cwd: `/workspace`}, "s1", 0)
	if want := domain.ExecSpillPath("s1", 0); unixPath != want {
		t.Fatalf("unix spill path = %q, want %q", unixPath, want)
	}
}
