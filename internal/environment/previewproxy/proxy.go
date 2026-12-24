package previewproxy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/store"
)

const (
	grantCacheTTL      = 5 * time.Second
	sessionCacheTTL    = 5 * time.Second
	touchInterval      = 30 * time.Second
	sessionPollEvery   = 30 * time.Second
	maxIdleConnsHost   = 6
	idleConnTimeout    = 30 * time.Second
	responseHeaderWait = 30 * time.Second
)

type streamCancelKey struct{}

var errHandlerClosed = errors.New("previewproxy: handler closed")

// Config wires Handler.
type Config struct {
	Resolver         *OriginResolver
	Previews         *app.Previews
	SandboxDialer    execenv.Dialer
	LocalDialer      execenv.Dialer
	LocalProvisioner execenv.Provisioner
	SigningKey       []byte
	// LocalBootID binds local-identity preview cookies to this process's random
	// startup ID (empty for OIDC/multi-user deployments).
	LocalBootID string
	// WatchSession watches real-time revocation hints for sessionID (nil for local).
	WatchSession func(ctx context.Context, sessionID string, expires time.Time) <-chan struct{}
	// SessionAlive is the read-only non-renewing session liveness fallback
	// polled periodically while long-lived streams are open (nil for local).
	SessionAlive func(ctx context.Context, sessionID string) (bool, error)
	Hints        store.Hints
	Process      store.Process
	Clock        kernel.Clock
	Log          *slog.Logger
}

type cachedGrant struct {
	grant       domain.PreviewGrant
	fetchedAt   time.Time
	lastTouch   time.Time
	localRef    execenv.Ref
	ctx         context.Context
	cancel      context.CancelFunc
	transport   *http.Transport
	streams     map[*activeStream]struct{}
	invalidated bool
}

type activeStream struct {
	sessionID string
	cancel    context.CancelFunc
}

// Handler serves preview origins (ticket exchange + isolated reverse proxy).
type Handler struct {
	resolver         *OriginResolver
	previews         *app.Previews
	sandboxDialer    execenv.Dialer
	localDialer      execenv.Dialer
	localProvisioner execenv.Provisioner
	signer           cookieSigner
	watchSession     func(ctx context.Context, sessionID string, expires time.Time) <-chan struct{}
	sessionAlive     func(ctx context.Context, sessionID string) (bool, error)
	hints            store.Hints
	process          store.Process
	clock            kernel.Clock
	log              *slog.Logger

	mu         sync.Mutex
	closed     bool
	grants     map[string]*cachedGrant
	inFlight   map[string]map[*bool]struct{}
	sessions   map[string]time.Time // sessionID -> last confirmed alive time
	allGen     uint64
	sessionGen uint64
}

// NewHandler constructs a previewproxy Handler.
func NewHandler(cfg Config) *Handler {
	clk := cfg.Clock
	if clk == nil {
		clk = wallclock.Clock{}
	}
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	secure := cfg.Resolver != nil && cfg.Resolver.SecureCookie()
	localProv := cfg.LocalProvisioner
	if localProv == nil {
		if p, ok := cfg.LocalDialer.(execenv.Provisioner); ok {
			localProv = p
		}
	}
	return &Handler{
		resolver:         cfg.Resolver,
		previews:         cfg.Previews,
		sandboxDialer:    cfg.SandboxDialer,
		localDialer:      cfg.LocalDialer,
		localProvisioner: localProv,
		signer: cookieSigner{
			key:         append([]byte(nil), cfg.SigningKey...),
			secure:      secure,
			localBootID: cfg.LocalBootID,
		},
		watchSession: cfg.WatchSession,
		sessionAlive: cfg.SessionAlive,
		hints:        cfg.Hints,
		process:      cfg.Process,
		clock:        clk,
		log:          log,
		grants:       make(map[string]*cachedGrant),
		inFlight:     make(map[string]map[*bool]struct{}),
		sessions:     make(map[string]time.Time),
	}
}

// MatchesHost reports whether hostHeader belongs to the preview origin
// namespace and must be dispatched exclusively to this handler.
func (h *Handler) MatchesHost(hostHeader string) bool {
	if h == nil || h.resolver == nil {
		return false
	}
	_, matched := h.resolver.ParseHost(hostHeader)
	return matched
}

// WatchHints subscribes to preview and session revocation hints, immediately
// evicting cached grants, closing idle transports, and cancelling active
// WebSocket/SSE streams. Run in a background goroutine bound to server ctx.
func (h *Handler) WatchHints(ctx context.Context) {
	if h.hints == nil {
		return
	}
	ch := h.hints.Subscribe(ctx, app.PreviewHintTopic, identity.RevokedHint)
	for hint := range ch {
		switch hint.Topic {
		case app.PreviewHintTopic:
			h.InvalidatePreview(string(hint.Payload))
		case identity.RevokedHint:
			h.InvalidateSession(string(hint.Payload))
		case store.ResyncTopic:
			h.InvalidateAll()
		}
	}
}

// InvalidatePreview evicts previewID from cache, closes its idle transport
// connections, and cancels active streams immediately.
func (h *Handler) InvalidatePreview(previewID string) {
	h.mu.Lock()
	for stale := range h.inFlight[previewID] {
		*stale = true
	}
	cg := h.grants[previewID]
	delete(h.grants, previewID)
	var cancels []context.CancelFunc
	var tr *http.Transport
	if cg != nil {
		cg.invalidated = true
		tr = cg.transport
		if cg.cancel != nil {
			cancels = append(cancels, cg.cancel)
		}
		for st := range cg.streams {
			cancels = append(cancels, st.cancel)
		}
	}
	h.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	if tr != nil {
		tr.CloseIdleConnections()
	}
}

// InvalidateSession evicts sessionID from the session liveness cache, cancels
// all active streams belonging to sessionID, and closes idle connections across
// cached transports.
func (h *Handler) InvalidateSession(sessionID string) {
	if sessionID == "" {
		return
	}
	h.mu.Lock()
	h.sessionGen++
	delete(h.sessions, sessionID)
	var cancels []context.CancelFunc
	var transports []*http.Transport
	for _, cg := range h.grants {
		if cg.transport != nil {
			transports = append(transports, cg.transport)
		}
		for st := range cg.streams {
			if st.sessionID == sessionID {
				cancels = append(cancels, st.cancel)
			}
		}
	}
	h.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	for _, tr := range transports {
		tr.CloseIdleConnections()
	}
}

// InvalidateAll evicts all cached grants and session entries, cancels active
// streams, and closes all idle transports.
func (h *Handler) InvalidateAll() {
	h.clearAll(false)
}

// Close tears down all cached per-grant transports and active streams.
func (h *Handler) Close() {
	h.clearAll(true)
}

func (h *Handler) clearAll(markClosed bool) {
	h.mu.Lock()
	if markClosed {
		h.closed = true
	}
	h.allGen++
	h.sessionGen++
	old := h.grants
	h.grants = make(map[string]*cachedGrant)
	h.sessions = make(map[string]time.Time)
	var cancels []context.CancelFunc
	var transports []*http.Transport
	for _, cg := range old {
		cg.invalidated = true
		if cg.cancel != nil {
			cancels = append(cancels, cg.cancel)
		}
		for st := range cg.streams {
			cancels = append(cancels, st.cancel)
		}
		if cg.transport != nil {
			transports = append(transports, cg.transport)
		}
	}
	h.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	for _, tr := range transports {
		tr.CloseIdleConnections()
	}
}

// ServeHTTP handles preview origin requests.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.resolver == nil || !h.resolver.Enabled() {
		http.NotFound(w, r)
		return
	}
	previewID, matched := h.resolver.ParseHost(r.Host)
	if !matched || previewID == "" {
		http.NotFound(w, r)
		return
	}

	// Hard-block Service Worker script fetches unconditionally.
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Service-Worker")), "script") {
		addVary(w.Header(), "Service-Worker")
		http.Error(w, "service workers are forbidden on preview origins", http.StatusForbidden)
		return
	}

	if r.URL.Path == AuthPath {
		h.handleAuth(w, r, previewID)
		return
	}

	expectedOrigin := h.resolver.ExpectedOrigin(r.Host)
	if !checkOrigin(r, expectedOrigin) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}

	now := h.clock.Now()
	claims, err := h.signer.verify(r, previewID, now)
	if err != nil {
		http.Error(w, "preview authentication required", http.StatusUnauthorized)
		return
	}

	grant, cg, err := h.lookupGrant(r.Context(), previewID, now)
	if err != nil {
		if errors.Is(err, errHandlerClosed) {
			http.Error(w, "preview proxy closed", http.StatusServiceUnavailable)
			return
		}
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		h.log.ErrorContext(r.Context(), "previewproxy: lookup grant failed", "preview_id", previewID, "err", err)
		http.Error(w, "preview lookup failed", http.StatusBadGateway)
		return
	}
	if !grant.Active(now) || string(grant.Owner) != claims.Owner {
		h.InvalidatePreview(previewID)
		http.Error(w, "preview expired or revoked", http.StatusUnauthorized)
		return
	}
	if claims.SessionID != "" && h.sessionAlive != nil {
		alive, err := h.checkSessionAlive(r.Context(), claims.SessionID, now)
		if err != nil {
			h.log.WarnContext(r.Context(), "previewproxy: session alive check failed", "err", err)
			http.Error(w, "session verification unavailable", http.StatusServiceUnavailable)
			return
		}
		if !alive {
			h.InvalidateSession(claims.SessionID)
			http.Error(w, "session ended", http.StatusUnauthorized)
			return
		}
	}

	h.maybeTouchActive(r.Context(), cg, grant, now)
	h.proxyRequest(w, r, grant, cg, claims, expectedOrigin)
}

func (h *Handler) checkSessionAlive(ctx context.Context, sessionID string, now time.Time) (bool, error) {
	h.mu.Lock()
	if verifiedAt, ok := h.sessions[sessionID]; ok && now.Sub(verifiedAt) < sessionCacheTTL {
		h.mu.Unlock()
		return true, nil
	}
	gen := h.sessionGen
	h.mu.Unlock()

	alive, err := h.sessionAlive(ctx, sessionID)
	if err != nil {
		return false, err
	}
	h.mu.Lock()
	if alive {
		if h.sessionGen == gen {
			h.evictExpiredSessionsLocked(now)
			h.sessions[sessionID] = now
		}
	} else {
		delete(h.sessions, sessionID)
	}
	h.mu.Unlock()
	return alive, nil
}

func (h *Handler) evictExpiredSessionsLocked(now time.Time) {
	for id, ts := range h.sessions {
		if now.Sub(ts) >= sessionCacheTTL {
			delete(h.sessions, id)
		}
	}
}

func (h *Handler) evictExpiredGrantsLocked(now time.Time) ([]context.CancelFunc, []*http.Transport) {
	var (
		cancels    []context.CancelFunc
		transports []*http.Transport
	)
	for id, cg := range h.grants {
		if len(cg.streams) > 0 {
			continue
		}
		if !cg.grant.Active(now) || now.Sub(cg.fetchedAt) >= 10*grantCacheTTL {
			cg.invalidated = true
			delete(h.grants, id)
			if cg.cancel != nil {
				cancels = append(cancels, cg.cancel)
			}
			if cg.transport != nil {
				transports = append(transports, cg.transport)
			}
		}
	}
	return cancels, transports
}

func (h *Handler) handleAuth(w http.ResponseWriter, r *http.Request, previewID string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	addVary(w.Header(), "Service-Worker")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	nonce := strings.TrimSpace(r.URL.Query().Get("ticket"))
	if nonce == "" {
		http.Error(w, "missing ticket", http.StatusBadRequest)
		return
	}
	grant, ticket, err := h.previews.ConsumeTicket(r.Context(), nonce, previewID)
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrTicketInvalid), errors.Is(err, domain.ErrPreviewRevoked), errors.Is(err, domain.ErrPreviewExpired), errors.Is(err, store.ErrNotFound):
			http.Error(w, "preview ticket invalid or expired", http.StatusUnauthorized)
		default:
			h.log.ErrorContext(r.Context(), "previewproxy: consume ticket failed", "preview_id", previewID, "err", err)
			http.Error(w, "ticket exchange failed", http.StatusInternalServerError)
		}
		return
	}
	if err := domain.ValidateInitialPath(grant.InitialPath); err != nil {
		http.Error(w, "invalid preview target path", http.StatusBadRequest)
		return
	}
	cookie, err := h.signer.issue(grant.ID, ticket.Owner, ticket.SessionID, ticket.SessionExpiresAt, grant.ExpiresAt, h.clock.Now())
	if err != nil {
		h.log.ErrorContext(r.Context(), "previewproxy: issue cookie failed", "err", err)
		http.Error(w, "failed to issue preview cookie", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, cookie)
	http.Redirect(w, r, grant.InitialPath, http.StatusSeeOther)
}

func (h *Handler) lookupGrant(ctx context.Context, previewID string, now time.Time) (domain.PreviewGrant, *cachedGrant, error) {
	for {
		h.mu.Lock()
		if h.closed {
			h.mu.Unlock()
			return domain.PreviewGrant{}, nil, errHandlerClosed
		}
		cg := h.grants[previewID]
		if cg != nil && now.Sub(cg.fetchedAt) < grantCacheTTL {
			g := cg.grant
			h.mu.Unlock()
			return g, cg, nil
		}
		gen := h.allGen
		stale := new(bool)
		waiters := h.inFlight[previewID]
		if waiters == nil {
			waiters = make(map[*bool]struct{})
			h.inFlight[previewID] = waiters
		}
		waiters[stale] = struct{}{}
		h.mu.Unlock()

		g, err := h.previews.Get(ctx, previewID)
		if err != nil {
			h.removeInFlight(previewID, stale)
			return domain.PreviewGrant{}, nil, err
		}
		if !g.Active(now) {
			h.removeInFlight(previewID, stale)
			h.InvalidatePreview(previewID)
			return g, nil, nil
		}
		h.mu.Lock()
		h.removeInFlightLocked(previewID, stale)
		if h.closed {
			h.mu.Unlock()
			return domain.PreviewGrant{}, nil, errHandlerClosed
		}
		if h.allGen != gen || *stale {
			h.mu.Unlock()
			if err := ctx.Err(); err != nil {
				return domain.PreviewGrant{}, nil, err
			}
			now = h.clock.Now()
			continue
		}
		evictCancels, evictTransports := h.evictExpiredGrantsLocked(now)
		cg = h.grants[previewID]
		if cg == nil {
			gCtx, gCancel := context.WithCancel(context.WithoutCancel(ctx))
			cg = &cachedGrant{
				grant:     g,
				fetchedAt: now,
				ctx:       gCtx,
				cancel:    gCancel,
				streams:   make(map[*activeStream]struct{}),
			}
			cg.transport = h.newGrantTransport(g, cg)
			h.grants[previewID] = cg
		} else {
			cg.grant = g
			cg.fetchedAt = now
		}
		h.mu.Unlock()
		for _, fn := range evictCancels {
			fn()
		}
		for _, tr := range evictTransports {
			tr.CloseIdleConnections()
		}
		return g, cg, nil
	}
}

func (h *Handler) removeInFlight(previewID string, stale *bool) {
	h.mu.Lock()
	h.removeInFlightLocked(previewID, stale)
	h.mu.Unlock()
}

func (h *Handler) removeInFlightLocked(previewID string, stale *bool) {
	waiters := h.inFlight[previewID]
	if waiters == nil {
		return
	}
	delete(waiters, stale)
	if len(waiters) == 0 {
		delete(h.inFlight, previewID)
	}
}

func (h *Handler) newGrantTransport(g domain.PreviewGrant, cg *cachedGrant) *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return h.dialGrant(ctx, g, cg)
		},
		MaxIdleConnsPerHost:   maxIdleConnsHost,
		IdleConnTimeout:       idleConnTimeout,
		ResponseHeaderTimeout: responseHeaderWait,
		ForceAttemptHTTP2:     false,
		DisableCompression:    true,
	}
}

func (h *Handler) dialGrant(ctx context.Context, g domain.PreviewGrant, cg *cachedGrant) (net.Conn, error) {
	var (
		conn net.Conn
		err  error
	)
	switch g.TargetKind {
	case domain.TargetLocalHost:
		if h.localDialer == nil {
			return nil, execenv.ErrUnsupported
		}
		ref, rerr := h.localMachineRef(ctx, g, cg)
		if rerr != nil {
			return nil, rerr
		}
		conn, err = h.localDialer.DialLoopback(ctx, ref, g.Port)
	case domain.TargetSandbox:
		if h.sandboxDialer == nil {
			return nil, execenv.ErrUnsupported
		}
		lc := h.previews.Lifecycle()
		if lc == nil {
			return nil, app.ErrNoSandbox
		}
		opened, oerr := lc.AcquireAndOpen(ctx, app.AcquireReq{
			Owner:   g.Owner,
			WorldID: g.WorldID,
		})
		if oerr != nil {
			return nil, oerr
		}
		defer opened.Release()
		conn, err = h.sandboxDialer.DialLoopback(ctx, opened.World.Ref(), g.Port)
	default:
		return nil, execenv.ErrUnsupported
	}
	if err != nil {
		return nil, err
	}
	// Long-lived hijacked/streaming requests bind directly to their per-stream
	// context for instant teardown; regular pooled HTTP connections bind to the
	// grant context so keep-alive reuse works across requests without 502s.
	if _, perStream := ctx.Value(streamCancelKey{}).(bool); perStream {
		return newCancelConn(ctx, conn), nil
	}
	return newCancelConn(cg.ctx, conn), nil
}

func (h *Handler) localMachineRef(ctx context.Context, g domain.PreviewGrant, cg *cachedGrant) (execenv.Ref, error) {
	h.mu.Lock()
	cached := cg.localRef
	h.mu.Unlock()
	if cached.Handle != "" {
		return cached, nil
	}
	if h.localProvisioner == nil {
		return execenv.Ref{Provider: app.MachineProvider, Handle: string(g.MachineID)}, nil
	}
	ref, err := h.localProvisioner.Ensure(ctx, app.MachineKey(g.MachineID), execenv.Spec{Owner: g.Owner})
	if err != nil {
		return execenv.Ref{}, err
	}
	h.mu.Lock()
	cg.localRef = ref
	h.mu.Unlock()
	return ref, nil
}

func (h *Handler) maybeTouchActive(ctx context.Context, cg *cachedGrant, g domain.PreviewGrant, now time.Time) {
	if g.TargetKind != domain.TargetSandbox || g.WorldID == "" {
		return
	}
	lc := h.previews.Lifecycle()
	if lc == nil {
		return
	}
	h.mu.Lock()
	shouldTouch := cg.lastTouch.IsZero() || now.Sub(cg.lastTouch) >= touchInterval
	if shouldTouch {
		cg.lastTouch = now
	}
	h.mu.Unlock()
	if !shouldTouch {
		return
	}
	if err := lc.TouchActive(ctx, g.WorldID); err != nil {
		h.log.DebugContext(ctx, "previewproxy: touch active failed", "world_id", g.WorldID, "err", err)
	}
}

func (h *Handler) proxyRequest(w http.ResponseWriter, r *http.Request, g domain.PreviewGrant, cg *cachedGrant, claims cookieClaims, expectedOrigin string) {
	isWS := isWebSocketUpgrade(r)
	isSSE := strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream")
	isLongLived := isWS || isSSE

	reqCtx, cancel := context.WithCancel(r.Context())
	defer cancel()
	if isLongLived {
		reqCtx = context.WithValue(reqCtx, streamCancelKey{}, true)
	}

	// Register stream so revocation hints cancel it immediately.
	st := &activeStream{sessionID: claims.SessionID, cancel: cancel}
	h.mu.Lock()
	if h.closed || cg.invalidated {
		closed := h.closed
		h.mu.Unlock()
		if closed {
			http.Error(w, "preview proxy closed", http.StatusServiceUnavailable)
		} else {
			http.Error(w, "preview expired or revoked", http.StatusUnauthorized)
		}
		return
	}
	cg.streams[st] = struct{}{}
	tr := cg.transport
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(cg.streams, st)
		h.mu.Unlock()
	}()

	// Bind to process liveness hold for long-lived streams.
	if isLongLived && h.process != nil {
		var done func()
		reqCtx, done = h.process.Hold(reqCtx, "env:preview:"+g.ID)
		defer done()
	}

	// Acquire sandbox world hold for WebSocket or SSE streams through
	// AcquireAndOpen so creation/stop/reclaim fences and wakes are respected.
	if isLongLived && g.TargetKind == domain.TargetSandbox && g.WorldID != "" {
		if lc := h.previews.Lifecycle(); lc != nil {
			kind := domain.HoldIO
			if isWS {
				kind = domain.HoldPreviewWS
			}
			randSuffix := randomHex(8)
			hold := domain.Hold{
				WorldID:       g.WorldID,
				HoldKey:       fmt.Sprintf("%s:%s:%s", kind, g.ID, randSuffix),
				Kind:          kind,
				PreventsSleep: true,
				AttemptID:     "pv-" + randomHex(8),
			}
			opened, err := lc.AcquireAndOpen(reqCtx, app.AcquireReq{
				Owner:   g.Owner,
				WorldID: g.WorldID,
				Hold:    &hold,
			})
			if err != nil {
				http.Error(w, "preview world unavailable", http.StatusServiceUnavailable)
				return
			}
			defer opened.Release()
		}
	}

	// Monitor WatchSession + periodic 30s SessionAlive + grant expiry/revocation
	// on every proxied response (including WS, SSE, and long non-SSE HTTP streams)
	// so long-running responses terminate within <=30s even on lost hints.
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		h.watchLongLived(reqCtx, cancel, g, claims)
	}()
	defer func() {
		cancel()
		<-watchDone
	}()

	target := &url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", g.Port)}
	rp := &httputil.ReverseProxy{
		Transport: tr,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = r.Host
			sanitizeUpstreamRequest(pr.Out)
		},
		ModifyResponse: func(resp *http.Response) error {
			sanitizeUpstreamResponse(resp, expectedOrigin)
			return nil
		},
		ErrorHandler: func(rw http.ResponseWriter, req *http.Request, err error) {
			if errors.Is(err, context.Canceled) {
				return
			}
			addVary(rw.Header(), "Service-Worker")
			h.log.WarnContext(req.Context(), "previewproxy: upstream error", "preview_id", g.ID, "err", err)
			http.Error(rw, "preview upstream unreachable", http.StatusBadGateway)
		},
	}
	rp.ServeHTTP(w, r.WithContext(reqCtx))
}

func (h *Handler) watchLongLived(ctx context.Context, cancel context.CancelFunc, g domain.PreviewGrant, claims cookieClaims) {
	defer func() {
		if rec := recover(); rec != nil {
			h.log.ErrorContext(ctx, "previewproxy: stream watcher panic", "panic", rec)
			cancel()
		}
	}()
	var sessionCh <-chan struct{}
	if h.watchSession != nil && claims.SessionID != "" {
		var se time.Time
		if claims.SessionExpires > 0 {
			se = time.Unix(claims.SessionExpires, 0).UTC()
		}
		sessionCh = h.watchSession(ctx, claims.SessionID, se)
	}
	for {
		timer := h.clock.NewTimer(sessionPollEvery)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-sessionCh:
			timer.Stop()
			cancel()
			return
		case <-timer.C():
			now := h.clock.Now()
			if !g.Active(now) {
				cancel()
				return
			}
			latest, err := h.previews.Get(ctx, g.ID)
			if err != nil || !latest.Active(now) {
				cancel()
				return
			}
			if claims.SessionID != "" && h.sessionAlive != nil {
				alive, err := h.sessionAlive(ctx, claims.SessionID)
				if err != nil || !alive {
					h.InvalidateSession(claims.SessionID)
					cancel()
					return
				}
			}
		}
	}
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand read failure is unrecoverable
	}
	return hex.EncodeToString(b)
}

// cancelConn closes the underlying net.Conn immediately when ctx cancels so
// hijacked WebSocket or streaming responses tear down deterministically.
type cancelConn struct {
	net.Conn
	stop func() bool
}

func newCancelConn(ctx context.Context, c net.Conn) net.Conn {
	stop := context.AfterFunc(ctx, func() {
		_ = c.Close() // close-first teardown on cancellation
	})
	return &cancelConn{Conn: c, stop: stop}
}

func (c *cancelConn) Close() error {
	c.stop()
	return c.Conn.Close()
}
