package wsclient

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
)

func TestAcquireDirLockIdleYieldZeroRaceHandoff(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "very-long-directory-segment-to-exercise-unix-socket-fallback-path-handling-cleanly")

	holderLock, err := LockDir(dir)
	if err != nil {
		t.Fatalf("LockDir: %v", err)
	}
	var lockMu sync.Mutex
	releaseHolder := func() {
		lockMu.Lock()
		f := holderLock
		holderLock = nil
		lockMu.Unlock()
		if f != nil {
			_ = f.Close()
		}
	}
	defer releaseHolder()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	yieldReady := make(chan struct{})
	serveDone := make(chan error, 1)
	go func() {
		close(yieldReady)
		serveDone <- ServeYield(ctx, dir, func(req YieldRequest) YieldResponse {
			if req.Takeover {
				t.Error("expected takeover=false")
			}
			releaseHolder()
			return YieldResponse{Yielded: true}
		})
	}()
	<-yieldReady

	// Wait until ServeYield has bound the endpoint, then acquire lock via yield.
	var acquired *os.File
	deadline := time.Now().Add(5 * time.Second)
	for {
		var aerr error
		acquired, aerr = AcquireDirLock(t.Context(), dir, false)
		if aerr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("AcquireDirLock never succeeded: %v", aerr)
		}
	}
	defer acquired.Close()

	// ServeYield must return cleanly after the caller acquires LockDir and closes conn.
	select {
	case serr := <-serveDone:
		if serr != nil {
			t.Fatalf("ServeYield returned error: %v", serr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ServeYield did not exit after yielding")
	}

	// While caller holds acquired lock, another LockDir must fail with ErrDirLocked.
	if _, err := LockDir(dir); !errors.Is(err, ErrDirLocked) {
		t.Fatalf("LockDir while CLI holds lock = %v, want ErrDirLocked", err)
	}
}

func TestAcquireDirLockBusyRefusalAndTakeoverOverride(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	holderLock, err := LockDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var lockMu sync.Mutex
	releaseHolder := func() {
		lockMu.Lock()
		f := holderLock
		holderLock = nil
		lockMu.Unlock()
		if f != nil {
			_ = f.Close()
		}
	}
	defer releaseHolder()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var busy atomic.Int32
	busy.Store(2)
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- ServeYield(ctx, dir, func(req YieldRequest) YieldResponse {
			n := int(busy.Load())
			if n > 0 && !req.Takeover {
				return YieldResponse{Yielded: false, Active: n}
			}
			releaseHolder()
			return YieldResponse{Yielded: true}
		})
	}()

	// Retry until listener is bound; must fail with *DesktopBusyError when takeover=false.
	var busyErr *DesktopBusyError
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err := AcquireDirLock(t.Context(), dir, false)
		if errors.As(err, &busyErr) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected DesktopBusyError, got %v", err)
		}
	}
	if busyErr.Active != 2 || !strings.Contains(busyErr.Error(), "2 active commands") || !strings.Contains(busyErr.Error(), "--takeover") {
		t.Fatalf("unexpected DesktopBusyError: %q", busyErr.Error())
	}

	// Single command phrasing check.
	oneErr := &DesktopBusyError{Active: 1}
	if !strings.Contains(oneErr.Error(), "1 active command;") {
		t.Fatalf("singular DesktopBusyError = %q", oneErr.Error())
	}

	// With takeover=true, holder yields and caller acquires the lock.
	acquired, err := AcquireDirLock(t.Context(), dir, true)
	if err != nil {
		t.Fatalf("AcquireDirLock(takeover=true): %v", err)
	}
	defer acquired.Close()

	select {
	case serr := <-serveDone:
		if serr != nil {
			t.Fatalf("ServeYield error: %v", serr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ServeYield did not exit after takeover")
	}
}

func TestAcquireDirLockNoYieldListenerFailsFast(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	lock, err := LockDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()

	start := time.Now()
	_, err = AcquireDirLock(t.Context(), dir, false)
	elapsed := time.Since(start)
	if !errors.Is(err, ErrDirLocked) {
		t.Fatalf("AcquireDirLock without listener = %v, want ErrDirLocked", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("AcquireDirLock without listener took %v, expected fast failure", elapsed)
	}
}

func TestAcquireDirLockConcurrentDoubleCLIContention(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	holderLock, err := LockDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var lockMu sync.Mutex
	releaseHolder := func() {
		lockMu.Lock()
		f := holderLock
		holderLock = nil
		lockMu.Unlock()
		if f != nil {
			_ = f.Close()
		}
	}
	defer releaseHolder()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- ServeYield(ctx, dir, func(YieldRequest) YieldResponse {
			releaseHolder()
			return YieldResponse{Yielded: true}
		})
	}()

	// Wait until yield endpoint is ready by polling dialYield once.
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, derr := dialYield(t.Context(), dir)
		if derr == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("yield listener never became dialable: %v", derr)
		}
	}

	var wg sync.WaitGroup
	results := make(chan error, 2)
	locks := make(chan *os.File, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f, aerr := AcquireDirLock(t.Context(), dir, false)
			if aerr == nil {
				locks <- f
			}
			results <- aerr
		}()
	}
	wg.Wait()
	close(results)
	close(locks)

	var wins, locked int
	for r := range results {
		switch {
		case r == nil:
			wins++
		case errors.Is(r, ErrDirLocked):
			locked++
		default:
			t.Errorf("unexpected contention error: %v", r)
		}
	}
	for f := range locks {
		_ = f.Close()
	}
	if wins != 1 || locked != 1 {
		t.Fatalf("concurrent CLI contention: wins=%d locked=%d, want 1 and 1", wins, locked)
	}
	select {
	case <-serveDone:
	case <-time.After(5 * time.Second):
		t.Fatal("ServeYield did not exit")
	}
}
