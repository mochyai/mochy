package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
)

const (
	defaultPreviewTTL = 2 * time.Hour
	maxPreviewTTL     = 24 * time.Hour
	defaultTicketTTL  = 60 * time.Second
)

var (
	// ErrPreviewsDisabled is returned when no preview origin is configured.
	ErrPreviewsDisabled = errors.New("environment: previews are disabled on this server")
	// ErrPreviewPortForbidden is returned when a local_host preview targets
	// Mochy's own listen port.
	ErrPreviewPortForbidden = errors.New("environment: previewing the server's own listen port is forbidden")
	// ErrPreviewTargetUnsupported means the selected target cannot accept previews.
	ErrPreviewTargetUnsupported = errors.New("environment: preview target unavailable or device update required")
	// ErrPreviewPortsExhausted is returned when every configured dedicated
	// preview port is currently held by an active preview grant.
	ErrPreviewPortsExhausted = errors.New("environment: all configured preview ports are currently in use")
)

// PreviewsConfig wires the Previews service.
type PreviewsConfig struct {
	DB               store.DB
	Store            PreviewsStore
	Lifecycle        *Lifecycle
	Machines         Machines
	SelfListenPort   uint16
	SelfPreviewPorts []uint16
	// AuthURL validates availability (when ticket == "") and constructs the
	// preview auth exchange URL (when ticket != "") for previewID and requestHost.
	AuthURL    func(ctx context.Context, previewID, ticket, requestHost string) (string, error)
	OnRevoke   func(previewID string)
	Clock      kernel.Clock
	DefaultTTL time.Duration
	TicketTTL  time.Duration
}

// Previews manages preview grants and single-use open tickets across sandbox
// worlds and machines' loopback ports.
type Previews struct {
	db               store.DB
	store            PreviewsStore
	lifecycle        *Lifecycle
	machines         Machines
	selfListenPort   atomic.Uint32
	selfPreviewPorts atomic.Pointer[[]uint16]
	authURL          func(ctx context.Context, previewID, ticket, requestHost string) (string, error)
	onRevoke         atomic.Pointer[func(string)]
	clock            kernel.Clock
	defaultTTL       time.Duration
	ticketTTL        time.Duration
}

// NewPreviews constructs a Previews service.
func NewPreviews(cfg PreviewsConfig) *Previews {
	p := &Previews{
		db:         cfg.DB,
		store:      cfg.Store,
		lifecycle:  cfg.Lifecycle,
		machines:   cfg.Machines,
		authURL:    cfg.AuthURL,
		clock:      cfg.Clock,
		defaultTTL: cfg.DefaultTTL,
		ticketTTL:  cfg.TicketTTL,
	}
	if cfg.OnRevoke != nil {
		p.SetOnRevoke(cfg.OnRevoke)
	}
	p.selfListenPort.Store(uint32(cfg.SelfListenPort))
	p.SetSelfPreviewPorts(cfg.SelfPreviewPorts)
	if p.defaultTTL <= 0 {
		p.defaultTTL = defaultPreviewTTL
	}
	if p.ticketTTL <= 0 {
		p.ticketTTL = defaultTicketTTL
	}
	return p
}

// SetSelfListenPort updates the server's bound listen port so local_host
// previews cannot target Mochy itself when bound with port :0.
func (s *Previews) SetSelfListenPort(port uint16) {
	if s == nil || port == 0 {
		return
	}
	s.selfListenPort.Store(uint32(port))
}

// SetSelfPreviewPorts updates the server's bound dedicated preview listener
// ports so local_host previews cannot recursively target Mochy's own ports.
func (s *Previews) SetSelfPreviewPorts(ports []uint16) {
	if s == nil {
		return
	}
	var cleaned []uint16
	for _, p := range ports {
		if p != 0 && !slices.Contains(cleaned, p) {
			cleaned = append(cleaned, p)
		}
	}
	s.selfPreviewPorts.Store(&cleaned)
}

// SetOnRevoke registers a synchronous same-process revocation callback invoked
// right after a grant revocation commits so local proxy caches evict before
// Revoke returns (peer instances invalidate via PreviewHintTopic).
func (s *Previews) SetOnRevoke(fn func(previewID string)) {
	if s == nil {
		return
	}
	if fn == nil {
		s.onRevoke.Store(nil)
		return
	}
	s.onRevoke.Store(&fn)
}

func (s *Previews) notifyRevoke(id string) {
	if fn := s.onRevoke.Load(); fn != nil && *fn != nil {
		(*fn)(id)
	}
}

// CreatePreviewReq requests a new preview grant.
type CreatePreviewReq struct {
	TargetKind            domain.TargetKind
	WorldID               string
	MachineID             kernel.MachineID
	Port                  uint16
	InitialPath           string
	Title                 string
	TTL                   time.Duration
	CallerBoundary        domain.Boundary
	CallerMountedWorlds   []string
	CallerMountedMachines []kernel.MachineID
}

// Create creates and persists a validated preview grant for p.
func (s *Previews) Create(ctx context.Context, p kernel.Principal, req CreatePreviewReq) (domain.PreviewGrant, error) {
	grant, err := s.newGrant(ctx, p, req)
	if err != nil {
		return domain.PreviewGrant{}, err
	}
	if err := s.store.Create(ctx, grant); err != nil {
		return domain.PreviewGrant{}, err
	}
	return grant, nil
}

// Open reports whether it reused an active grant without extending its lifetime.
func (s *Previews) Open(ctx context.Context, p kernel.Principal, req CreatePreviewReq) (domain.PreviewGrant, bool, error) {
	grant, err := s.newGrant(ctx, p, req)
	if err != nil {
		return domain.PreviewGrant{}, false, err
	}
	opened, err := s.store.Open(ctx, grant)
	return opened, err == nil && opened.ID != grant.ID, err
}

func (s *Previews) newGrant(ctx context.Context, p kernel.Principal, req CreatePreviewReq) (domain.PreviewGrant, error) {
	if s.authURL == nil {
		return domain.PreviewGrant{}, ErrPreviewsDisabled
	}
	if req.Port == 0 {
		return domain.PreviewGrant{}, domain.ErrInvalidPreviewPort
	}
	initialPath := strings.TrimSpace(req.InitialPath)
	if initialPath == "" {
		initialPath = "/"
	}
	if err := domain.ValidateInitialPath(initialPath); err != nil {
		return domain.PreviewGrant{}, err
	}

	ttl := req.TTL
	if ttl <= 0 {
		ttl = s.defaultTTL
	}
	if ttl > maxPreviewTTL {
		ttl = maxPreviewTTL
	}

	target, err := s.authorizeTarget(ctx, p, req)
	if err != nil {
		return domain.PreviewGrant{}, err
	}

	now := s.clock.Now()
	// Lowercase hex preview ID so it is DNS-label safe (<preview_id>.<domain>).
	id := "pv" + randomHex(10)
	if _, err := s.authURL(ctx, id, "", ""); err != nil {
		return domain.PreviewGrant{}, err
	}

	grant := domain.PreviewGrant{
		ID:          id,
		TargetKind:  target.TargetKind,
		WorldID:     target.WorldID,
		MachineID:   target.MachineID,
		Owner:       p.Owner,
		Port:        req.Port,
		InitialPath: initialPath,
		Title:       strings.TrimSpace(req.Title),
		ExpiresAt:   now.Add(ttl),
		CreatedAt:   now,
	}
	return grant, nil
}

func (s *Previews) authorizeTarget(ctx context.Context, p kernel.Principal, req CreatePreviewReq) (CreatePreviewReq, error) {
	kind := req.TargetKind
	if kind == "" {
		if req.MachineID != "" && req.WorldID == "" {
			kind = domain.TargetLocalHost
		} else {
			kind = domain.TargetSandbox
		}
	}

	var (
		worldID   string
		machineID kernel.MachineID
	)
	switch kind {
	case domain.TargetLocalHost:
		if req.CallerBoundary.IsIsolated() && !slices.Contains(req.CallerMountedMachines, req.MachineID) {
			return CreatePreviewReq{}, domain.ErrIsolatedBoundaryRefused
		}
		if s.machines == nil || req.MachineID == "" {
			return CreatePreviewReq{}, ErrPreviewTargetUnsupported
		}
		m, err := s.machines.Machine(ctx, req.MachineID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return CreatePreviewReq{}, fmt.Errorf("%w: %s", ErrUnknownEnvironment, req.MachineID)
			}
			return CreatePreviewReq{}, err
		}
		if m.Owner() != p.Owner || m.Revoked() {
			return CreatePreviewReq{}, domain.ErrForeignOwner
		}
		if !machinedomain.SupportsPreview(m.Origin(), m.ProtocolVersion(), m.Capabilities()) {
			return CreatePreviewReq{}, ErrPreviewTargetUnsupported
		}
		if m.Origin() == machinedomain.OriginLocal {
			if selfPort := uint16(s.selfListenPort.Load()); selfPort != 0 && req.Port == selfPort {
				return CreatePreviewReq{}, ErrPreviewPortForbidden
			}
			if previewPorts := s.selfPreviewPorts.Load(); previewPorts != nil && slices.Contains(*previewPorts, req.Port) {
				return CreatePreviewReq{}, ErrPreviewPortForbidden
			}
		}
		machineID = m.ID()
	case domain.TargetSandbox:
		if s.lifecycle == nil {
			return CreatePreviewReq{}, ErrNoSandbox
		}
		w, err := s.lifecycle.resolveOwnedWorld(ctx, p, req.WorldID)
		if err != nil {
			return CreatePreviewReq{}, err
		}
		scope := domain.SandboxScope{
			Auth:          s.lifecycle.plan.Auth,
			Owner:         p.Owner,
			Boundary:      req.CallerBoundary,
			MountedWorlds: req.CallerMountedWorlds,
		}
		if err := domain.CheckSandboxWorld(scope, w, ""); err != nil {
			return CreatePreviewReq{}, &ErrSandboxDenied{Reason: err}
		}
		worldID = w.ID

	default:
		return CreatePreviewReq{}, ErrPreviewTargetUnsupported
	}

	return CreatePreviewReq{TargetKind: kind, WorldID: worldID, MachineID: machineID}, nil
}

// ListForTarget applies the same mount and isolation checks as opening a preview.
func (s *Previews) ListForTarget(ctx context.Context, p kernel.Principal, req CreatePreviewReq) ([]domain.PreviewGrant, error) {
	target, err := s.authorizeTarget(ctx, p, req)
	if err != nil {
		return nil, err
	}
	if target.TargetKind == domain.TargetLocalHost {
		return s.ListByMachine(ctx, p, target.MachineID)
	}
	return s.store.ListByWorld(ctx, target.WorldID, s.clock.Now(), false)
}

// CloseForTarget refuses IDs belonging to another environment, even for the same owner.
func (s *Previews) CloseForTarget(ctx context.Context, p kernel.Principal, req CreatePreviewReq, id string) (bool, error) {
	target, err := s.authorizeTarget(ctx, p, req)
	if err != nil {
		return false, err
	}
	g, err := s.GetOwned(ctx, p, id)
	if err != nil {
		return false, err
	}
	if g.TargetKind != target.TargetKind || g.WorldID != target.WorldID || g.MachineID != target.MachineID {
		return false, store.ErrNotFound
	}
	if !g.Active(s.clock.Now()) {
		return false, nil
	}
	return s.Revoke(ctx, p, id)
}

// Get reads a preview grant by ID (for internal proxy lookups).
func (s *Previews) Get(ctx context.Context, id string) (domain.PreviewGrant, error) {
	return s.store.Get(ctx, id)
}

// IsActive reports whether grant id exists and is currently active.
func (s *Previews) IsActive(ctx context.Context, id string) bool {
	if s == nil || id == "" {
		return false
	}
	g, err := s.store.Get(ctx, id)
	return err == nil && g.Active(s.clock.Now())
}

// GetOwned reads a preview grant owned by p.
func (s *Previews) GetOwned(ctx context.Context, p kernel.Principal, id string) (domain.PreviewGrant, error) {
	g, err := s.store.Get(ctx, id)
	if err != nil {
		return domain.PreviewGrant{}, err
	}
	if g.Owner != p.Owner {
		return domain.PreviewGrant{}, domain.ErrForeignOwner
	}
	return g, nil
}

// ListByOwner returns p's currently active preview grants.
func (s *Previews) ListByOwner(ctx context.Context, p kernel.Principal) ([]domain.PreviewGrant, error) {
	return s.store.ListByOwner(ctx, p.Owner, s.clock.Now(), false)
}

// ListByMachine returns the owner's active previews on one computer.
func (s *Previews) ListByMachine(ctx context.Context, p kernel.Principal, id kernel.MachineID) ([]domain.PreviewGrant, error) {
	return s.store.ListByMachine(ctx, p.Owner, id, s.clock.Now())
}

// ListByWorld returns active preview grants pinned to worldID (checking ownership).
func (s *Previews) ListByWorld(ctx context.Context, p kernel.Principal, idOrHandle string) ([]domain.PreviewGrant, error) {
	if s.lifecycle == nil {
		return nil, ErrNoSandbox
	}
	w, err := s.lifecycle.resolveOwnedWorld(ctx, p, idOrHandle)
	if err != nil {
		return nil, err
	}
	return s.store.ListByWorld(ctx, w.ID, s.clock.Now(), false)
}

// Revoke revokes preview grant id owned by p and publishes PreviewHintTopic in
// the same transaction so previewproxy caches invalidate immediately.
func (s *Previews) Revoke(ctx context.Context, p kernel.Principal, id string) (bool, error) {
	now := s.clock.Now()
	if s.db == nil {
		ok, err := s.store.Revoke(ctx, id, p.Owner, now)
		if err == nil && ok {
			s.notifyRevoke(id)
		}
		return ok, err
	}
	var revoked bool
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		ok, err := s.store.RevokeIn(tx, id, p.Owner, now)
		if err != nil {
			return err
		}
		if ok && s.db.Hints() != nil {
			if err := s.db.Hints().Publish(tx, PreviewHintTopic, []byte(id)); err != nil {
				return err
			}
		}
		tx.OnCommit(func() {
			revoked = ok
			if ok {
				s.notifyRevoke(id)
			}
		})
		return nil
	})
	return revoked, err
}

// OpenTicketResult is the response returned by POST /api/environments/previews/{id}/open-ticket.
type OpenTicketResult struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// CheckAccess rechecks the current policy even for an existing preview grant.
func (s *Previews) CheckAccess(ctx context.Context, g domain.PreviewGrant) error {
	if g.TargetKind == domain.TargetSandbox && s.lifecycle != nil {
		return s.lifecycle.plan.require(ctx, g.Owner)
	}
	return nil
}

// MintOpenTicket creates a short-lived single-use exchange ticket for grant id
// and returns the isolated preview origin auth URL. requestHost is used to
// derive the preview host in dedicated-port mode when no fixed SiteURL is set.
func (s *Previews) MintOpenTicket(ctx context.Context, p kernel.Principal, id, sessionID string, sessionExpiresAt time.Time, requestHost string) (OpenTicketResult, error) {
	if s.authURL == nil {
		return OpenTicketResult{}, ErrPreviewsDisabled
	}
	g, err := s.GetOwned(ctx, p, id)
	if err != nil {
		return OpenTicketResult{}, err
	}
	if err := s.CheckAccess(ctx, g); err != nil {
		return OpenTicketResult{}, err
	}
	now := s.clock.Now()
	if !g.RevokedAt.IsZero() {
		return OpenTicketResult{}, domain.ErrPreviewRevoked
	}
	if !now.Before(g.ExpiresAt) {
		return OpenTicketResult{}, domain.ErrPreviewExpired
	}

	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return OpenTicketResult{}, err
	}
	nonce := base64.RawURLEncoding.EncodeToString(raw[:])
	authURL, err := s.authURL(ctx, g.ID, nonce, requestHost)
	if err != nil {
		return OpenTicketResult{}, err
	}
	exp := now.Add(s.ticketTTL)
	tk := domain.PreviewTicket{
		Nonce:            nonce,
		PreviewID:        g.ID,
		Owner:            p.Owner,
		SessionID:        sessionID,
		SessionExpiresAt: sessionExpiresAt,
		ExpiresAt:        exp,
	}
	if err := s.store.CreateTicket(ctx, tk); err != nil {
		return OpenTicketResult{}, err
	}
	return OpenTicketResult{
		URL:       authURL,
		ExpiresAt: exp,
	}, nil
}

// ConsumeTicket atomically redeems a single-use ticket for previewID and
// verifies the underlying preview grant is still active.
func (s *Previews) ConsumeTicket(ctx context.Context, nonce, previewID string) (domain.PreviewGrant, domain.PreviewTicket, error) {
	now := s.clock.Now()
	if s.db == nil {
		tk, err := s.store.ConsumeTicket(ctx, nonce, previewID, now)
		if err != nil {
			return domain.PreviewGrant{}, domain.PreviewTicket{}, err
		}
		g, err := s.store.Get(ctx, previewID)
		if err != nil {
			return domain.PreviewGrant{}, domain.PreviewTicket{}, err
		}
		if !g.Active(now) {
			return domain.PreviewGrant{}, domain.PreviewTicket{}, domain.ErrPreviewRevoked
		}
		return g, tk, nil
	}
	var (
		grant  domain.PreviewGrant
		ticket domain.PreviewTicket
	)
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		tk, err := s.store.ConsumeTicketIn(tx, nonce, previewID, now)
		if err != nil {
			return err
		}
		g, err := s.store.GetIn(tx, previewID)
		if err != nil {
			return err
		}
		if !g.RevokedAt.IsZero() {
			return domain.ErrPreviewRevoked
		}
		if !now.Before(g.ExpiresAt) {
			return domain.ErrPreviewExpired
		}
		tx.OnCommit(func() {
			grant = g
			ticket = tk
		})
		return nil
	})
	return grant, ticket, err
}

// Lifecycle returns the wired Lifecycle coordinator (for previewproxy wake/holds).
func (s *Previews) Lifecycle() *Lifecycle { return s.lifecycle }
