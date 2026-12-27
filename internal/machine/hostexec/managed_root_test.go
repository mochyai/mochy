//go:build darwin || linux || windows

package hostexec

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/machine/app/localroot"
)

func TestManagedRootReadBlocksDuringExclusiveLock(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rootDir := filepath.Join(dir, "managed")
	mr, err := localroot.Open(rootDir, filepath.Join(dir, "locks"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mr.Close()
	if _, err := mr.Write(t.Context(), "a.md", []byte("hello"), "", localroot.FenceCheck{}); err != nil {
		t.Fatal(err)
	}

	e, err := New(Config{Dir: filepath.Join(dir, "state"), ManagedRoot: mr})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	er, err := e.ensure(EnsureReq{Key: "w-read-lock", Root: rootDir})
	if err != nil {
		t.Fatal(err)
	}
	ref := World{Key: "w-read-lock", Inc: er.Inc}

	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- mr.WithExclusive(func(_ localroot.ExclusiveHandle) error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered

	readDone := make(chan error, 1)
	go func() {
		_, rerr := e.readFile(t.Context(), FSReadReq{World: ref, Path: "a.md", Off: 0, Max: 64})
		readDone <- rerr
	}()

	select {
	case err := <-readDone:
		t.Fatalf("readFile returned while exclusive lock held: err=%v", err)
	case <-time.After(80 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := <-readDone; err != nil {
		t.Fatalf("readFile after unlock: %v", err)
	}
}
