//go:build darwin || linux || windows

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/app"
)

func TestTwoConcurrentFirstLaunches(t *testing.T) {
	useStubShell(t)
	dir := migratedShortDir(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	start := make(chan struct{})
	results := make(chan error, 2)
	opened := make(chan app.OpenWindow, 2)
	for range 2 {
		go func() {
			<-start
			results <- run(ctx, testConfig(dir), nil, func(w app.OpenWindow) error { opened <- w; return nil })
		}()
	}
	close(start)
	select {
	case err := <-results:
		if !errors.Is(err, app.ErrHandedOff) {
			t.Fatalf("second launch = %v", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("no launch handed off")
	}
	select {
	case <-opened:
	default:
		t.Fatal("holder did not receive the request")
	}
	cancel()
	select {
	case err := <-results:
		// Cancellation can reach the store before the signal watcher starts draining.
		if err != nil && !errors.Is(err, app.ErrBootInterrupted) && !errors.Is(err, context.Canceled) {
			t.Fatalf("holder = %v", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("holder did not stop")
	}
}

func TestDesktopRestartsAfterCrashedHolder(t *testing.T) {
	if os.Getenv("MOCHY_TEST_CRASH_HOLDER") == "1" {
		cfg := testConfig(os.Getenv("MOCHY_TEST_CRASH_DIR"))
		cfg.Listen = os.Getenv("MOCHY_TEST_CRASH_LISTEN")
		if err := run(context.Background(), cfg, nil, ignoreOpen); err != nil {
			t.Fatal(err)
		}
		return
	}
	dir := migratedShortDir(t)
	useStubShell(t)
	cfg := servingConfig(t, dir)
	cmd := exec.Command(os.Args[0], "-test.run=^TestDesktopRestartsAfterCrashedHolder$")
	cmd.Env = append(os.Environ(), "MOCHY_TEST_CRASH_HOLDER=1", "MOCHY_TEST_CRASH_DIR="+dir, "MOCHY_TEST_CRASH_LISTEN="+cfg.Listen)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	waitServing(t, cfg.Listen, done)
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("killed holder exited successfully")
	}
	if runtime.GOOS != "windows" {
		if _, err := os.Stat(filepath.Join(dir, "control.sock")); err != nil {
			t.Fatalf("stale socket: %v", err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	restarted := make(chan error, 1)
	go func() { restarted <- run(ctx, cfg, nil, ignoreOpen) }()
	waitServing(t, cfg.Listen, restarted)
	// The restarted holder took over the dead one's control channel: a launch now is
	// handed to it, not left asking a channel nobody serves.
	if err := run(t.Context(), testConfig(dir), []string{"after-crash"}, ignoreOpen); !errors.Is(err, app.ErrHandedOff) {
		t.Fatalf("launch after the restart = %v, want ErrHandedOff", err)
	}
	cancel()
	if err := <-restarted; err != nil {
		t.Fatal(err)
	}
}
