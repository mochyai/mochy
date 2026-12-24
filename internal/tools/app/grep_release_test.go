//go:build darwin || linux

package app_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
)

// releaseBlockingWorld's Release reports itself on releasing and then
// blocks until unblock closes, as a release over a silent connection does.
type releaseBlockingWorld struct {
	execenv.World
	once      sync.Once
	releasing chan struct{}
	unblock   chan struct{}
}

func (w *releaseBlockingWorld) FS() execenv.FS {
	return plainFS{w.World.FS()}
}

func (w *releaseBlockingWorld) Process() execenv.Process {
	return releaseBlockingProcess{w.World.Process(), w}
}

type releaseBlockingProcess struct {
	execenv.Process
	w *releaseBlockingWorld
}

func (p releaseBlockingProcess) Start(ctx context.Context, key execenv.StartKey, c execenv.Cmd) error {
	if !worldHasRg() {
		return p.Process.Start(ctx, key, execenv.Cmd{Argv: []string{"/bin/sh", "-c", "printf 'a.go\\n'"}})
	}
	return p.Process.Start(ctx, key, c)
}

func (p releaseBlockingProcess) Release(ctx context.Context, key execenv.StartKey) error {
	p.w.once.Do(func() { close(p.w.releasing) })
	<-p.w.unblock
	return p.Process.Release(ctx, key)
}

// Port of TestCallEndDoesNotWaitForRelease (main #160): Grep's end, a
// stopped run's too, does not wait to release the search it ran; the
// release still follows.
func TestGrepEndDoesNotWaitForRelease(t *testing.T) {
	t.Parallel()
	s := grepSession(t)
	w := &releaseBlockingWorld{World: s.world, releasing: make(chan struct{}), unblock: make(chan struct{})}
	defer close(w.unblock)
	inv := s.e.inv(app.ToolGrep, jsonArgs(args("pattern", "Hello", "glob", "*.go")))
	inv.World = w
	type ended struct {
		o   toolrt.Outcome
		err error
	}
	end := make(chan ended, 1)
	go func() {
		o, err := s.e.cat.Execute(testCtx(t), inv)
		end <- ended{o, err}
	}()
	select {
	case r := <-end:
		if r.err != nil {
			t.Fatal(r.err)
		}
		wantExact(t, r.o, false, "Found 1 file\na.go")
	case <-time.After(3 * time.Second):
		t.Fatal("Grep's end waited for its release")
	}
	select {
	case <-w.releasing:
	case <-time.After(3 * time.Second):
		t.Fatal("the ended search was never released")
	}
}

// releasePanicWorld's Release releases and then panics, as a world whose
// code is broken may. Like releaseBlockingWorld it hides execenv.Searcher so
// Grep takes the process path, the only one that releases a process.
type releasePanicWorld struct{ execenv.World }

func (w releasePanicWorld) FS() execenv.FS { return plainFS{w.World.FS()} }

func (w releasePanicWorld) Process() execenv.Process { return releasePanicProcess{w.World.Process()} }

type releasePanicProcess struct{ execenv.Process }

func (p releasePanicProcess) Start(ctx context.Context, key execenv.StartKey, c execenv.Cmd) error {
	if !worldHasRg() {
		return p.Process.Start(ctx, key, execenv.Cmd{Argv: []string{"/bin/sh", "-c", "printf 'a.go\\n'"}})
	}
	return p.Process.Start(ctx, key, c)
}

func (p releasePanicProcess) Release(ctx context.Context, key execenv.StartKey) error {
	if err := p.Process.Release(ctx, key); err != nil {
		return err
	}
	panic("boom in release")
}

// A panic in the world's Release, which runs on its own goroutine after
// the call ended, is logged as a failed release; it does not end the
// process or change the call's result.
func TestGrepReleasePanicIsLogged(t *testing.T) {
	logs := testkit.CaptureLogs(t)
	s := grepSession(t)
	inv := s.e.inv(app.ToolGrep, jsonArgs(args("pattern", "Hello", "glob", "*.go")))
	inv.World = releasePanicWorld{s.world}
	o, err := s.e.cat.Execute(testCtx(t), inv)
	if err != nil {
		t.Fatal(err)
	}
	wantExact(t, o, false, "Found 1 file\na.go")
	testkit.Eventually(t, "the release panic to be logged", testkit.Patience, func() bool {
		got := logs.String()
		return strings.Contains(got, "tools: goroutine panic") && strings.Contains(got, "boom in release") &&
			strings.Contains(got, "tools: release a process")
	})
}
