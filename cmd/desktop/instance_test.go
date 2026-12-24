//go:build darwin || linux || windows

package main

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/app"
	hostdata "github.com/mochyai/mochy/internal/host/data"
	"github.com/mochyai/mochy/internal/host/domain"
)

// shortDir keeps control.sock under the unix socket path limit, which a
// nested t.TempDir() on macOS can exceed.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "mdt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// A second launch hands its arguments to the running instance and returns
// ErrHandedOff; the running instance gets the open-window request.
func TestSecondLaunchOpensWindowInFirst(t *testing.T) {
	useStubShell(t)
	dir := migratedShortDir(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	opened := make(chan app.OpenWindow, 1)
	done := make(chan error, 1)
	cfg := servingConfig(t, dir)
	go func() {
		done <- run(ctx, cfg, nil, func(w app.OpenWindow) error { opened <- w; return nil })
	}()
	waitServing(t, cfg.Listen, done)

	args := []string{"--state-dir", dir, "mochy://chat/1"}
	if err := run(t.Context(), testConfig(dir), args, ignoreOpen); !errors.Is(err, app.ErrHandedOff) {
		t.Fatalf("second run: %v, want ErrHandedOff", err)
	}
	select {
	case w := <-opened:
		if !slices.Equal(w.Args, args) {
			t.Errorf("open window args = %q, want %q", w.Args, args)
		}
	default:
		t.Fatal("first instance got no open-window request before the acknowledgement")
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("first run: %v", err)
	}
}

// When the lock holder does not answer, a second launch reports it within
// the control timeout, loads nothing and never takes the lock.
func TestSecondLaunchNotResponding(t *testing.T) {
	t.Parallel()
	dir := shortDir(t)
	sd, err := hostdata.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	release, err := sd.TryLock()
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	start := time.Now()
	err = run(t.Context(), testConfig(dir), nil, ignoreOpen)
	if !errors.Is(err, app.ErrNotResponding) {
		t.Fatalf("run: %v, want ErrNotResponding", err)
	}
	if d := time.Since(start); d > app.ControlTimeout+time.Second {
		t.Errorf("run took %v, want about %v", d, app.ControlTimeout)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "instance.lock" {
			t.Errorf("state dir holds %s; a second launch must load nothing", e.Name())
		}
	}
	if _, err := sd.TryLock(); !errors.Is(err, app.ErrInstanceLocked) {
		t.Errorf("TryLock after the second launch: %v, want the first holder to keep it", err)
	}
}

type blockingBoot struct {
	inner   *app.Boot
	entered chan struct{}
	release chan struct{}
}

func (b *blockingBoot) Run(ctx context.Context, in app.BootInput) (*app.Running, error) {
	close(b.entered)
	<-b.release
	return b.inner.Run(ctx, in)
}

// While boot is still in progress, the control channel must already answer a
// second launch and deliver its open-window request.
func TestSecondLaunchDuringBoot(t *testing.T) {
	dir := shortDir(t)
	cfg := servingConfig(t, dir)
	inst, err := claim(t.Context(), cfg, nil)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	d, err := newDesktop(cfg, procEnv, nil, nil)
	if err != nil {
		inst.Release()
		t.Fatalf("newDesktop: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	bt := &blockingBoot{inner: d.boot, entered: make(chan struct{}), release: make(chan struct{})}
	opened := make(chan app.OpenWindow, 1)
	listening := make(chan struct{})
	sh := shell{
		open:    func(w app.OpenWindow) error { opened <- w; return nil },
		serving: func(string, func() string, func(context.Context) (int, error)) { close(listening) },
	}
	done := make(chan error, 1)
	go func() {
		_, err := serveInstance(ctx, inst, sh, bt, d.drain, d.in, d.ticket)
		inst.Release()
		done <- err
	}()

	select {
	case <-bt.entered:
	case err := <-done:
		t.Fatalf("serveInstance returned before boot: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("boot did not start")
	}

	if err := run(t.Context(), testConfig(dir), []string{"during-boot"}, ignoreOpen); !errors.Is(err, app.ErrHandedOff) {
		close(bt.release)
		t.Fatalf("second launch during boot = %v, want ErrHandedOff", err)
	}
	select {
	case w := <-opened:
		if !slices.Equal(w.Args, []string{"during-boot"}) {
			t.Errorf("open window args = %q, want [during-boot]", w.Args)
		}
	default:
		t.Fatal("second launch was not delivered during boot")
	}

	close(bt.release)
	select {
	case <-listening:
	case err := <-done:
		t.Fatalf("serveInstance returned before serving: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("timed out waiting for desktop to listen")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("serveInstance: %v", err)
	}
}

type blockingDrain struct {
	inner   *app.Drain
	entered chan struct{}
	release chan struct{}
}

func (b *blockingDrain) Run(ctx context.Context) (domain.StopReason, error) {
	close(b.entered)
	<-b.release
	return b.inner.Run(ctx)
}

// While a draining instance still holds instance.lock, control.sock stays open
// and acknowledges a second launch without opening a window, so the second
// launch exits via ErrHandedOff instead of timing out with ErrNotResponding.
func TestSecondLaunchDuringDrainHandsOffSilently(t *testing.T) {
	t.Parallel()
	dir := migratedShortDir(t)
	cfg := servingConfig(t, dir)
	inst, err := claim(t.Context(), cfg, nil)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	d, err := newDesktop(cfg, procEnv, nil, nil)
	if err != nil {
		inst.Release()
		t.Fatalf("newDesktop: %v", err)
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	w := &windows{
		ctx:      ctx,
		stop:     stop,
		started:  make(chan struct{}),
		ended:    make(chan struct{}),
		postMain: func(func()) {},
		ticket:   func() string { t.Error("minted a page ticket during drain"); return "" },
	}
	dr := &blockingDrain{inner: d.drain, entered: make(chan struct{}), release: make(chan struct{})}
	listening := make(chan struct{})
	sh := w.shell()
	sh.serving = func(base string, _ func() string, runs func(context.Context) (int, error)) {
		w.mu.Lock()
		w.base, w.runs = base, runs
		w.mu.Unlock()
		close(listening)
	}
	type result struct {
		reason domain.StopReason
		err    error
	}
	done := make(chan result, 1)
	go func() {
		reason, err := serveInstance(ctx, inst, sh, d.boot, dr, d.in, d.ticket)
		inst.Release()
		done <- result{reason, err}
	}()

	select {
	case <-listening:
	case res := <-done:
		t.Fatalf("serveInstance returned before serving: reason=%q err=%v", res.reason, res.err)
	case <-time.After(30 * time.Second):
		t.Fatal("timed out waiting for desktop to listen")
	}

	// Start draining; drain blocks on dr.release while instance.lock stays held.
	w.drain()
	select {
	case <-dr.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("drain did not start")
	}

	// A second launch arriving during the drain must hand off over control.sock
	// immediately without triggering ErrNotResponding or reopening windows.
	if err := run(t.Context(), testConfig(dir), []string{"reopen"}, ignoreOpen); !errors.Is(err, app.ErrHandedOff) {
		close(dr.release)
		t.Fatalf("second launch during drain = %v, want ErrHandedOff", err)
	}

	close(dr.release)
	res := <-done
	if res.err != nil || res.reason != domain.StopDrained {
		t.Fatalf("serveInstance = (%q, %v), want (drained, nil)", res.reason, res.err)
	}

	// Once drain finishes and releases instance.lock, a new launch can claim it.
	again, err := claim(t.Context(), testConfig(dir), nil)
	if err != nil {
		t.Fatalf("claim after drain = %v", err)
	}
	again.Release()
}
