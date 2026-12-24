//go:build darwin || linux

package hostexec

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/testkit"
)

func TestBackToBackBackgroundCommands(t *testing.T) {
	x, err := New(Config{Dir: t.TempDir(), BootID: "boot", Shell: "/bin/sh"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(x.Close)
	ensured, err := x.ensure(EnsureReq{Key: "cycles", Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	world := World{Key: "cycles", Inc: ensured.Inc}
	w, err := x.lookup(world)
	if err != nil {
		t.Fatal(err)
	}
	fdDir := "/proc/self/fd"
	if runtime.GOOS == "darwin" {
		fdDir = "/dev/fd"
	}
	// Names only: ReadDir would stat each entry, and a descriptor closed in
	// between fails the stat on /dev/fd.
	countFD := func() int {
		t.Helper()
		dir, err := os.Open(fdDir)
		if err != nil {
			t.Fatal(err)
		}
		defer dir.Close()
		names, err := dir.Readdirnames(-1)
		if err != nil {
			t.Fatal(err)
		}
		return len(names)
	}
	var baseline int
	for i := range 200 {
		key := fmt.Sprintf("cycle-%03d", i)
		if err := x.start(StartReq{World: world, Key: key, Script: "echo " + key + "; exec sleep 60"}); err != nil {
			t.Fatal(err)
		}
		result, err := x.read(t.Context(), ProcReadReq{World: world, Key: key, Max: 4096, WaitMS: 10000})
		if err != nil || strings.TrimSpace(string(result.Data)) != key {
			t.Fatalf("cycle %d read: %+v %v", i, result, err)
		}
		meta, ok := readMeta(x.recDir(w, key))
		if !ok {
			t.Fatal("started process has no record")
		}
		if err := x.kill(t.Context(), KillReq{World: world, Key: key, GraceMS: 1}); err != nil {
			t.Fatal(err)
		}
		if err := x.release(KeyReq{World: world, Key: key}); err != nil {
			t.Fatal(err)
		}
		testkit.Eventually(t, "shim and process group released", testkit.Patience, func() bool { return !meta.shimAlive() && !groupAlive(meta.PGID) })
		records, err := os.ReadDir(filepath.Join(x.worldDir(w.Key), "procs"))
		if err != nil || len(records) != 0 {
			t.Fatalf("cycle %d left records: %v %v", i, records, err)
		}
		if i == 4 {
			baseline = countFD()
		}
	}
	testkit.Eventually(t, "file descriptors returned", testkit.Patience, func() bool { return countFD() <= baseline })
}

// Release racing Read (at both offset 0 and non-zero offsets) must serialize
// record reads against record removal so Read never misreports CodeInvalid on
// a removed record and Release never fails on open handles.
func TestReleaseRacesRead(t *testing.T) {
	t.Parallel()
	x, err := New(Config{Dir: t.TempDir(), BootID: "boot", Shell: "/bin/sh"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(x.Close)
	ensured, err := x.ensure(EnsureReq{Key: "race-release", Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	world := World{Key: "race-release", Inc: ensured.Inc}

	for i := range 20 {
		key := fmt.Sprintf("rel-%02d", i)
		if err := x.start(StartReq{World: world, Key: key, Script: "echo ready; exec sleep 60"}); err != nil {
			t.Fatalf("round %d start: %v", i, err)
		}
		first, err := x.read(t.Context(), ProcReadReq{World: world, Key: key, Off: 0, Max: 4096, WaitMS: 5000})
		if err != nil || strings.TrimSpace(string(first.Data)) != "ready" {
			t.Fatalf("round %d initial read: %+v %v", i, first, err)
		}

		gate := make(chan struct{})
		var (
			wg                    sync.WaitGroup
			read0Res, readNextRes ProcReadRes
			read0Err, readNextErr error
			relErr                error
		)
		wg.Go(func() {
			<-gate
			read0Res, read0Err = x.read(t.Context(), ProcReadReq{World: world, Key: key, Off: 0, Max: 4096, WaitMS: 5000})
		})
		wg.Go(func() {
			<-gate
			readNextRes, readNextErr = x.read(t.Context(), ProcReadReq{World: world, Key: key, Off: first.Next, Max: 4096, WaitMS: 5000})
		})
		wg.Go(func() {
			<-gate
			relErr = x.release(KeyReq{World: world, Key: key})
		})
		close(gate)
		wg.Wait()

		if relErr != nil {
			t.Fatalf("round %d release: %v", i, relErr)
		}
		for _, tc := range []struct {
			name string
			res  ProcReadRes
			err  error
		}{
			{"off=0", read0Res, read0Err},
			{"off=next", readNextRes, readNextErr},
		} {
			if tc.err != nil {
				var re *Error
				if !errors.As(tc.err, &re) || re.Code != CodeNoKey {
					t.Fatalf("round %d read(%s): %v, want CodeNoKey", i, tc.name, tc.err)
				}
			} else if len(tc.res.Data) == 0 && tc.res.Exit == nil {
				t.Fatalf("round %d read(%s): empty result without exit", i, tc.name)
			}
		}
	}
}

// Kill racing Read (at both offset 0 and non-zero offsets) must complete
// without data races, unexpected errors, or corrupt output.
func TestKillRacesRead(t *testing.T) {
	t.Parallel()
	x, err := New(Config{Dir: t.TempDir(), BootID: "boot", Shell: "/bin/sh"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(x.Close)
	ensured, err := x.ensure(EnsureReq{Key: "race-kill", Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	world := World{Key: "race-kill", Inc: ensured.Inc}

	for i := range 20 {
		key := fmt.Sprintf("kill-%02d", i)
		if err := x.start(StartReq{World: world, Key: key, Script: "echo ready; exec sleep 60"}); err != nil {
			t.Fatalf("round %d start: %v", i, err)
		}
		first, err := x.read(t.Context(), ProcReadReq{World: world, Key: key, Off: 0, Max: 4096, WaitMS: 5000})
		if err != nil || strings.TrimSpace(string(first.Data)) != "ready" {
			t.Fatalf("round %d initial read: %+v %v", i, first, err)
		}

		gate := make(chan struct{})
		var (
			wg                    sync.WaitGroup
			read0Res, readNextRes ProcReadRes
			read0Err, readNextErr error
			killErr               error
		)
		wg.Go(func() {
			<-gate
			read0Res, read0Err = x.read(t.Context(), ProcReadReq{World: world, Key: key, Off: 0, Max: 4096, WaitMS: 5000})
		})
		wg.Go(func() {
			<-gate
			readNextRes, readNextErr = x.read(t.Context(), ProcReadReq{World: world, Key: key, Off: first.Next, Max: 4096, WaitMS: 5000})
		})
		wg.Go(func() {
			<-gate
			killErr = x.kill(t.Context(), KillReq{World: world, Key: key, GraceMS: 50})
		})
		close(gate)
		wg.Wait()

		if killErr != nil {
			t.Fatalf("round %d kill: %v", i, killErr)
		}
		if read0Err != nil {
			t.Fatalf("round %d read(off=0): %v", i, read0Err)
		}
		if !strings.HasPrefix(string(read0Res.Data), "ready") {
			t.Fatalf("round %d read(off=0): got %q, want prefix ready", i, read0Res.Data)
		}
		if readNextErr != nil {
			t.Fatalf("round %d read(off=next): %v", i, readNextErr)
		}
		if readNextRes.Exit == nil && len(readNextRes.Data) == 0 {
			t.Fatalf("round %d read(off=next): empty result without exit", i)
		}
		if err := x.release(KeyReq{World: world, Key: key}); err != nil {
			t.Fatalf("round %d cleanup release: %v", i, err)
		}
	}
}
