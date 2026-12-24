//go:build darwin || linux

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/testkit"
)

// Reading the existing root key can block during boot. The control socket
// must already acknowledge another launch while that read is pending.
func TestSecondLaunchDuringSlowBoot(t *testing.T) {
	useStubShell(t)
	dir := migratedShortDir(t)
	path := filepath.Join(dir, "root-key")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cfg := servingConfig(t, dir)
	done := make(chan error, 1)
	opened := make(chan app.OpenWindow, 1)
	go func() { done <- run(ctx, cfg, nil, func(w app.OpenWindow) error { opened <- w; return nil }) }()
	// A non-blocking write open fails with ENXIO until a reader exists, so it
	// succeeds only once boot is reading the key; closing the writer earlier
	// would discard the key and leave boot blocked in open.
	var key *os.File
	testkit.Eventually(t, "boot reads the root key", 10*time.Second, func() bool {
		f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if errors.Is(err, syscall.ENXIO) {
			return false
		}
		if err != nil {
			t.Fatal(err)
		}
		key = f
		return true
	})
	defer key.Close()
	if err := run(t.Context(), testConfig(dir), []string{"second"}, ignoreOpen); !errors.Is(err, app.ErrHandedOff) {
		t.Fatalf("second launch during boot: %v", err)
	}
	select {
	case <-opened:
	default:
		t.Fatal("second launch was not delivered")
	}
	// The writer is still open, so the handoff happened while boot was pending.
	select {
	case err := <-done:
		t.Fatalf("boot returned before key read: %v", err)
	default:
	}
	if _, err := key.WriteString("slow-boot-root-key"); err != nil {
		t.Fatal(err)
	}
	if err := key.Close(); err != nil {
		t.Fatal(err)
	}
	waitServing(t, cfg.Listen, done)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
