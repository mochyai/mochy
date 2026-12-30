package previewproxy

import (
	"context"
	"net/http"
	"time"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
)

// InvalidatePreview evicts previewID from cache, marks any in-flight lookups
// for previewID stale, closes its idle transport connections, and cancels
// active streams immediately.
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
	if h.resolver != nil {
		h.resolver.ReleasePreview(previewID)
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

// InvalidateMachine evicts cached local machine refs and grants targeting
// machineID, cancels their active streams, and closes idle connections.
func (h *Handler) InvalidateMachine(machineID kernel.MachineID) {
	if machineID == "" {
		return
	}
	h.mu.Lock()
	var cancels []context.CancelFunc
	var transports []*http.Transport
	for id, cg := range h.grants {
		if cg.grant.TargetKind != domain.TargetLocalHost || cg.grant.MachineID != machineID {
			continue
		}
		for stale := range h.inFlight[id] {
			*stale = true
		}
		cg.localRef = execenv.Ref{}
		cg.invalidated = true
		delete(h.grants, id)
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
	if h.resolver != nil {
		h.resolver.ReleaseAll()
	}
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

func (h *Handler) lookupGrant(ctx context.Context, previewID string, now time.Time) (domain.PreviewGrant, *cachedGrant, time.Time, error) {
	for {
		h.mu.Lock()
		if h.closed {
			h.mu.Unlock()
			return domain.PreviewGrant{}, nil, now, errHandlerClosed
		}
		cg := h.grants[previewID]
		if cg != nil && now.Sub(cg.fetchedAt) < grantCacheTTL {
			g := cg.grant
			h.mu.Unlock()
			return g, cg, now, nil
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
			return domain.PreviewGrant{}, nil, now, err
		}
		if !g.Active(now) {
			h.removeInFlight(previewID, stale)
			h.InvalidatePreview(previewID)
			return g, nil, now, nil
		}
		h.mu.Lock()
		h.removeInFlightLocked(previewID, stale)
		if h.closed {
			h.mu.Unlock()
			return domain.PreviewGrant{}, nil, now, errHandlerClosed
		}
		if h.allGen != gen || *stale {
			h.mu.Unlock()
			if err := ctx.Err(); err != nil {
				return domain.PreviewGrant{}, nil, now, err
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
			cg.localRef = execenv.Ref{}
		}
		h.mu.Unlock()
		for _, fn := range evictCancels {
			fn()
		}
		for _, tr := range evictTransports {
			tr.CloseIdleConnections()
		}
		return g, cg, now, nil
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
