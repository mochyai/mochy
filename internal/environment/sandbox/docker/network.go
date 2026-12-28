package docker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/system"
	"github.com/moby/moby/client"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
	"github.com/mochyai/mochy/internal/execenv"
)

const (
	metadataProbeTarget = "169.254.169.254:80"
	defaultDNSProbeHost = "example.com"
)

// isolatingRuntimes is the approved allowlist of OCI runtimes that provide
// strong kernel/VM isolation beyond standard Linux namespaces. Plain runc never
// qualifies for strong_isolation.
var isolatingRuntimes = map[string]bool{
	"runsc":        true,
	"kata-runtime": true,
	"kata":         true,
	"sysbox-runc":  true,
}

// IsIsolatingRuntime reports whether runtimeName is in the approved
// strong-isolation OCI runtime allowlist.
func IsIsolatingRuntime(runtimeName string) bool {
	return isolatingRuntimes[strings.TrimSpace(runtimeName)]
}

// IsolationReport is the structured result of VerifyIsolation.
type IsolationReport struct {
	DaemonID        string
	ActiveRuntime   string
	BridgeID        string
	Verified        bool
	StrongIsolation bool
	Error           string
	CheckedAt       time.Time
}

type isolationCache struct {
	daemonID string
	bootKey  string
	report   IsolationReport
}

type daemonInfoCache struct {
	info      system.Info
	checkedAt time.Time
}

type isoCall struct {
	done   chan struct{}
	report IsolationReport
	err    error
}

type probeOutcome struct {
	Target  string   `json:"target"`
	Kind    string   `json:"kind"`
	Outcome string   `json:"outcome"`
	Error   string   `json:"error,omitempty"`
	Addrs   []string `json:"addrs,omitempty"`
}

// InvalidateIsolationCache clears any cached daemon info and isolation
// verification result.
func (p *Provider) InvalidateIsolationCache() {
	p.isoMu.Lock()
	p.isoCache = nil
	p.infoCache = nil
	p.isoMu.Unlock()
}

// EnsureBridge idempotently creates and validates the managed single bridge
// network (mochy-sandbox) with enable_icc=false and EnableIPv6=false.
func (p *Provider) EnsureBridge(ctx context.Context) (string, error) {
	if err := p.cli.ready(ctx); err != nil {
		return "", classify(err)
	}
	name := p.cfg.BridgeName
	if name == "" {
		name = DefaultBridgeName
	}
	if ins, err := p.cli.NetworkInspect(ctx, name, client.NetworkInspectOptions{}); err == nil {
		if err := validateBridge(ins.Network, p.cfg.BridgeIface); err != nil {
			return "", err
		}
		return ins.Network.ID, nil
	} else if !cerrdefs.IsNotFound(err) {
		return "", classify(err)
	}

	disableIPv6 := false
	opts := client.NetworkCreateOptions{
		Driver:     "bridge",
		EnableIPv6: &disableIPv6,
		Options: map[string]string{
			"com.docker.network.bridge.name":       p.cfg.BridgeIface,
			"com.docker.network.bridge.enable_icc": "false",
		},
		Labels: map[string]string{
			p.label("managed"): "true",
		},
	}
	if p.cfg.BridgeSubnet != "" {
		subnet, err := netip.ParsePrefix(p.cfg.BridgeSubnet)
		if err != nil {
			return "", fmt.Errorf("docker: invalid bridge subnet %q: %w", p.cfg.BridgeSubnet, err)
		}
		opts.IPAM = &network.IPAM{
			Driver: "default",
			Config: []network.IPAMConfig{{Subnet: subnet}},
		}
	}
	resp, err := p.cli.NetworkCreate(ctx, name, opts)
	if err == nil {
		return resp.ID, nil
	}
	if cerrdefs.IsConflict(err) || strings.Contains(strings.ToLower(err.Error()), "already exists") {
		ins, ierr := p.cli.NetworkInspect(ctx, name, client.NetworkInspectOptions{})
		if ierr != nil {
			return "", classify(ierr)
		}
		if verr := validateBridge(ins.Network, p.cfg.BridgeIface); verr != nil {
			return "", verr
		}
		return ins.Network.ID, nil
	}
	return "", classify(err)
}

func validateBridge(ins network.Inspect, wantIface string) error {
	if ins.Driver != "" && ins.Driver != "bridge" {
		return fmt.Errorf("docker: managed network %q uses driver %q, want bridge", ins.Name, ins.Driver)
	}
	if ins.EnableIPv6 {
		return fmt.Errorf("docker: managed network %q has IPv6 enabled; recreate with EnableIPv6=false", ins.Name)
	}
	if icc, ok := ins.Options["com.docker.network.bridge.enable_icc"]; !ok || icc != "false" {
		return fmt.Errorf("docker: managed network %q requires com.docker.network.bridge.enable_icc=false (got %q)", ins.Name, icc)
	}
	if wantIface != "" {
		if iface := ins.Options["com.docker.network.bridge.name"]; iface != wantIface {
			return fmt.Errorf("docker: managed network %q bridge interface %q does not match required %q", ins.Name, iface, wantIface)
		}
	}
	return nil
}

func (p *Provider) cachedDaemonInfo(ctx context.Context) (system.Info, error) {
	now := p.clock.Now()
	p.isoMu.Lock()
	if p.infoCache != nil && now.Sub(p.infoCache.checkedAt) < p.cfg.IsolationCheckTTL {
		info := p.infoCache.info
		p.isoMu.Unlock()
		return info, nil
	}
	p.isoMu.Unlock()

	if err := p.cli.ready(ctx); err != nil {
		return system.Info{}, classify(err)
	}
	res, err := p.cli.Info(ctx, client.InfoOptions{})
	if err != nil {
		return system.Info{}, classify(err)
	}
	info := res.Info
	p.isoMu.Lock()
	p.infoCache = &daemonInfoCache{info: info, checkedAt: p.clock.Now()}
	p.isoMu.Unlock()
	return info, nil
}

// DaemonStatus reports raw daemon identity, available runtimes, and cached
// network/runtime isolation status without touching any database. When
// NetworkMode is "none", network isolation is verified directly; otherwise a
// missing or expired isolation cache triggers VerifyIsolation under
// singleflight. Transient daemon read errors never wipe a valid cache.
func (p *Provider) DaemonStatus(ctx context.Context) (execenv.DaemonStatus, error) {
	info, err := p.cachedDaemonInfo(ctx)
	if err != nil {
		return execenv.DaemonStatus{}, err
	}
	runtimes := sortedRuntimeNames(info)
	active := p.activeRuntime(info)

	st := execenv.DaemonStatus{
		ID:               info.ID,
		BootTime:         parseDaemonTime(info.SystemTime),
		Runtimes:         runtimes,
		ActiveRuntime:    active,
		UsesNamedVolumes: true,
	}

	if strings.EqualFold(strings.TrimSpace(p.cfg.NetworkMode), "none") {
		st.IsolationVerified = true
		st.StrongIsolation = IsIsolatingRuntime(active)
		return st, nil
	}

	now := p.clock.Now()
	bootKey := p.daemonBootKey(info)
	p.isoMu.Lock()
	cache := p.isoCache
	p.isoMu.Unlock()

	if cache != nil && cache.daemonID == info.ID && cache.bootKey == bootKey && now.Sub(cache.report.CheckedAt) < p.cfg.IsolationCheckTTL {
		st.IsolationVerified = cache.report.Verified
		st.StrongIsolation = cache.report.StrongIsolation
		if cache.report.ActiveRuntime != "" {
			st.ActiveRuntime = cache.report.ActiveRuntime
		}
		st.IsolationError = cache.report.Error
		return st, nil
	}

	rep, verr := p.VerifyIsolation(ctx)
	// Only fall back to a previously verified report when the CALLER's context
	// was canceled/timed out (e.g. short 2s capabilities check). If the 30s
	// shared probe itself timed out or failed while ctx is still live, fail closed.
	if verr != nil && ctx.Err() != nil &&
		cache != nil && cache.daemonID == info.ID && cache.bootKey == bootKey && cache.report.Verified {
		st.IsolationVerified = cache.report.Verified
		st.StrongIsolation = cache.report.StrongIsolation
		if cache.report.ActiveRuntime != "" {
			st.ActiveRuntime = cache.report.ActiveRuntime
		}
		st.IsolationError = cache.report.Error
		return st, nil
	}
	st.IsolationVerified = rep.Verified
	st.StrongIsolation = rep.StrongIsolation
	if rep.ActiveRuntime != "" {
		st.ActiveRuntime = rep.ActiveRuntime
	}
	if rep.Error != "" {
		st.IsolationError = rep.Error
	} else if verr != nil {
		st.IsolationError = verr.Error()
	}
	return st, nil
}

const isolationProbeTimeout = 30 * time.Second

// VerifyIsolation verifies managed bridge isolation using positive and negative
// controls through a short-lived probe container attached to mochy-sandbox:
//   - routed host/LAN canary (or bridge gateway) MUST time out via DROP (RST fails!)
//   - metadata 169.254.169.254:80 MUST time out via DROP (RST fails!)
//   - any configured BlockedCIDRs MUST time out via DROP
//   - external DNS MUST succeed (actionable sandbox.dns guidance on failure)
//   - actual container HostConfig.Runtime is verified against isolating runtimes
//
// Results are cached by (daemon_id, boot_key) for IsolationCheckTTL (default 15m)
// and concurrent calls coalesce through singleflight. The shared probe runs on a
// detached bounded context so short-lived callers (e.g. capabilities) cannot
// cancel it or poison the cache with context cancellation errors.
func (p *Provider) VerifyIsolation(ctx context.Context) (IsolationReport, error) {
	if err := p.cli.ready(ctx); err != nil {
		return IsolationReport{}, classify(err)
	}
	res, err := p.cli.Info(ctx, client.InfoOptions{})
	if err != nil {
		return IsolationReport{}, classify(err)
	}
	info := res.Info
	now := p.clock.Now()
	bootKey := p.daemonBootKey(info)

	p.isoMu.Lock()
	p.infoCache = &daemonInfoCache{info: info, checkedAt: now}
	if p.isoCache != nil && p.isoCache.daemonID == info.ID && p.isoCache.bootKey == bootKey &&
		now.Sub(p.isoCache.report.CheckedAt) < p.cfg.IsolationCheckTTL {
		rep := p.isoCache.report
		p.isoMu.Unlock()
		if !rep.Verified {
			return rep, errors.New(rep.Error)
		}
		return rep, nil
	}
	call := p.isoFlight
	leader := false
	if call == nil {
		call = &isoCall{done: make(chan struct{})}
		p.isoFlight = call
		leader = true
	}
	p.isoMu.Unlock()

	if leader {
		detached := context.WithoutCancel(ctx)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					call.err = fmt.Errorf("docker: isolation probe panic: %v", r)
				}
				p.isoMu.Lock()
				if p.isoFlight == call {
					p.isoFlight = nil
				}
				close(call.done)
				p.isoMu.Unlock()
			}()
			if !strings.EqualFold(strings.TrimSpace(p.cfg.NetworkMode), "none") {
				if pullErr := p.pull(detached, p.cfg.Image); pullErr != nil {
					call.err = fmt.Errorf("docker: isolation probe pull %s: %w", p.cfg.Image, pullErr)
					return
				}
			}
			probeCtx, cancel := context.WithTimeout(detached, isolationProbeTimeout)
			defer cancel()
			call.report, call.err = p.verifyIsolationOnce(probeCtx, info, bootKey, now)
		}()
	}

	select {
	case <-call.done:
		return call.report, call.err
	case <-ctx.Done():
		return IsolationReport{}, ctx.Err()
	}
}

func (p *Provider) verifyIsolationOnce(ctx context.Context, info system.Info, bootKey string, now time.Time) (IsolationReport, error) {
	active := p.activeRuntime(info)
	rep := IsolationReport{
		DaemonID:      info.ID,
		ActiveRuntime: active,
		CheckedAt:     now,
	}
	if strings.EqualFold(strings.TrimSpace(p.cfg.NetworkMode), "none") {
		rep.Verified = true
		rep.StrongIsolation = IsIsolatingRuntime(active)
		p.storeIsolation(info.ID, bootKey, rep)
		return rep, nil
	}
	bridgeID, err := p.EnsureBridge(ctx)
	if err != nil {
		rep.Error = err.Error()
		if !isContextCancelErr(err) {
			p.storeIsolation(info.ID, bootKey, rep)
		}
		return rep, err
	}
	rep.BridgeID = bridgeID

	if p.cfg.Runtime != "" {
		if _, ok := info.Runtimes[p.cfg.Runtime]; !ok {
			err := fmt.Errorf("docker: configured runtime %q is not registered on daemon %s", p.cfg.Runtime, info.ID)
			rep.Error = err.Error()
			p.storeIsolation(info.ID, bootKey, rep)
			return rep, err
		}
	}

	actualRuntime, err := p.runIsolationProbe(ctx, info)
	if err != nil {
		rep.Verified = false
		rep.StrongIsolation = false
		rep.Error = err.Error()
		if !isContextCancelErr(err) {
			p.storeIsolation(info.ID, bootKey, rep)
		}
		return rep, err
	}
	if actualRuntime != "" {
		rep.ActiveRuntime = actualRuntime
	}
	rep.Verified = true
	rep.StrongIsolation = IsIsolatingRuntime(actualRuntime)
	p.storeIsolation(info.ID, bootKey, rep)
	return rep, nil
}

func isContextCancelErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func (p *Provider) storeIsolation(daemonID, bootKey string, rep IsolationReport) {
	p.isoMu.Lock()
	p.isoCache = &isolationCache{daemonID: daemonID, bootKey: bootKey, report: rep}
	p.isoMu.Unlock()
}

func (p *Provider) runIsolationProbe(ctx context.Context, info system.Info) (string, error) {
	img := p.cfg.Image
	if err := p.pull(ctx, img); err != nil {
		return "", fmt.Errorf("docker: isolation probe pull %s: %w", img, err)
	}
	var imgInfo client.ImageInspectResult
	if ins, err := p.cli.ImageInspect(ctx, img); err == nil {
		imgInfo = ins
	}
	arch := imgInfo.Architecture
	if arch == "" {
		arch = info.Architecture
	}
	normArch, ok := sandboxhelper.NormalizeArch(arch)
	if !ok {
		return "", fmt.Errorf("docker: unsupported isolation probe architecture %q", arch)
	}
	bin, ok := p.helperBinary(normArch)
	if !ok {
		return "", fmt.Errorf("docker: server is missing sandbox-helper.%s for the isolation check. Ask the server administrator to install it", normArch)
	}

	canaryTarget, err := p.resolveCanaryTarget(ctx)
	if err != nil {
		return "", err
	}

	probeName := fmt.Sprintf("%s-iso-probe-%s", p.cfg.LabelPrefix, randomHex(6))
	initTrue := true
	hostCfg := &container.HostConfig{
		Init:        &initTrue,
		Runtime:     p.cfg.Runtime,
		CapDrop:     []string{"NET_RAW", "MKNOD"},
		SecurityOpt: []string{"no-new-privileges:true"},
		NetworkMode: container.NetworkMode(p.cfg.BridgeName),
	}
	if dns, err := parseDNSAddrs(p.cfg.DNS); err != nil {
		return "", err
	} else if len(dns) > 0 {
		hostCfg.DNS = dns
	}
	resp, err := p.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image: img,
			Cmd:   []string{"sleep", "60"},
			Labels: map[string]string{
				p.label("probe"): "isolation",
			},
		},
		HostConfig: hostCfg,
		Name:       probeName,
	})
	if err != nil {
		return "", classify(err)
	}
	defer func() {
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if _, rerr := p.cli.ContainerRemove(cleanCtx, resp.ID, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true}); rerr != nil && !cerrdefs.IsNotFound(rerr) {
			p.log.WarnContext(cleanCtx, "docker: remove isolation probe container failed", "container", resp.ID, "err", rerr)
		}
	}()

	if err := p.copyFiles(ctx, resp.ID, "/tmp", []tarFileEntry{
		{Name: ".mochy-execenv/", Mode: 0o1777, IsDir: true},
		{Name: ".mochy-execenv/mochy-helper", Mode: 0o755, Body: bin},
	}); err != nil {
		return "", fmt.Errorf("docker: stage isolation probe helper: %w", classify(err))
	}
	if _, err := p.cli.ContainerStart(ctx, resp.ID, client.ContainerStartOptions{}); err != nil {
		return "", classify(err)
	}
	ins, err := p.cli.ContainerInspect(ctx, resp.ID, client.ContainerInspectOptions{})
	if err != nil {
		return "", classify(err)
	}
	if err := p.verifyContainerRuntime(ins.Container); err != nil {
		return "", err
	}
	actualRuntime := ""
	if ins.Container.HostConfig != nil {
		actualRuntime = strings.TrimSpace(ins.Container.HostConfig.Runtime)
	}
	if actualRuntime == "" && p.cfg.Runtime == "" {
		actualRuntime = strings.TrimSpace(info.DefaultRuntime)
	}

	// Negative control 1: routed host/LAN canary (or bridge gateway) must DROP (timeout), never RST/ok.
	if err := p.assertDropped(ctx, resp.ID, canaryTarget, "routed host/gateway canary"); err != nil {
		return actualRuntime, err
	}
	// Negative control 2: link-local metadata must DROP (timeout), never RST/ok.
	if err := p.assertDropped(ctx, resp.ID, metadataProbeTarget, "metadata endpoint"); err != nil {
		return actualRuntime, err
	}
	// Negative control 3: operator-configured BlockedCIDRs must also DROP.
	for _, cidr := range parseCSV(p.cfg.BlockedCIDRs) {
		target, ok := probeTargetForCIDR(cidr)
		if !ok {
			return actualRuntime, fmt.Errorf("docker: invalid blocked CIDR %q", cidr)
		}
		if err := p.assertDropped(ctx, resp.ID, target, "blocked CIDR "+cidr); err != nil {
			return actualRuntime, err
		}
	}
	// Positive control: external DNS must resolve cleanly.
	if err := p.assertDNSResolves(ctx, resp.ID, defaultDNSProbeHost); err != nil {
		return actualRuntime, err
	}
	return actualRuntime, nil
}

func probeTargetForCIDR(raw string) (string, bool) {
	pfx, err := netip.ParsePrefix(strings.TrimSpace(raw))
	if err != nil {
		return "", false
	}
	addr := pfx.Masked().Addr()
	if addr.Is4() && pfx.Bits() <= 30 {
		addr = addr.Next()
	} else if addr.Is6() && pfx.Bits() <= 126 {
		addr = addr.Next()
	}
	return net.JoinHostPort(addr.String(), "80"), true
}

func (p *Provider) resolveCanaryTarget(ctx context.Context) (string, error) {
	if p.cfg.CanaryAddr != "" {
		return p.cfg.CanaryAddr, nil
	}
	ins, err := p.cli.NetworkInspect(ctx, p.cfg.BridgeName, client.NetworkInspectOptions{})
	if err != nil {
		return "", classify(err)
	}
	for _, cfg := range ins.Network.IPAM.Config {
		if cfg.Gateway.IsValid() {
			return net.JoinHostPort(cfg.Gateway.String(), "80"), nil
		}
	}
	return "", fmt.Errorf("docker: bridge %q has no gateway IP for isolation canary; set sandbox canary address", p.cfg.BridgeName)
}

func (p *Provider) assertDropped(ctx context.Context, cid, target, desc string) error {
	outcomes, err := p.runProbeHelper(ctx, cid, "--tcp", target, "--timeout", "1500ms")
	if err != nil {
		return err
	}
	if len(outcomes) != 1 {
		return fmt.Errorf("docker: isolation probe %s (%s) returned %d results", desc, target, len(outcomes))
	}
	o := outcomes[0]
	switch o.Outcome {
	case "timeout":
		return nil
	case "refused":
		return fmt.Errorf("docker: isolation probe %s (%s) received TCP RST (refused) instead of firewall DROP; run scripts/sandbox/setup-firewall.sh", desc, target)
	case "ok":
		return fmt.Errorf("docker: isolation probe %s (%s) connected unexpectedly; firewall DROP rules are not active", desc, target)
	default:
		return fmt.Errorf("docker: isolation probe %s (%s) failed with %s: %s", desc, target, o.Outcome, o.Error)
	}
}

func (p *Provider) assertDNSResolves(ctx context.Context, cid, host string) error {
	outcomes, err := p.runProbeHelper(ctx, cid, "--dns", host, "--timeout", "3s")
	if err != nil {
		return err
	}
	if len(outcomes) != 1 || outcomes[0].Outcome != "ok" {
		detail := ""
		if len(outcomes) == 1 {
			detail = outcomes[0].Error
		}
		return fmt.Errorf("docker: isolation probe external DNS lookup for %s failed (%s); configure sandbox.dns with reachable external resolvers (e.g. 1.1.1.1,8.8.8.8)", host, detail)
	}
	return nil
}

func (p *Provider) runProbeHelper(ctx context.Context, cid string, args ...string) ([]probeOutcome, error) {
	argv := append([]string{helperBinPath, "probe-net"}, args...)
	r, err := p.helper(ctx, cid, argv, nil)
	if err != nil {
		return nil, err
	}
	if r.Code != 0 {
		return nil, fmt.Errorf("docker: probe-net exited %d: %s", r.Code, strings.TrimSpace(string(r.Stderr)))
	}
	var out []probeOutcome
	if err := json.Unmarshal(r.Stdout, &out); err != nil {
		return nil, fmt.Errorf("docker: decode probe-net output: %w", err)
	}
	return out, nil
}

func (p *Provider) activeRuntime(info system.Info) string {
	if p.cfg.Runtime != "" {
		return p.cfg.Runtime
	}
	return info.DefaultRuntime
}

func sortedRuntimeNames(info system.Info) []string {
	names := make([]string, 0, len(info.Runtimes))
	for name := range info.Runtimes {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// readHostBootID reads the Linux kernel boot UUID when available so host
// reboots (which can flush non-persistent firewall rules) invalidate cached
// isolation verification results even when kernel/OS strings are unchanged.
var readHostBootID = func() string {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (p *Provider) daemonBootKey(info system.Info) string {
	return strings.Join([]string{
		readHostBootID(),
		info.KernelVersion,
		info.OperatingSystem,
		info.DefaultRuntime,
		strings.TrimSpace(p.cfg.NetworkMode),
		strings.TrimSpace(p.cfg.BridgeName),
		strings.TrimSpace(p.cfg.BridgeSubnet),
		strings.TrimSpace(p.cfg.BlockedCIDRs),
		strings.TrimSpace(p.cfg.Runtime),
	}, "|")
}

func parseDaemonTime(raw string) time.Time {
	if raw == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}
	}
	return t
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error on supported platforms
	return hex.EncodeToString(b)
}
