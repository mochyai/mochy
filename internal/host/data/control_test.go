package data

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/testkit"
)

// shortDir keeps control.sock under the unix socket path limit.
func shortDir(t *testing.T) *Dir {
	t.Helper()
	p, err := os.MkdirTemp("", "sdt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(p) })
	d, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestTryLockExclusive(t *testing.T) {
	d := shortDir(t)
	release, err := d.TryLock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.TryLock(); !errors.Is(err, app.ErrInstanceLocked) {
		t.Fatalf("second TryLock: %v, want ErrInstanceLocked", err)
	}
	release()
	again, err := d.TryLock()
	if err != nil {
		t.Fatalf("TryLock after release: %v", err)
	}
	again()
}

// listen serves d until the test ends and waits until the endpoint is bound.
func listen(t *testing.T, d *Dir, serve func(app.OpenWindow) error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Listen(ctx, serve) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Listen: %v", err)
		}
	})
	testkit.Eventually(t, "control endpoint accepts connections", 10*time.Second, func() bool {
		return probeControl(t, d)
	})
}

func TestAskAcknowledged(t *testing.T) {
	d := shortDir(t)
	prepareControlBeforeListen(t, d)
	got := make(chan app.OpenWindow, 1)
	listen(t, d, func(w app.OpenWindow) error { got <- w; return nil })
	ctx, cancel := context.WithTimeout(t.Context(), app.ControlTimeout)
	defer cancel()
	args := []string{"a", "b c"}
	if err := d.Ask(ctx, app.OpenWindow{Args: args}); err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if w := <-got; !slices.Equal(w.Args, args) {
		t.Errorf("served %q, want %q", w.Args, args)
	}
	checkControlPermissions(t, d)
}

func TestAskNotResponding(t *testing.T) {
	tests := []struct {
		name  string
		serve func(app.OpenWindow) error // nil: nobody listens
	}{
		{name: "no listener"},
		{name: "handler refuses", serve: func(app.OpenWindow) error { return errors.New("no shell") }},
		{name: "handler hangs", serve: func(app.OpenWindow) error { time.Sleep(time.Second); return nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := shortDir(t)
			if tt.serve != nil {
				listen(t, d, tt.serve)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
			defer cancel()
			start := time.Now()
			if err := d.Ask(ctx, app.OpenWindow{}); !errors.Is(err, app.ErrNotResponding) {
				t.Fatalf("Ask: %v, want ErrNotResponding", err)
			}
			if el := time.Since(start); el > 800*time.Millisecond {
				t.Errorf("Ask took %v past its 300ms deadline", el)
			}
		})
	}
}
