package catalogsync

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

// DefaultURL is the canonical raw models.json in the main repository.
const DefaultURL = "https://raw.githubusercontent.com/mochyai/mochy/main/internal/model/domain/preset/models.json"

const (
	defaultMinInterval  = 30 * time.Second
	defaultPollInterval = 6 * time.Hour
	defaultTimeout      = 5 * time.Second
	defaultMaxBytes     = 512 << 10 // 512 KiB
)

// ResolveURL turns a configured URL (flag/env/config) into the effective sync
// URL: empty uses DefaultURL, "off"/"none" disables syncing (""), and any other
// non-empty value is used as-is.
func ResolveURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return DefaultURL
	}
	if strings.EqualFold(s, "off") || strings.EqualFold(s, "none") {
		return ""
	}
	return s
}

// Syncer periodically and on-demand fetches models.json from a remote URL
// and atomically updates its BundleStore. All errors are logged and leave
// the current bundle intact.
type Syncer struct {
	url          string
	sender       egress.Sender
	clk          kernel.Clock
	bundles      *domain.BundleStore
	minInterval  time.Duration
	pollInterval time.Duration
	timeout      time.Duration
	maxBytes     int64

	mu          sync.Mutex
	inFlight    bool
	lastAttempt time.Time
	etag        string
}

// Option configures a Syncer constructed by New.
type Option func(*Syncer)

// WithStore directs the Syncer to publish validated bundles into bundles.
// When omitted or nil, the Syncer uses a private local BundleStore.
func WithStore(bundles *domain.BundleStore) Option {
	return func(s *Syncer) {
		if bundles != nil {
			s.bundles = bundles
		}
	}
}

// New creates a Syncer that fetches rawURL through sender and publishes
// validated bundles into its BundleStore (configured via WithStore or a local
// store by default).
func New(rawURL string, sender egress.Sender, clk kernel.Clock, opts ...Option) *Syncer {
	s := &Syncer{
		url:          strings.TrimSpace(rawURL),
		sender:       sender,
		clk:          clk,
		bundles:      domain.NewBundleStore(),
		minInterval:  defaultMinInterval,
		pollInterval: defaultPollInterval,
		timeout:      defaultTimeout,
		maxBytes:     defaultMaxBytes,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// Refresh fetches the remote models.json if not already in flight and past the
// cooldown window. It is best-effort and never returns an error.
func (s *Syncer) Refresh(ctx context.Context) {
	if s == nil || s.url == "" || s.sender == nil {
		return
	}
	now := s.clk.Now()
	s.mu.Lock()
	if s.inFlight || (!s.lastAttempt.IsZero() && now.Sub(s.lastAttempt) < s.minInterval) {
		s.mu.Unlock()
		return
	}
	s.inFlight = true
	etag := s.etag
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.inFlight = false
		s.lastAttempt = s.clk.Now()
		s.mu.Unlock()
	}()

	newETag, changed, err := s.fetchOnce(ctx, etag)
	if err != nil {
		slog.WarnContext(ctx, "model: catalog sync failed; keeping current bundle", "url", s.url, "err", err)
		return
	}
	if newETag != "" {
		s.mu.Lock()
		s.etag = newETag
		s.mu.Unlock()
	}
	if changed {
		slog.InfoContext(ctx, "model: catalog bundle refreshed", "url", s.url, "models", len(s.bundles.Current().BuiltinModels()))
	}
}

// Run performs an initial refresh and then polls every pollInterval until ctx is cancelled.
func (s *Syncer) Run(ctx context.Context) {
	if s == nil || s.url == "" || s.sender == nil {
		return
	}
	s.Refresh(ctx)
	for {
		t := s.clk.NewTimer(s.pollInterval)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C():
			s.Refresh(ctx)
		}
	}
}

func (s *Syncer) fetchOnce(ctx context.Context, etag string) (string, bool, error) {
	fctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	hdr := make(http.Header)
	hdr.Set("Accept", "application/json")
	if etag != "" {
		hdr.Set("If-None-Match", etag)
	}
	resp, err := s.sender.Send(fctx, egress.Target{
		Location: egress.LocationServer,
	}, egress.Request{
		Method: http.MethodGet,
		URL:    s.url,
		Header: hdr,
	})
	if err != nil {
		return "", false, err
	}
	switch resp.Status {
	case http.StatusNotModified:
		drain(resp)
		return etag, false, nil
	case http.StatusOK:
		body, err := readBounded(resp, s.maxBytes)
		if err != nil {
			return "", false, err
		}
		if err := s.bundles.Apply(body); err != nil {
			return "", false, err
		}
		return resp.Header.Get("ETag"), true, nil
	default:
		drain(resp)
		return "", false, fmt.Errorf("unexpected HTTP status %d", resp.Status)
	}
}

func readBounded(resp *egress.Response, limit int64) ([]byte, error) {
	var out []byte
	for chunk, err := range resp.Body {
		if err != nil {
			return nil, err
		}
		if int64(len(out))+int64(len(chunk)) > limit {
			return nil, fmt.Errorf("response exceeds %d bytes", limit)
		}
		out = append(out, chunk...)
	}
	return out, nil
}

func drain(resp *egress.Response) {
	for range resp.Body {
		break
	}
}
