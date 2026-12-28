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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	machineapp "github.com/mochyai/mochy/internal/machine/app"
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
	return &Handler{
		resolver:         cfg.Resolver,
		previews:         cfg.Previews,
		sandboxDialer:    cfg.SandboxDialer,
		localDialer:      cfg.LocalDialer,
		localProvisioner: cfg.LocalProvisioner,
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

// ServeHTTP handles preview origin requests on the main listener (domain or
// loopback subdomain modes).
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, 0)
}

// DedicatedPortHandler returns an http.Handler for one dedicated preview
// listener port (--preview-listen). Each active preview claims its own port
// from the configured pool and authenticates with a port-scoped cookie.
func (h *Handler) DedicatedPortHandler(boundPort uint16) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if boundPort == 0 {
			http.NotFound(w, r)
			return
		}
		h.serve(w, r, boundPort)
	})
}

func (h *Handler) serve(w http.ResponseWriter, r *http.Request, boundPort uint16) {
	dedicated := boundPort > 0
	if h == nil || h.resolver == nil || !h.resolver.Enabled() || h.resolver.IsDedicatedPort() != dedicated {
		http.NotFound(w, r)
		return
	}

	var (
		previewID      string
		expectedOrigin string
	)
	if dedicated {
		var ok bool
		expectedOrigin, ok = h.resolver.ExpectedDedicatedOrigin(r.Host, boundPort)
		if !ok {
			http.NotFound(w, r)
			return
		}
	} else {
		var matched bool
		previewID, matched = h.resolver.ParseHost(r.Host)
		if !matched || previewID == "" {
			http.NotFound(w, r)
			return
		}
		expectedOrigin = h.resolver.ExpectedOrigin(r.Host)
	}

	// Hard-block Service Worker script fetches unconditionally.
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Service-Worker")), "script") {
		addVary(w.Header(), "Service-Worker")
		http.Error(w, "service workers are forbidden on preview origins", http.StatusForbidden)
		return
	}

	if r.URL.Path == AuthPath {
		if dedicated {
			previewID = h.resolver.PreviewForPort(boundPort)
			if previewID == "" {
				http.Error(w, "preview ticket invalid or expired", http.StatusUnauthorized)
				return
			}
		}
		h.handleAuth(w, r, previewID, boundPort)
		return
	}

	if !checkOrigin(r, expectedOrigin) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}

	now := h.clock.Now()
	var (
		claims cookieClaims
		err    error
	)
	if dedicated {
		claims, err = h.signer.verifyPort(r, boundPort, now)
		if err == nil && !h.resolver.EnsurePortPreview(boundPort, claims.PreviewID) {
			err = errInvalidCookie
		}
		previewID = claims.PreviewID
	} else {
		claims, err = h.signer.verify(r, previewID, now)
	}
	if err != nil {
		http.Error(w, "preview authentication required", http.StatusUnauthorized)
		return
	}

	h.serveAuthenticatedPreview(w, r, previewID, claims, expectedOrigin, now)
}

func (h *Handler) serveAuthenticatedPreview(w http.ResponseWriter, r *http.Request, previewID string, claims cookieClaims, expectedOrigin string, now time.Time) {
	grant, cg, now, err := h.lookupGrant(r.Context(), previewID, now)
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
	if cg == nil || !grant.Active(now) || string(grant.Owner) != claims.Owner {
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

	if err := h.previews.CheckAccess(r.Context(), grant); err != nil {
		if errors.Is(err, app.ErrSandboxLocked) {
			http.Error(w, previewAccessErrorMessage(r, claims.Lang, true), http.StatusForbidden)
			return
		}
		h.log.WarnContext(r.Context(), "previewproxy: sandbox access check failed", "err", err)
		http.Error(w, previewAccessErrorMessage(r, claims.Lang, false), http.StatusServiceUnavailable)
		return
	}
	h.maybeTouchActive(r.Context(), cg, grant, now)
	h.proxyRequest(w, r, grant, cg, claims, expectedOrigin)
}

func normalizePreviewLang(raw string) string {
	switch strings.TrimSpace(raw) {
	case "zh-CN":
		return "zh-CN"
	case "en":
		return "en"
	default:
		return ""
	}
}

func previewAccessErrorMessage(r *http.Request, cookieLang string, locked bool) string {
	isZh := false
	switch cookieLang {
	case "zh-CN":
		isZh = true
	case "en":
		isZh = false
	default:
		isZh = prefersChinese(r.Header.Get("Accept-Language"))
	}
	if isZh {
		if locked {
			return app.ErrSandboxLocked.Error()
		}
		return "暂时无法检查沙箱访问权限"
	}
	if locked {
		return "Cloud sandboxes are currently unavailable for this account"
	}
	return "Unable to check sandbox access right now"
}

// prefersChinese returns true only when Accept-Language's highest-priority
// language tag (with q > 0) has primary subtag "zh". Empty headers and all
// non-zh languages default to English, matching the frontend and desktop rule.
func prefersChinese(header string) bool {
	bestLang := ""
	bestQ := -1.0
	for part := range strings.SplitSeq(header, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		tag, params, _ := strings.Cut(part, ";")
		tag = strings.ToLower(strings.TrimSpace(tag))
		if tag == "" {
			continue
		}
		q := 1.0
		if params != "" {
			for param := range strings.SplitSeq(params, ";") {
				k, v, ok := strings.Cut(strings.TrimSpace(param), "=")
				if !ok || !strings.EqualFold(strings.TrimSpace(k), "q") {
					continue
				}
				if parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
					q = parsed
				}
			}
		}
		if q <= 0 {
			continue
		}
		primary, _, _ := strings.Cut(tag, "-")
		if primary != "" && q > bestQ {
			bestQ = q
			bestLang = primary
		}
	}
	return bestLang == "zh"
}

func (h *Handler) handleAuth(w http.ResponseWriter, r *http.Request, previewID string, boundPort uint16) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	addVary(w.Header(), "Service-Worker")
	// Only GET may consume a single-use ticket; HEAD probes must never burn it.
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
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
	lang := normalizePreviewLang(r.URL.Query().Get("lang"))
	cookie, err := h.signer.issue(grant.ID, boundPort, ticket.Owner, ticket.SessionID, ticket.SessionExpiresAt, grant.ExpiresAt, h.clock.Now(), lang)
	if err != nil {
		h.log.ErrorContext(r.Context(), "previewproxy: issue cookie failed", "err", err)
		http.Error(w, "failed to issue preview cookie", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, cookie)
	http.Redirect(w, r, grant.InitialPath, http.StatusSeeOther)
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
		if err != nil {
			h.mu.Lock()
			if cg.localRef == ref {
				cg.localRef = execenv.Ref{}
			}
			h.mu.Unlock()
			if errors.Is(err, execenv.ErrNotFound) {
				h.InvalidateMachine(g.MachineID)
			}
		}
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
	var machineRevokeCh <-chan store.Hint
	if g.TargetKind == domain.TargetLocalHost && h.hints != nil && g.Owner != "" {
		machineRevokeCh = h.hints.Subscribe(ctx, machineapp.RevokedTopic(g.Owner))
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
		case _, ok := <-machineRevokeCh:
			timer.Stop()
			if !ok {
				machineRevokeCh = nil
				continue
			}
			h.InvalidateMachine(g.MachineID)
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
			if err := h.previews.CheckAccess(ctx, latest); err != nil {
				if !errors.Is(err, app.ErrSandboxLocked) {
					h.log.WarnContext(ctx, "previewproxy: recheck access", "err", err)
				}
				cancel()
				return
			}
			if g.TargetKind == domain.TargetLocalHost && h.localProvisioner != nil {
				if _, err := h.localProvisioner.Ensure(ctx, app.MachineKey(g.MachineID), execenv.Spec{Owner: g.Owner}); err != nil {
					h.InvalidateMachine(g.MachineID)
					cancel()
					return
				}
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
