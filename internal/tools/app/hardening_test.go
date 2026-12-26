package app

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func TestCopyAndUpdatePlanTraits(t *testing.T) {
	t.Parallel()
	if got := copyTraits().Idempotent; got != tool.No {
		t.Fatalf("Copy Idempotent = %v, want No", got)
	}
	if got := updatePlan().Traits().ConcurrentSafe; got != tool.No {
		t.Fatalf("update_plan ConcurrentSafe = %v, want No", got)
	}
}

func TestSeenFilesScopedPerOwnerAndWorld(t *testing.T) {
	t.Parallel()
	const (
		ownerA kernel.OwnerID = "owner-seen-a"
		ownerB kernel.OwnerID = "owner-seen-b"
	)
	recordSeen(ownerA, "shared-world", "/secret.txt", "v1", "alice-secret")
	if got := lookupSeen(ownerB, "shared-world", "/secret.txt", "v1"); got != nil {
		t.Fatalf("owner B read owner A's seenFiles entry: %+v", got)
	}
	if got := lookupSeen(ownerA, "shared-world", "/secret.txt", "v1"); got == nil || got.Text != "alice-secret" {
		t.Fatalf("owner A lost its own seenFiles entry: %+v", got)
	}
}

func TestReadTarEntryRejectsShortOrOversizedWithoutOOM(t *testing.T) {
	t.Parallel()
	// Header claims 100 MiB, stream only has 5 bytes: readTarEntry must return
	// io.ErrUnexpectedEOF without allocating 100 MiB.
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{Name: "big.bin", Size: 5, Mode: 0o644, Typeflag: tar.TypeReg})
	_, _ = tw.Write([]byte("hello"))
	_ = tw.Close()
	r := tar.NewReader(&buf)
	if _, err := r.Next(); err != nil {
		t.Fatal(err)
	}
	if _, err := readTarEntry(r, 100<<20); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("readTarEntry short = %v, want ErrUnexpectedEOF", err)
	}
}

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

func TestGrepContextNegativeAndHugeClamped(t *testing.T) {
	t.Parallel()
	neg := -5
	huge := 1 << 30
	out, _, err := domain.GrepAttachmentReaderWithDisplay(domain.GrepArgs{
		Pattern:    "hit",
		OutputMode: domain.GrepContent,
		Before:     &huge,
		After:      &neg,
	}, "file.txt", strings.NewReader("a\nhit\nb\n"))
	if err != nil || !strings.Contains(out, "hit") {
		t.Fatalf("GrepAttachmentReader huge before = %q, %v", out, err)
	}
}
