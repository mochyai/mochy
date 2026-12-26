package catalogsync

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type fakeSender struct {
	fn func(ctx context.Context, r egress.Request) (*egress.Response, error)
}

func (f fakeSender) Ready(context.Context, egress.Target) egress.Readiness {
	return egress.Readiness{OK: true}
}

func (f fakeSender) Send(ctx context.Context, _ egress.Target, r egress.Request) (*egress.Response, error) {
	return f.fn(ctx, r)
}

func bodyOf(b []byte) func(func([]byte, error) bool) {
	return func(yield func([]byte, error) bool) {
		if len(b) > 0 {
			yield(b, nil)
		}
	}
}

func TestResolveURL(t *testing.T) {
	t.Parallel()
	if got := ResolveURL(""); got != DefaultURL {
		t.Fatalf("empty -> %q, want DefaultURL", got)
	}
	for _, off := range []string{"off", "OFF", "none", " None "} {
		if got := ResolveURL(off); got != "" {
			t.Fatalf("%q -> %q, want empty", off, got)
		}
	}
	if got := ResolveURL(" https://example.com/models.json "); got != "https://example.com/models.json" {
		t.Fatalf("custom -> %q", got)
	}
}

func TestSyncerRefreshETagCooldownAndFallback(t *testing.T) {
	t.Parallel()
	bundles := domain.NewBundleStore()
	other := domain.NewBundleStore()
	origCount := len(other.Current().BuiltinModels())

	clk := logicalclock.New(time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC))
	var calls atomic.Int32
	payload := []byte(`{"version":1,"catalog":[{"id":"remote-1","name":"Remote 1","context_window":128000}]}`)

	sender := fakeSender{fn: func(_ context.Context, r egress.Request) (*egress.Response, error) {
		n := calls.Add(1)
		switch n {
		case 1:
			return &egress.Response{
				Status: http.StatusOK,
				Header: http.Header{"Etag": []string{`"v1"`}},
				Body:   bodyOf(payload),
			}, nil
		case 2:
			if got := r.Header.Get("If-None-Match"); got != `"v1"` {
				t.Errorf("call 2 If-None-Match = %q, want %q", got, `"v1"`)
			}
			return &egress.Response{Status: http.StatusNotModified, Body: bodyOf(nil)}, nil
		case 3:
			// Corrupt JSON must not clobber the active bundle.
			return &egress.Response{Status: http.StatusOK, Body: bodyOf([]byte(`{bad`))}, nil
		default:
			return nil, errors.New("network down")
		}
	}}

	s := New("https://example.com/models.json", sender, clk, WithStore(bundles))
	s.minInterval = 30 * time.Second
	s.pollInterval = time.Hour

	// First refresh loads the remote bundle into this Syncer's store only.
	s.Refresh(t.Context())
	if got := bundles.Current().BuiltinModels(); len(got) != 1 || got[0].ID != "remote-1" {
		t.Fatalf("after 1st refresh: %+v", got)
	}
	if len(other.Current().BuiltinModels()) != origCount {
		t.Fatalf("refresh leaked into unrelated BundleStore")
	}

	// Within cooldown, second refresh is skipped.
	clk.AdvanceTo(clk.Now().Add(10 * time.Second))
	s.Refresh(t.Context())
	if calls.Load() != 1 {
		t.Fatalf("calls within cooldown = %d, want 1", calls.Load())
	}

	// After cooldown, 304 keeps the active bundle and ETag.
	clk.AdvanceTo(clk.Now().Add(30 * time.Second))
	s.Refresh(t.Context())
	if calls.Load() != 2 {
		t.Fatalf("calls after cooldown = %d, want 2", calls.Load())
	}

	// Corrupt payload and network errors leave active bundle untouched.
	clk.AdvanceTo(clk.Now().Add(31 * time.Second))
	s.Refresh(t.Context())
	clk.AdvanceTo(clk.Now().Add(31 * time.Second))
	s.Refresh(t.Context())
	if got := bundles.Current().BuiltinModels(); len(got) != 1 || got[0].ID != "remote-1" {
		t.Fatalf("after failed refreshes: %+v", got)
	}
}

func TestSyncerRunStopsOnCancel(t *testing.T) {
	t.Parallel()
	clk := logicalclock.New(time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC))
	called := make(chan struct{}, 1)
	sender := fakeSender{fn: func(context.Context, egress.Request) (*egress.Response, error) {
		select {
		case called <- struct{}{}:
		default:
		}
		return &egress.Response{Status: http.StatusNotModified, Body: bodyOf(nil)}, nil
	}}
	s := New("https://example.com/models.json", sender, clk)
	s.minInterval = 0
	s.pollInterval = time.Hour

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Run(ctx)
	}()

	<-called
	cancel()
	<-done
}
