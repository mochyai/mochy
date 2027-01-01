package e2b

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
)

// Provider implements execenv.Provisioner and all optional sandbox
// capabilities over E2B Firecracker microVMs.
type Provider struct {
	id         string
	cfg        Config
	httpClient *http.Client
	log        *slog.Logger
	clock      kernel.Clock

	mu     sync.Mutex
	conns  map[string]sandboxConn
	state  map[string]*posix.WorldState
	ttys   map[ttyKey]*ttyProc
	flight map[execenv.WorldKey]*ensureCall

	deferred posix.DeferredQueue

	isoMu    sync.Mutex
	isoCache *isolationCache
}

type ensureCall struct {
	done chan struct{}
	ref  execenv.Ref
	err  error
}

var (
	_ execenv.Provisioner = (*Provider)(nil)
	_ execenv.Inventory   = (*Provider)(nil)
	_ execenv.Suspender   = (*Provider)(nil)
	_ execenv.Dialer      = (*Provider)(nil)
	_ execenv.Deferrer    = (*Provider)(nil)
	_ execenv.DaemonInfo  = (*Provider)(nil)
)

// Driver returns the E2B provider descriptor with its supported capabilities.
// E2B uses native rootfs snapshots rather than named volumes, so VolumeCleaner is nil.
func (p *Provider) Driver() execenv.Driver {
	return execenv.Driver{
		Provisioner: p,
		Inventory:   p,
		Suspender:   p,
		Dialer:      p,
		DaemonInfo:  p,
		Deferrer:    p,
	}
}

// New builds an E2B provider after validating cfg.
func New(cfg Config, log *slog.Logger) (*Provider, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	cfg = cfg.withDefaults()
	hc := cfg.HTTPClient
	if hc == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.ResponseHeaderTimeout = 30 * time.Second
		hc = &http.Client{Transport: tr}
	}
	clk := cfg.Clock
	if clk == nil {
		clk = wallclock.Clock{}
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Provider{
		id:         cfg.Provider,
		cfg:        cfg,
		httpClient: hc,
		log:        log,
		clock:      clk,
		conns:      map[string]sandboxConn{},
		state:      map[string]*posix.WorldState{},
		ttys:       map[ttyKey]*ttyProc{},
		flight:     map[execenv.WorldKey]*ensureCall{},
	}, nil
}

// Close closes idle HTTP connections and local PTY streams.
func (p *Provider) Close() error {
	p.mu.Lock()
	for k, t := range p.ttys {
		t.close()
		delete(p.ttys, k)
	}
	p.mu.Unlock()
	if tr, ok := p.httpClient.Transport.(*http.Transport); ok {
		tr.CloseIdleConnections()
	}
	return nil
}

// Ping verifies control-plane reachability and API key authentication.
func (p *Provider) Ping(ctx context.Context) error {
	_, err := p.listSandboxes(ctx, nil, []string{"running"}, 1)
	if err != nil {
		return fmt.Errorf("e2b: ping control plane: %w", err)
	}
	return nil
}

func (p *Provider) label(name string) string { return p.cfg.LabelPrefix + "." + name }
func (p *Provider) ownerLabel() string       { return p.label("user_id") }
func (p *Provider) worldLabel() string       { return p.label("tree_id") }
func (p *Provider) keyLabel() string         { return p.label("key") }
func (p *Provider) nameLabel() string        { return p.label("name") }

// Ensure creates or resumes key's E2B sandbox idempotently. Concurrent calls
// for the same key converge through an in-process singleflight and
// cross-process oldest-(startedAt, sandboxID) tie-breaking.
func (p *Provider) Ensure(ctx context.Context, key execenv.WorldKey, spec execenv.Spec) (execenv.Ref, error) {
	if key == "" {
		return execenv.Ref{}, fmt.Errorf("e2b: ensure requires a world key")
	}
	if spec.Owner == "" {
		return execenv.Ref{}, fmt.Errorf("%w: no owner", execenv.ErrNotFound)
	}
	p.mu.Lock()
	if call, ok := p.flight[key]; ok {
		p.mu.Unlock()
		select {
		case <-call.done:
			if call.err != nil {
				return execenv.Ref{}, call.err
			}
			// Re-verify ownership on shared flight result; fail closed on lookup error.
			detail, derr := p.getSandbox(ctx, call.ref.Handle)
			if derr != nil {
				return execenv.Ref{}, derr
			}
			if detail.Metadata[p.ownerLabel()] != string(spec.Owner) {
				return execenv.Ref{}, fmt.Errorf("%w: world %s belongs to another owner", execenv.ErrNotFound, key)
			}
			return call.ref, nil
		case <-ctx.Done():
			return execenv.Ref{}, ctx.Err()
		}
	}
	call := &ensureCall{done: make(chan struct{})}
	p.flight[key] = call
	p.mu.Unlock()

	ref, err := p.ensureOne(ctx, key, spec)
	call.ref, call.err = ref, err
	p.mu.Lock()
	delete(p.flight, key)
	close(call.done)
	p.mu.Unlock()
	return ref, err
}

func (p *Provider) ensureOne(ctx context.Context, key execenv.WorldKey, spec execenv.Spec) (execenv.Ref, error) {
	listed, err := p.listSandboxes(ctx, map[string]string{p.keyLabel(): string(key)}, []string{"running", "paused"}, 100)
	if err != nil {
		return execenv.Ref{}, err
	}
	if len(listed) > 0 {
		slices.SortFunc(listed, func(a, b listedSandbox) int {
			if c := strings.Compare(a.StartedAt, b.StartedAt); c != 0 {
				return c
			}
			return strings.Compare(a.SandboxID, b.SandboxID)
		})
		winner := listed[0]
		if winner.Metadata[p.ownerLabel()] != string(spec.Owner) {
			return execenv.Ref{}, fmt.Errorf("%w: world %s belongs to another owner", execenv.ErrNotFound, key)
		}
		for _, loser := range listed[1:] {
			if loser.Metadata[p.ownerLabel()] == string(spec.Owner) {
				if derr := p.deleteSandbox(ctx, loser.SandboxID); derr != nil {
					p.log.WarnContext(ctx, "e2b: cleanup duplicate race sandbox failed", "sandbox", loser.SandboxID, "err", derr)
				}
			}
		}
		return p.activateExisting(ctx, winner, spec)
	}

	req, idemKey := p.buildCreateRequest(key, spec)
	var created sandboxResponse
	for attempt := range 4 {
		created, err = p.createSandbox(ctx, req, idemKey)
		if err == nil {
			break
		}
		var ae *apiError
		if errors.As(err, &ae) && ae.Status == http.StatusConflict && ae.ErrorCode == errCodeIdemInProg {
			if nerr := p.napCtx(ctx, time.Duration(attempt+1)*150*time.Millisecond); nerr != nil {
				return execenv.Ref{}, nerr
			}
			if again, lerr := p.listSandboxes(ctx, map[string]string{p.keyLabel(): string(key)}, []string{"running", "paused"}, 10); lerr == nil && len(again) > 0 {
				if again[0].Metadata[p.ownerLabel()] != string(spec.Owner) {
					return execenv.Ref{}, fmt.Errorf("%w: world %s belongs to another owner", execenv.ErrNotFound, key)
				}
				return p.activateExisting(ctx, again[0], spec)
			}
			continue
		}
		return execenv.Ref{}, err
	}
	if err != nil {
		return execenv.Ref{}, err
	}
	// Cross-process convergence: if another server pod created a sandbox for
	// the same key concurrently, both sort by (startedAt, sandboxID) and keep
	// the oldest while deleting the duplicate.
	if again, lerr := p.listSandboxes(ctx, map[string]string{p.keyLabel(): string(key)}, []string{"running", "paused"}, 100); lerr == nil && len(again) > 1 {
		slices.SortFunc(again, func(a, b listedSandbox) int {
			if c := strings.Compare(a.StartedAt, b.StartedAt); c != 0 {
				return c
			}
			return strings.Compare(a.SandboxID, b.SandboxID)
		})
		winner := again[0]
		if winner.SandboxID != created.SandboxID {
			if derr := p.deleteSandbox(ctx, created.SandboxID); derr != nil {
				p.log.WarnContext(ctx, "e2b: cleanup duplicate race sandbox failed", "sandbox", created.SandboxID, "err", derr)
			}
			if winner.Metadata[p.ownerLabel()] != string(spec.Owner) {
				return execenv.Ref{}, fmt.Errorf("%w: world %s belongs to another owner", execenv.ErrNotFound, key)
			}
			return p.activateExisting(ctx, winner, spec)
		}
	}
	conn := p.cacheFromSandbox(created)
	if err := p.stageSandbox(ctx, conn, spec); err != nil {
		p.log.WarnContext(ctx, "e2b: staging failed after sandbox create; cleaning up", "sandbox", created.SandboxID, "err", err)
		if derr := p.deleteSandbox(context.WithoutCancel(ctx), created.SandboxID); derr != nil {
			p.log.WarnContext(ctx, "e2b: cleanup sandbox after staging failure failed", "sandbox", created.SandboxID, "err", derr)
		}
		p.forget(created.SandboxID)
		return execenv.Ref{}, err
	}
	if err := p.runStartupHook(ctx, conn, spec.StartupCmd); err != nil {
		return execenv.Ref{}, err
	}
	return execenv.Ref{Provider: p.id, Handle: created.SandboxID}, nil
}

func (p *Provider) activateExisting(ctx context.Context, sb listedSandbox, spec execenv.Spec) (execenv.Ref, error) {
	ref := execenv.Ref{Provider: p.id, Handle: sb.SandboxID}
	var conn sandboxConn
	var coldBoot bool
	if sb.State == "paused" {
		cpu, mem := p.profileResources(spec)
		resumed, cb, err := p.connectSandbox(ctx, sb.SandboxID, p.cfg.TimeoutSeconds, cpu, mem)
		if err != nil {
			return execenv.Ref{}, err
		}
		conn = p.cacheFromSandbox(resumed)
		coldBoot = cb
	} else {
		var err error
		conn, err = p.connFor(ctx, sb.SandboxID)
		if err != nil {
			return execenv.Ref{}, err
		}
		p.maybeExtendTTL(ctx, conn)
	}
	if _, err := p.envdStat(ctx, conn, sandboxhelper.ReadyMarkerPath); err != nil {
		if err := p.stageSandbox(ctx, conn, spec); err != nil {
			return execenv.Ref{}, err
		}
	}
	p.flushDeferred(ctx, conn)
	if sb.State == "paused" && (coldBoot || spec.StartupCmd != "") {
		if err := p.runStartupHook(ctx, conn, spec.StartupCmd); err != nil {
			return execenv.Ref{}, err
		}
	}
	return ref, nil
}

func (p *Provider) buildCreateRequest(key execenv.WorldKey, spec execenv.Spec) (createSandboxRequest, string) {
	tmpl := p.cfg.Template
	if spec.Profile == ProfileHeavy && p.cfg.HeavyTemplate != "" {
		tmpl = p.cfg.HeavyTemplate
	}
	if spec.Image != "" {
		tmpl = spec.Image
	}
	cpu, mem := p.profileResources(spec)
	allowNet := p.cfg.internetAllowed()
	if strings.EqualFold(strings.TrimSpace(spec.NetworkMode), "none") {
		allowNet = false
	}
	allowPub := p.cfg.AllowPublicTraffic
	var allowOut []string
	if allowNet {
		allowOut = parseCSV(p.cfg.AllowOut)
	}
	netCfg := &sandboxNetworkConfig{
		AllowPublicTraffic: &allowPub,
		DenyOut:            parseCSV(p.cfg.DenyOut),
		AllowOut:           allowOut,
		DNSServers:         parseCSV(p.cfg.DNS),
	}
	meta := map[string]string{
		p.ownerLabel(): string(spec.Owner),
		p.worldLabel(): string(spec.Label),
		p.keyLabel():   string(key),
	}
	if spec.ContainerName != "" {
		meta[p.nameLabel()] = spec.ContainerName
	}
	idemKey := sanitizeIdempotencyKey(spec.ContainerName)
	if idemKey == "" {
		idemKey = "mochy-" + randomHex(12)
	}
	var pausedRetention int64
	if !spec.Persistent {
		pausedRetention = p.cfg.PausedRetentionSeconds
	}
	return createSandboxRequest{
		TemplateID:             tmpl,
		Timeout:                p.cfg.TimeoutSeconds,
		Secure:                 !p.cfg.LegacyAPI,
		AutoPause:              true,
		AutoPauseMemory:        true,
		PausedRetentionSeconds: pausedRetention,
		CPUCount:               cpu,
		MemoryMB:               mem,
		AllowInternetAccess:    &allowNet,
		Network:                netCfg,
		Metadata:               meta,
	}, idemKey
}

func (p *Provider) profileResources(spec execenv.Spec) (cpuCount, memoryMB int) {
	if !p.cfg.Resizable {
		return 0, 0
	}
	if spec.Profile == ProfileHeavy {
		cpuCount, memoryMB = HeavyProfileCPU, HeavyProfileMemoryMB
	} else {
		cpuCount, memoryMB = DefaultProfileCPU, DefaultProfileMemoryMB
	}
	if spec.NanoCPUs > 0 {
		cpuCount = max(int(spec.NanoCPUs/1_000_000_000), 1)
	}
	if spec.MemoryBytes > 0 {
		memoryMB = max(int(spec.MemoryBytes>>20), 128)
	}
	return cpuCount, memoryMB
}

func sanitizeIdempotencyKey(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if len(out) > 255 {
		out = out[:255]
	}
	return out
}

func (p *Provider) Inspect(ctx context.Context, ref execenv.Ref) (execenv.Status, error) {
	detail, err := p.inspectOwned(ctx, ref)
	if err != nil {
		return execenv.Status{}, err
	}
	return execenv.Status{Alive: detail.State == "running", RootOwned: true}, nil
}

func (p *Provider) List(ctx context.Context, label execenv.Label) ([]execenv.Ref, error) {
	var meta map[string]string
	if label != "" {
		meta = map[string]string{p.worldLabel(): string(label)}
	}
	items, err := p.listSandboxes(ctx, meta, []string{"running", "paused"}, 100)
	if err != nil {
		return nil, err
	}
	refs := make([]execenv.Ref, 0, len(items))
	for _, it := range items {
		if _, ok := it.Metadata[p.keyLabel()]; !ok {
			continue
		}
		if _, ok := it.Metadata[p.ownerLabel()]; !ok {
			continue
		}
		refs = append(refs, execenv.Ref{Provider: p.id, Handle: it.SandboxID})
	}
	slices.SortFunc(refs, func(a, b execenv.Ref) int { return strings.Compare(a.Handle, b.Handle) })
	return refs, nil
}

func (p *Provider) Destroy(ctx context.Context, ref execenv.Ref) error {
	if ref.Provider != p.id || ref.Handle == "" {
		return nil
	}
	_, err := p.inspectOwned(ctx, ref)
	if errors.Is(err, execenv.ErrNotFound) {
		p.forget(ref.Handle)
		return nil
	}
	if err != nil {
		return err
	}
	if err := p.deleteSandbox(ctx, ref.Handle); err != nil {
		return err
	}
	p.forget(ref.Handle)
	return nil
}

func (p *Provider) Open(ctx context.Context, ref execenv.Ref) (execenv.World, error) {
	detail, err := p.inspectOwned(ctx, ref)
	if err != nil {
		return nil, err
	}
	conn := p.cacheFromDetail(detail)
	if detail.State == "running" {
		p.maybeExtendTTL(ctx, conn)
	}
	return &world{p: p, id: detail.SandboxID, ref: execenv.Ref{Provider: p.id, Handle: detail.SandboxID}}, nil
}

func (p *Provider) AttachTerminal(ctx context.Context, ref execenv.Ref, t execenv.TermSpec) (execenv.Terminal, error) {
	detail, err := p.inspectOwned(ctx, ref)
	if err != nil {
		return nil, err
	}
	if detail.State != "running" {
		return nil, fmt.Errorf("%w: sandbox %s is %s", execenv.ErrUnavailable, detail.SandboxID, detail.State)
	}
	conn := p.cacheFromDetail(detail)
	return p.attachTerminal(ctx, conn, t)
}

func (p *Provider) inspectOwned(ctx context.Context, ref execenv.Ref) (sandboxDetail, error) {
	if ref.Provider != p.id || ref.Handle == "" {
		return sandboxDetail{}, fmt.Errorf("%w: ref %v", execenv.ErrNotFound, ref)
	}
	detail, err := p.getSandbox(ctx, ref.Handle)
	if err != nil {
		return sandboxDetail{}, err
	}
	if _, ok := detail.Metadata[p.ownerLabel()]; !ok {
		return sandboxDetail{}, fmt.Errorf("%w: sandbox %s is not managed by this provider", execenv.ErrNotFound, ref.Handle)
	}
	return detail, nil
}

func (p *Provider) cacheFromSandbox(sb sandboxResponse) sandboxConn {
	now := p.clock.Now()
	conn := sandboxConn{
		sandboxID:   sb.SandboxID,
		accessToken: sb.EnvdAccessToken,
		domain:      sb.Domain,
		envdVersion: sb.EnvdVersion,
		endAt:       now.Add(time.Duration(p.cfg.TimeoutSeconds) * time.Second),
		lastRefresh: now,
	}
	p.mu.Lock()
	p.conns[sb.SandboxID] = conn
	p.mu.Unlock()
	return conn
}

func (p *Provider) cacheFromDetail(d sandboxDetail) sandboxConn {
	endAt, _ := time.Parse(time.RFC3339Nano, d.EndAt) // zero when unset
	p.mu.Lock()
	prev := p.conns[d.SandboxID]
	conn := sandboxConn{
		sandboxID:   d.SandboxID,
		accessToken: d.EnvdAccessToken,
		domain:      d.Domain,
		envdVersion: d.EnvdVersion,
		endAt:       endAt,
		lastRefresh: prev.lastRefresh,
	}
	p.conns[d.SandboxID] = conn
	p.mu.Unlock()
	return conn
}

func (p *Provider) dropCachedConn(sandboxID string) {
	p.mu.Lock()
	delete(p.conns, sandboxID)
	p.mu.Unlock()
}

// connFor returns a valid sandboxConn for sandboxID, refreshing from the
// control plane on cache miss so any server pod works statelessly.
func (p *Provider) connFor(ctx context.Context, sandboxID string) (sandboxConn, error) {
	p.mu.Lock()
	conn, ok := p.conns[sandboxID]
	p.mu.Unlock()
	if ok && conn.sandboxID == sandboxID {
		if err := p.requireAccessToken(conn.sandboxID, conn.accessToken); err != nil {
			p.dropCachedConn(sandboxID)
			return sandboxConn{}, err
		}
		p.maybeExtendTTL(ctx, conn)
		return conn, nil
	}
	detail, err := p.getSandbox(ctx, sandboxID)
	if err != nil {
		return sandboxConn{}, err
	}
	if detail.State != "running" {
		return sandboxConn{}, fmt.Errorf("%w: sandbox %s is %s", execenv.ErrUnavailable, sandboxID, detail.State)
	}
	conn = p.cacheFromDetail(detail)
	p.maybeExtendTTL(ctx, conn)
	return conn, nil
}

// touchTTL refreshes TTL for long-lived streams (ttyProc/terminal/dial) using
// the latest cached sandboxConn so repeated refreshes stay accurate.
func (p *Provider) touchTTL(ctx context.Context, sandboxID string) {
	p.mu.Lock()
	conn, ok := p.conns[sandboxID]
	p.mu.Unlock()
	if ok {
		p.maybeExtendTTL(ctx, conn)
	}
}

func (p *Provider) ttlKeepAliveInterval() time.Duration {
	if p.cfg.TimeoutSeconds <= 0 {
		return 0
	}
	d := time.Duration(p.cfg.TimeoutSeconds) * time.Second / 6
	return max(min(d, 30*time.Second), 50*time.Millisecond)
}

// startStreamKeepAlive refreshes sandboxID's E2B TTL periodically via p.clock
// while streamCtx remains live, so long-running interactive TTY commands, idle
// terminals, and quiet loopback dials are not auto-paused by E2B at
// TimeoutSeconds. The first timer is armed synchronously before returning and
// exits immediately when streamCtx is cancelled.
func (p *Provider) startStreamKeepAlive(streamCtx context.Context, sandboxID string) {
	interval := p.ttlKeepAliveInterval()
	if interval <= 0 || streamCtx.Err() != nil {
		return
	}
	timer := p.clock.NewTimer(interval)
	go func() {
		defer func() {
			timer.Stop()
		}()
		for {
			select {
			case <-streamCtx.Done():
				return
			case <-timer.C():
				if streamCtx.Err() != nil {
					return
				}
				p.touchTTL(streamCtx, sandboxID)
				if streamCtx.Err() != nil {
					return
				}
				timer = p.clock.NewTimer(interval)
			}
		}
	}()
}

// maybeExtendTTL issues a throttled POST /sandboxes/{id}/timeout when less
// than one-third of TimeoutSeconds remains, preventing auto-pause during
// active holds without spawning idle-sandbox background loops. Cached endAt is
// advanced only after the control plane confirms the extension.
func (p *Provider) maybeExtendTTL(ctx context.Context, conn sandboxConn) {
	if conn.endAt.IsZero() || p.cfg.TimeoutSeconds <= 0 {
		return
	}
	now := p.clock.Now()
	threshold := time.Duration(p.cfg.TimeoutSeconds) * time.Second / 3
	if conn.endAt.Sub(now) > threshold {
		return
	}
	cooldown := min(threshold, 30*time.Second)
	p.mu.Lock()
	cur, ok := p.conns[conn.sandboxID]
	if !ok {
		cur = conn
	}
	if cur.endAt.Sub(now) > threshold || (!cur.lastRefresh.IsZero() && now.Sub(cur.lastRefresh) < cooldown) {
		p.mu.Unlock()
		return
	}
	cur.lastRefresh = now
	p.conns[conn.sandboxID] = cur
	p.mu.Unlock()

	if err := p.extendTimeout(ctx, conn.sandboxID, p.cfg.TimeoutSeconds); err != nil {
		p.log.DebugContext(ctx, "e2b: ttl refresh skipped", "sandbox", conn.sandboxID, "err", err)
		return
	}
	newEndAt := p.clock.Now().Add(time.Duration(p.cfg.TimeoutSeconds) * time.Second)
	p.mu.Lock()
	if latest, ok := p.conns[conn.sandboxID]; ok {
		latest.endAt = newEndAt
		p.conns[conn.sandboxID] = latest
	}
	p.mu.Unlock()
}

func (p *Provider) stateOf(id string) *posix.WorldState {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.state[id]
	if s == nil {
		s = &posix.WorldState{}
		p.state[id] = s
	}
	return s
}

func (p *Provider) forget(id string) {
	p.mu.Lock()
	delete(p.conns, id)
	delete(p.state, id)
	for k, t := range p.ttys {
		if k.sid == id {
			t.close()
			delete(p.ttys, k)
		}
	}
	p.mu.Unlock()

	p.deferred.Forget(id)
}

func (p *Provider) napCtx(ctx context.Context, d time.Duration) error {
	t := p.clock.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C():
		return nil
	}
}

func (p *Provider) withTaskTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok || p.cfg.TaskTimeout <= 0 {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, p.cfg.TaskTimeout)
}

// execRun runs cmd+args to completion inside conn via envd process.Process/Start.
func (p *Provider) execRun(ctx context.Context, conn sandboxConn, cwd string, cmd string, args []string, stdin []byte, maxOut int) (posix.ExecResult, error) {
	ctx, cancel := p.withTaskTimeout(ctx)
	defer cancel()
	if maxOut <= 0 {
		maxOut = p.cfg.MaxOutputBytes
	}
	stream, err := p.envdOpenStream(ctx, conn, "/process.Process/Start", envdStartReq{
		Process: envdProcessConfig{Cmd: cmd, Args: args, Cwd: cwd},
		Stdin:   stdin != nil,
	})
	if err != nil {
		return posix.ExecResult{}, err
	}
	defer stream.Close()

	out := posix.NewLimitedWriter(maxOut)
	errOut := posix.NewLimitedWriter(64 << 10)
	var (
		pid     uint32
		sentIn  bool
		gotExit bool
		code    int
	)
	for {
		ev, err := stream.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if ctx.Err() != nil {
				return posix.ExecResult{}, ctx.Err()
			}
			return posix.ExecResult{}, err
		}
		if ev.Start != nil {
			pid = ev.Start.PID
			if stdin != nil && !sentIn {
				sentIn = true
				if len(stdin) > 0 {
					if serr := p.envdSendInput(ctx, conn, pid, stdin, nil); serr != nil {
						return posix.ExecResult{}, serr
					}
				}
				if cerr := p.envdCloseStdin(ctx, conn, pid); cerr != nil {
					return posix.ExecResult{}, cerr
				}
			}
		}
		if ev.Data != nil {
			if ev.Data.Stdout != "" {
				if raw, derr := base64.StdEncoding.DecodeString(ev.Data.Stdout); derr == nil {
					_, _ = out.Write(raw) // LimitedWriter never returns an error
				}
			}
			if ev.Data.Stderr != "" {
				if raw, derr := base64.StdEncoding.DecodeString(ev.Data.Stderr); derr == nil {
					_, _ = errOut.Write(raw) // LimitedWriter never returns an error
				}
			}
		}
		if ev.End != nil {
			gotExit = true
			code = ev.End.ExitCode
			if ev.End.Error != "" && code == 0 {
				code = 1
				_, _ = errOut.Write([]byte(ev.End.Error)) // LimitedWriter never returns an error
			}
		}
	}
	if !gotExit && ctx.Err() != nil {
		return posix.ExecResult{}, ctx.Err()
	}
	return posix.ExecResult{Stdout: out.Bytes(), Stderr: errOut.Bytes(), Truncated: out.Truncated(), Code: code}, nil
}

func (p *Provider) sh(ctx context.Context, conn sandboxConn, script string, stdin []byte, args ...string) (posix.ExecResult, error) {
	return p.shWithCap(ctx, conn, p.cfg.MaxOutputBytes, script, stdin, args...)
}

func (p *Provider) shWithCap(ctx context.Context, conn sandboxConn, maxOut int, script string, stdin []byte, args ...string) (posix.ExecResult, error) {
	argv := append([]string{"-c", script, "mochy-execenv"}, args...)
	return p.execRun(ctx, conn, "", "/bin/sh", argv, stdin, maxOut)
}

func (p *Provider) probe(ctx context.Context, conn sandboxConn) (workDir, shell string, err error) {
	s := p.stateOf(conn.sandboxID)
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if s.Probed {
		return s.WorkDir, s.Shell, nil
	}
	r, err := p.sh(ctx, conn, posix.ProbeScript, nil)
	if err != nil {
		return "", "", err
	}
	home, sh := posix.ParseProbeOutput(r.Stdout)
	if strings.HasPrefix(home, "/") {
		s.WorkDir = home
	} else {
		s.WorkDir = "/"
	}
	s.Shell = sh
	s.Probed = true
	return s.WorkDir, s.Shell, nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // crypto/rand.Read never fails on supported platforms
	return hex.EncodeToString(b)
}
