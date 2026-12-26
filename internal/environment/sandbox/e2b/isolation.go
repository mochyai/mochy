package e2b

import (
	"context"
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
)

type isolationCache struct {
	status    execenv.DaemonStatus
	checkedAt time.Time
}

// InvalidateIsolationCache clears the cached DaemonStatus probe result.
func (p *Provider) InvalidateIsolationCache() {
	p.isoMu.Lock()
	p.isoCache = nil
	p.isoMu.Unlock()
}

// DaemonStatus reports shared E2B control-plane identity ("e2b:<apiURL>"),
// Firecracker runtime, and cached fail-closed isolation verification status.
// StrongIsolation is true ONLY when:
//  1. Control-plane reachability + API key auth succeeds (GET /v2/sandboxes?limit=1).
//  2. AllowPublicTraffic is false.
//  3. Either internet egress is disabled OR DenyOut covers all mandatory
//     private/CGNAT/link-local/metadata/loopback CIDRs.
func (p *Provider) DaemonStatus(ctx context.Context) (execenv.DaemonStatus, error) {
	now := p.clock.Now()
	p.isoMu.Lock()
	if p.isoCache != nil && now.Sub(p.isoCache.checkedAt) < p.cfg.IsolationCheckTTL {
		st := p.isoCache.status
		p.isoMu.Unlock()
		return st, nil
	}
	p.isoMu.Unlock()

	st := execenv.DaemonStatus{
		ID:               "e2b:" + p.cfg.apiBaseURL(),
		Runtimes:         []string{"firecracker"},
		ActiveRuntime:    "firecracker",
		UsesNamedVolumes: false, // E2B snapshots full microVM disk without Docker named volumes
	}

	if err := p.Ping(ctx); err != nil {
		st.IsolationError = err.Error()
		return st, err
	}

	if p.cfg.LegacyAPI {
		st.IsolationError = "e2b: legacy_api disables per-sandbox envd authentication and cannot satisfy strong isolation"
		p.storeIsoCache(st, now)
		return st, nil
	}
	if p.cfg.AllowPublicTraffic {
		st.IsolationError = "e2b: allow_public_traffic must be false for strong isolation"
		p.storeIsoCache(st, now)
		return st, nil
	}
	if p.cfg.internetAllowed() {
		if !denyOutCoversMandatory(p.cfg.DenyOut) {
			st.IsolationError = fmt.Sprintf("e2b: network_deny_out must cover all private, CGNAT, metadata, and loopback ranges (%s)", DefaultDenyOut)
			p.storeIsoCache(st, now)
			return st, nil
		}
		if detail, bad := allowOutOverlapsBlocked(p.cfg.AllowOut, p.cfg.DenyOut); bad {
			st.IsolationError = fmt.Sprintf("e2b: network_allow_out %s (allowOut overrides denyOut in E2B)", detail)
			p.storeIsoCache(st, now)
			return st, nil
		}
	}

	st.IsolationVerified = true
	st.StrongIsolation = true
	p.storeIsoCache(st, now)
	return st, nil
}

func (p *Provider) storeIsoCache(st execenv.DaemonStatus, now time.Time) {
	p.isoMu.Lock()
	p.isoCache = &isolationCache{status: st, checkedAt: now}
	p.isoMu.Unlock()
}
