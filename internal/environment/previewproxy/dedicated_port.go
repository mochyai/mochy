package previewproxy

import (
	"context"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/mochyai/mochy/internal/environment/app"
)

// SetPreviewPorts updates the bound HTTP ports used for OriginDedicatedPort
// previews (for example when bound with port :0).
func (r *OriginResolver) SetPreviewPorts(ports []uint16) {
	if r == nil || r.mode != OriginDedicatedPort {
		return
	}
	var cleaned []uint16
	for _, p := range ports {
		if p != 0 && !slices.Contains(cleaned, p) {
			cleaned = append(cleaned, p)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ports = cleaned
	for port, id := range r.previewByPort {
		if !slices.Contains(cleaned, port) {
			delete(r.previewByPort, port)
			if r.portByPreview[id] == port {
				delete(r.portByPreview, id)
			}
		}
	}
}

func (r *OriginResolver) hasPorts() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.ports) > 0
}

func (r *OriginResolver) hasPort(port uint16) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Contains(r.ports, port)
}

func (r *OriginResolver) portForDisplay(previewID string) uint16 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.portByPreview[previewID]; ok {
		return p
	}
	if len(r.ports) > 0 {
		return r.ports[0]
	}
	return 0
}

func (r *OriginResolver) dedicatedHost(requestHost string) string {
	if r.fixedHost != "" {
		return r.fixedHost
	}
	if h := normalizeRequestHost(requestHost); h != "" {
		return h
	}
	return "localhost"
}

// formatDedicatedHTTPOrigin builds a canonical http:// origin for a dedicated
// preview port, omitting the default HTTP port 80 so it matches browser Origin
// headers and Host headers.
func formatDedicatedHTTPOrigin(host string, port uint16) string {
	if port == 80 {
		if strings.Contains(host, ":") {
			return "http://[" + host + "]"
		}
		return "http://" + host
	}
	return "http://" + net.JoinHostPort(host, strconv.FormatUint(uint64(port), 10))
}

// allocateDedicatedPort claims a dedicated port for previewID (reusing its
// existing binding if already assigned, evicting inactive holders outside the
// mutex when the pool is full, and never overwriting an active preview).
func (r *OriginResolver) allocateDedicatedPort(ctx context.Context, previewID string) (uint16, error) {
	r.mu.Lock()
	if len(r.ports) == 0 {
		r.mu.Unlock()
		return 0, app.ErrPreviewsDisabled
	}
	if p, ok := r.portByPreview[previewID]; ok {
		r.mu.Unlock()
		return p, nil
	}
	for _, p := range r.ports {
		if r.previewByPort[p] == "" {
			r.portByPreview[previewID] = p
			r.previewByPort[p] = previewID
			r.mu.Unlock()
			return p, nil
		}
	}
	holders := make([]string, 0, len(r.ports))
	for _, p := range r.ports {
		if h := r.previewByPort[p]; h != "" {
			holders = append(holders, h)
		}
	}
	grantActive := r.grantActive
	r.mu.Unlock()

	var stale []string
	if grantActive != nil {
		for _, h := range holders {
			if !grantActive(ctx, h) {
				stale = append(stale, h)
			}
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.ports) == 0 {
		return 0, app.ErrPreviewsDisabled
	}
	if p, ok := r.portByPreview[previewID]; ok {
		return p, nil
	}
	for _, h := range stale {
		if p, ok := r.portByPreview[h]; ok && r.previewByPort[p] == h {
			delete(r.portByPreview, h)
			delete(r.previewByPort, p)
		}
	}
	for _, p := range r.ports {
		if r.previewByPort[p] == "" {
			r.portByPreview[previewID] = p
			r.previewByPort[p] = previewID
			return p, nil
		}
	}
	return 0, app.ErrPreviewPortsExhausted
}

// PreviewForPort returns the previewID currently assigned to dedicated port,
// or "" if unbound.
func (r *OriginResolver) PreviewForPort(port uint16) string {
	if r == nil || r.mode != OriginDedicatedPort || port == 0 {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.previewByPort[port]
}

// EnsurePortPreview verifies that boundPort is assigned to previewID, or binds
// it when boundPort is currently free (allowing an open browser tab with a
// valid signed port-scoped cookie to survive a single-server restart without
// ever routing into a different preview that claimed the port).
func (r *OriginResolver) EnsurePortPreview(port uint16, previewID string) bool {
	if r == nil || r.mode != OriginDedicatedPort || port == 0 || !validLabel(previewID) {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !slices.Contains(r.ports, port) {
		return false
	}
	if cur := r.previewByPort[port]; cur != "" {
		return cur == previewID
	}
	if otherPort, ok := r.portByPreview[previewID]; ok && otherPort != port {
		return false
	}
	r.previewByPort[port] = previewID
	r.portByPreview[previewID] = port
	return true
}

// ReleasePreview frees any dedicated port currently assigned to previewID.
func (r *OriginResolver) ReleasePreview(previewID string) {
	if r == nil || r.mode != OriginDedicatedPort || previewID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.portByPreview[previewID]; ok {
		delete(r.portByPreview, previewID)
		if r.previewByPort[p] == previewID {
			delete(r.previewByPort, p)
		}
	}
}

// ReleaseAll clears all in-memory dedicated port assignments.
func (r *OriginResolver) ReleaseAll() {
	if r == nil || r.mode != OriginDedicatedPort {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	clear(r.portByPreview)
	clear(r.previewByPort)
}

// ExpectedDedicatedOrigin validates hostHeader on a dedicated plain-HTTP
// preview listener bound to boundPort and returns its canonical Origin.
// When boundPort is 80, both omitted-port Host headers ("example.com") and
// explicit ":80" headers ("example.com:80") are accepted and normalized to
// "http://example.com".
func (r *OriginResolver) ExpectedDedicatedOrigin(hostHeader string, boundPort uint16) (string, bool) {
	if r == nil || r.mode != OriginDedicatedPort || boundPort == 0 || !r.hasPort(boundPort) {
		return "", false
	}
	raw := strings.ToLower(strings.TrimSpace(hostHeader))
	if raw == "" {
		return "", false
	}
	host, portStr, err := net.SplitHostPort(raw)
	if err == nil {
		port, perr := strconv.ParseUint(portStr, 10, 16)
		if perr != nil || uint16(port) != boundPort {
			return "", false
		}
		norm := normalizeRequestHost(host)
		if norm == "" {
			return "", false
		}
		return formatDedicatedHTTPOrigin(norm, boundPort), true
	}
	if boundPort != 80 {
		return "", false
	}
	norm := normalizeRequestHost(raw)
	if norm == "" {
		return "", false
	}
	return formatDedicatedHTTPOrigin(norm, 80), true
}
