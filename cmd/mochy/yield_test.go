package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

func startFakeDesktopHolder(t *testing.T, dir string, active *atomic.Int32) (yielded <-chan bool, done <-chan error) {
	t.Helper()
	holderLock, err := wsclient.LockDir(dir)
	if err != nil {
		t.Fatalf("LockDir: %v", err)
	}
	var lockMu sync.Mutex
	release := func() {
		lockMu.Lock()
		f := holderLock
		holderLock = nil
		lockMu.Unlock()
		if f != nil {
			_ = f.Close()
		}
	}
	t.Cleanup(release)

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	yCh := make(chan bool, 1)
	dCh := make(chan error, 1)
	go func() {
		dCh <- wsclient.ServeYield(ctx, dir, func(req wsclient.YieldRequest) wsclient.YieldResponse {
			if n := int(active.Load()); n > 0 && !req.Takeover {
				return wsclient.YieldResponse{Yielded: false, Active: n}
			}
			release()
			select {
			case yCh <- req.Takeover:
			default:
			}
			return wsclient.YieldResponse{Yielded: true}
		})
	}()

	// Wait until the yield endpoint is listening by verifying a non-takeover
	// probe or checking the socket/pipe responds; use a tiny loop with no sleep.
	// Since active may be 0, wait until ServeYield starts by letting callers
	// use AcquireDirLock with its built-in dial retry or checking with an empty dir.
	return yCh, dCh
}

func TestMochyYieldIdleDesktop(t *testing.T) {
	dir, calls := setupStart(t, "")
	pairedAt(t, "https://mochy.example.com", "m-yield-1")

	var active atomic.Int32
	yielded, serveDone := startFakeDesktopHolder(t, dir, &active)

	var err error
	deadline := time.Now().Add(5 * time.Second)
	for {
		err = start(t.Context(), "", pairOptions{}, runOptions{workDir: t.TempDir()})
		if err == nil || !errors.Is(err, errLocked) || time.Now().After(deadline) {
			break
		}
	}
	if err != nil {
		t.Fatalf("start against idle desktop = %v, want nil", err)
	}
	if len(*calls) != 1 || (*calls)[0].cfg.MachineID != "m-yield-1" {
		t.Fatalf("serve calls = %+v", *calls)
	}
	select {
	case tookOver := <-yielded:
		if tookOver {
			t.Fatal("idle yield should pass takeover=false")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("desktop holder was not asked to yield")
	}
	select {
	case serr := <-serveDone:
		if serr != nil {
			t.Fatalf("ServeYield error: %v", serr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ServeYield did not finish")
	}
}

func TestMochyYieldBusyDesktopRefusesWithoutTakeoverAndSucceedsWithTakeover(t *testing.T) {
	dir, calls := setupStart(t, "")
	pairedAt(t, "https://mochy.example.com", "m-busy-1")

	var active atomic.Int32
	active.Store(1)
	yielded, serveDone := startFakeDesktopHolder(t, dir, &active)

	// Without --takeover, must fail with *wsclient.DesktopBusyError.
	var busyErr *wsclient.DesktopBusyError
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := start(t.Context(), "", pairOptions{}, runOptions{workDir: t.TempDir()})
		if errors.As(err, &busyErr) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected DesktopBusyError, got %v", err)
		}
	}
	if busyErr.Active != 1 || !strings.Contains(busyErr.Error(), "--takeover") {
		t.Fatalf("unexpected busy error: %q", busyErr.Error())
	}
	if len(*calls) != 0 {
		t.Fatalf("serve must not run on busy refusal, got %d calls", len(*calls))
	}

	// With --takeover, desktop yields and CLI connects.
	if err := start(t.Context(), "", pairOptions{}, runOptions{workDir: t.TempDir(), takeover: true}); err != nil {
		t.Fatalf("start(--takeover) = %v", err)
	}
	if len(*calls) != 1 || (*calls)[0].cfg.MachineID != "m-busy-1" {
		t.Fatalf("serve calls after takeover = %+v", *calls)
	}
	select {
	case tookOver := <-yielded:
		if !tookOver {
			t.Fatal("expected takeover=true in yield request")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("desktop holder did not record takeover yield")
	}
	select {
	case serr := <-serveDone:
		if serr != nil {
			t.Fatalf("ServeYield error: %v", serr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ServeYield did not exit")
	}
}

func TestMochyUnpairYieldsIdleDesktop(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MOCHY_HOME", dir)
	pairedAt(t, "https://mochy.example.com", "m-unpair-1")

	var active atomic.Int32
	yielded, serveDone := startFakeDesktopHolder(t, dir, &active)

	var err error
	deadline := time.Now().Add(5 * time.Second)
	for {
		err = removeState(t.Context(), false)
		if err == nil || !errors.Is(err, errLocked) || time.Now().After(deadline) {
			break
		}
	}
	if err != nil {
		t.Fatalf("removeState against idle desktop = %v, want nil", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "config.json")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("config.json still exists after unpair: %v", statErr)
	}
	select {
	case <-yielded:
	case <-time.After(5 * time.Second):
		t.Fatal("desktop holder was not yielded by unpair")
	}
	select {
	case serr := <-serveDone:
		if serr != nil {
			t.Fatalf("ServeYield error: %v", serr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ServeYield did not finish")
	}
}

func TestMochyUnpairAndPairSupportTakeoverFlag(t *testing.T) {
	t.Run("unpair --takeover yields busy desktop", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("MOCHY_HOME", dir)
		pairedAt(t, "https://mochy.example.com", "m-unpair-busy")

		var active atomic.Int32
		active.Store(1)
		yielded, serveDone := startFakeDesktopHolder(t, dir, &active)

		var busyErr *wsclient.DesktopBusyError
		deadline := time.Now().Add(5 * time.Second)
		for {
			err := removeState(t.Context(), false)
			if errors.As(err, &busyErr) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("expected DesktopBusyError on unpair without --takeover, got %v", err)
			}
		}
		if code := runCLI(t.Context(), []string{"unpair", "--takeover"}); code != 0 {
			t.Fatalf("runCLI(unpair --takeover) = %d, want 0", code)
		}
		if _, statErr := os.Stat(filepath.Join(dir, "config.json")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("config.json still exists after unpair --takeover: %v", statErr)
		}
		select {
		case tookOver := <-yielded:
			if !tookOver {
				t.Fatal("expected takeover=true from unpair --takeover")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("desktop holder was not yielded by unpair --takeover")
		}
		if serr := <-serveDone; serr != nil {
			t.Fatalf("ServeYield error: %v", serr)
		}
	})

	t.Run("pair --takeover yields busy desktop", func(t *testing.T) {
		dir := setupPair(t, "")
		recordBrowser(t)
		_, url := linkServer(t)

		var active atomic.Int32
		active.Store(1)
		yielded, serveDone := startFakeDesktopHolder(t, dir, &active)

		var busyErr *wsclient.DesktopBusyError
		deadline := time.Now().Add(5 * time.Second)
		for {
			_, err := lockConfigWithYield(t.Context(), false)
			if errors.As(err, &busyErr) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("expected DesktopBusyError before pair --takeover, got %v", err)
			}
		}
		if code := runCLI(t.Context(), []string{"pair", "--server", url, "--takeover"}); code != 0 {
			t.Fatalf("runCLI(pair --takeover) = %d, want 0", code)
		}
		assertPairedAs(t, dir, url)
		select {
		case tookOver := <-yielded:
			if !tookOver {
				t.Fatal("expected takeover=true from pair --takeover")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("desktop holder was not yielded by pair --takeover")
		}
		if serr := <-serveDone; serr != nil {
			t.Fatalf("ServeYield error: %v", serr)
		}
	})
}
