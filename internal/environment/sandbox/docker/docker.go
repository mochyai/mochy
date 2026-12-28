// Package docker is the execenv provider whose worlds are Docker
// containers. A container is created per WorldKey (or caller-supplied opaque
// ContainerName), labelled with its owner and Label; its processes run under a
// shell shim inside the container whose records (claim, pids, output, seal)
// live in the container itself, so any server process, a restarted one
// included, reads the same facts.
package docker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/client"

	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
)

// Image pull policies.
const (
	PullIfNotPresent = "if-not-present"
	PullAlways       = "always"
	PullNever        = "never"
)

// Named resource profiles and capability tiers.
const (
	ProfileDefault = "default"
	ProfileHeavy   = "heavy"

	TierStandard = "standard"
	TierElevated = "elevated"

	DefaultBridgeName   = "mochy-sandbox"
	DefaultBridgeIface  = "br-mochy-sb"
	DefaultBridgeSubnet = "10.200.0.0/16"
)

// ProfileSpec holds the container resource limits for a named profile or ceiling.
type ProfileSpec struct {
	MemoryBytes int64
	NanoCPUs    int64
	ShmSize     int64
	PidsLimit   int64
}

// DefaultProfileSpec and HeavyProfileSpec are the built-in sandbox resource
// profiles; DefaultMaxResourcesSpec bounds overrides.
var (
	DefaultProfileSpec = ProfileSpec{
		MemoryBytes: 2 << 30,
		NanoCPUs:    2_000_000_000,
		ShmSize:     256 << 20,
		PidsLimit:   1024,
	}
	HeavyProfileSpec = ProfileSpec{
		MemoryBytes: 4 << 30,
		NanoCPUs:    4_000_000_000,
		ShmSize:     1 << 30,
		PidsLimit:   4096,
	}
	DefaultMaxResourcesSpec = ProfileSpec{
		MemoryBytes: 8 << 30,
		NanoCPUs:    8_000_000_000,
		ShmSize:     2 << 30,
		PidsLimit:   8192,
	}
)

// Config is the backend's settings; zero fields fall back to Defaults.
// All fields stay comparable so config equality tests remain simple.
type Config struct {
	// Provider is the Ref.Provider this backend answers to.
	Provider    string
	LabelPrefix string
	Image       string
	MemoryBytes int64
	NanoCPUs    int64
	ShmSize     int64
	PidsLimit   int64
	// DisableInit turns off PID 1 init reaping when true; default enables init.
	DisableInit bool
	// Runtime selects an OCI runtime (e.g. runsc, kata-runtime, sysbox-runc).
	Runtime string
	// AllowElevated allows CapabilityTier="elevated" with ElevatedCaps.
	AllowElevated bool
	// ElevatedCaps is a comma-separated allowlist of extra Linux capabilities
	// granted only to elevated worlds (never --privileged).
	ElevatedCaps string
	// DefaultProfile, HeavyProfile, and MaxResources configure named profiles
	// and per-world ceilings.
	DefaultProfile ProfileSpec
	HeavyProfile   ProfileSpec
	MaxResources   ProfileSpec
	// TaskTimeout bounds one helper command the backend runs for a file
	// operation when the caller set no deadline of its own.
	TaskTimeout time.Duration
	// MaxOutputBytes caps what a helper command's output keeps.
	MaxOutputBytes int
	PullPolicy     string
	// WorkDir overrides the per-container work dir ($HOME, else the
	// image's, else /).
	WorkDir string
	// NetworkMode is empty for Docker's default or names the sandbox bridge / "none".
	NetworkMode string
	// BridgeName, BridgeIface, BridgeSubnet, DNS, BlockedCIDRs and CanaryAddr
	// configure the managed single bridge and isolation verification.
	BridgeName   string
	BridgeIface  string
	BridgeSubnet string
	DNS          string
	BlockedCIDRs string
	CanaryAddr   string
	// HelperDir overrides where sandbox-helper.{amd64,arm64} binaries are located.
	HelperDir string
	// IsolationCheckTTL bounds caching of VerifyIsolation results (default 15m).
	IsolationCheckTTL time.Duration
	// Clock supplies time for cache TTLs and deadlines; nil uses wallclock.Clock.
	Clock kernel.Clock
}

// Defaults are the neutral Debian-based defaults and resource quotas.
var Defaults = Config{
	Provider:          "docker",
	LabelPrefix:       "devops",
	Image:             "debian:bookworm-slim",
	MemoryBytes:       DefaultProfileSpec.MemoryBytes,
	NanoCPUs:          DefaultProfileSpec.NanoCPUs,
	ShmSize:           DefaultProfileSpec.ShmSize,
	PidsLimit:         DefaultProfileSpec.PidsLimit,
	DefaultProfile:    DefaultProfileSpec,
	HeavyProfile:      HeavyProfileSpec,
	MaxResources:      DefaultMaxResourcesSpec,
	TaskTimeout:       60 * time.Second,
	MaxOutputBytes:    16 << 20,
	PullPolicy:        PullIfNotPresent,
	BridgeName:        DefaultBridgeName,
	BridgeIface:       DefaultBridgeIface,
	BridgeSubnet:      DefaultBridgeSubnet,
	IsolationCheckTTL: 15 * time.Minute,
}

func (c Config) withDefaults() Config {
	d := Defaults
	pick := func(v, def string) string {
		if v == "" {
			return def
		}
		return v
	}
	c.Provider = pick(c.Provider, d.Provider)
	c.LabelPrefix = pick(c.LabelPrefix, d.LabelPrefix)
	c.Image = pick(c.Image, d.Image)
	c.PullPolicy = pick(c.PullPolicy, d.PullPolicy)
	c.BridgeName = pick(c.BridgeName, d.BridgeName)
	c.BridgeIface = pick(c.BridgeIface, d.BridgeIface)
	c.BridgeSubnet = pick(c.BridgeSubnet, d.BridgeSubnet)
	for v, def := range map[*int64]int64{
		&c.MemoryBytes: d.MemoryBytes,
		&c.NanoCPUs:    d.NanoCPUs,
		&c.ShmSize:     d.ShmSize,
		&c.PidsLimit:   d.PidsLimit,
	} {
		if *v <= 0 {
			*v = def
		}
	}
	c.DefaultProfile = fillProfile(c.DefaultProfile, ProfileSpec{
		MemoryBytes: c.MemoryBytes, NanoCPUs: c.NanoCPUs, ShmSize: c.ShmSize, PidsLimit: c.PidsLimit,
	})
	c.HeavyProfile = fillProfile(c.HeavyProfile, d.HeavyProfile)
	c.MaxResources = fillProfile(c.MaxResources, d.MaxResources)
	if c.TaskTimeout <= 0 {
		c.TaskTimeout = d.TaskTimeout
	}
	if c.MaxOutputBytes <= 0 {
		c.MaxOutputBytes = d.MaxOutputBytes
	}
	if c.IsolationCheckTTL <= 0 {
		c.IsolationCheckTTL = d.IsolationCheckTTL
	}
	return c
}

func fillProfile(p, def ProfileSpec) ProfileSpec {
	if p.MemoryBytes <= 0 {
		p.MemoryBytes = def.MemoryBytes
	}
	if p.NanoCPUs <= 0 {
		p.NanoCPUs = def.NanoCPUs
	}
	if p.ShmSize <= 0 {
		p.ShmSize = def.ShmSize
	}
	if p.PidsLimit <= 0 {
		p.PidsLimit = def.PidsLimit
	}
	return p
}

// Validate refuses settings the backend cannot run with.
func (c Config) Validate() error {
	switch c.PullPolicy {
	case "", PullIfNotPresent, PullAlways, PullNever:
	default:
		return fmt.Errorf("docker: image pull policy %q (want %s, %s or %s)", c.PullPolicy, PullIfNotPresent, PullAlways, PullNever)
	}
	if c.WorkDir != "" && !strings.HasPrefix(c.WorkDir, "/") {
		return fmt.Errorf("docker: work dir %q is not absolute", c.WorkDir)
	}
	return nil
}

// resolveResources selects a container's resource limits from spec's named
// profile plus explicit overrides, refusing values above MaxResources.
func (c Config) resolveResources(spec execenv.Spec) (ProfileSpec, error) {
	var base ProfileSpec
	switch spec.Profile {
	case "", ProfileDefault:
		base = c.DefaultProfile
	case ProfileHeavy:
		base = c.HeavyProfile
	default:
		return ProfileSpec{}, fmt.Errorf("docker: unknown profile %q", spec.Profile)
	}
	if spec.MemoryBytes > 0 {
		base.MemoryBytes = spec.MemoryBytes
	}
	if spec.NanoCPUs > 0 {
		base.NanoCPUs = spec.NanoCPUs
	}
	if spec.ShmSize > 0 {
		base.ShmSize = spec.ShmSize
	}
	if spec.PidsLimit > 0 {
		base.PidsLimit = spec.PidsLimit
	}
	ceil := c.MaxResources
	if ceil.MemoryBytes > 0 && base.MemoryBytes > ceil.MemoryBytes {
		return ProfileSpec{}, fmt.Errorf("docker: memory %d exceeds ceiling %d", base.MemoryBytes, ceil.MemoryBytes)
	}
	if ceil.NanoCPUs > 0 && base.NanoCPUs > ceil.NanoCPUs {
		return ProfileSpec{}, fmt.Errorf("docker: nano_cpus %d exceeds ceiling %d", base.NanoCPUs, ceil.NanoCPUs)
	}
	if ceil.ShmSize > 0 && base.ShmSize > ceil.ShmSize {
		return ProfileSpec{}, fmt.Errorf("docker: shm_size %d exceeds ceiling %d", base.ShmSize, ceil.ShmSize)
	}
	if ceil.PidsLimit > 0 && base.PidsLimit > ceil.PidsLimit {
		return ProfileSpec{}, fmt.Errorf("docker: pids_limit %d exceeds ceiling %d", base.PidsLimit, ceil.PidsLimit)
	}
	return base, nil
}

// Provider implements execenv.Provisioner on one Docker daemon. It holds
// no state a peer needs: per-container probes are caches, and the only
// thing it keeps alone is a terminal process's attach connection.
type Provider struct {
	id    string
	cli   api
	cfg   Config
	log   *slog.Logger
	clock kernel.Clock

	mu    sync.Mutex
	state map[string]*posix.WorldState // by container ID
	ttys  map[ttyKey]*ttyProc

	deferred posix.DeferredQueue

	isoMu     sync.Mutex
	isoCache  *isolationCache
	infoCache *daemonInfoCache
	isoFlight *isoCall
}

var (
	_ execenv.Provisioner   = (*Provider)(nil)
	_ execenv.Inventory     = (*Provider)(nil)
	_ execenv.Suspender     = (*Provider)(nil)
	_ execenv.VolumeCleaner = (*Provider)(nil)
	_ execenv.Dialer        = (*Provider)(nil)
	_ execenv.Deferrer      = (*Provider)(nil)
	_ execenv.DaemonInfo    = (*Provider)(nil)
)

// Driver returns the Docker provider descriptor with all supported capabilities.
func (p *Provider) Driver() execenv.Driver {
	return execenv.Driver{
		Provisioner:   p,
		Inventory:     p,
		Suspender:     p,
		VolumeCleaner: p,
		Dialer:        p,
		DaemonInfo:    p,
		Deferrer:      p,
	}
}

// New makes a client of the daemon the environment or the active Docker
// CLI context names. It does not connect: Ping, or the first call, does
// and negotiates the API version; a daemon that comes up later is used
// then.
func New(cfg Config, log *slog.Logger) (*Provider, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	opts := []client.Opt{client.FromEnv}
	if host := resolveDockerHost(); host != "" {
		log.Info("docker: using the host of the CLI context", "host", host)
		opts = append([]client.Opt{client.WithHost(host)}, opts...)
	}
	cli, err := client.New(opts...)
	if err != nil {
		return nil, fmt.Errorf("docker: client: %w", err)
	}
	return newProvider(&negotiated{Client: cli}, cfg, log), nil
}

// Ping asks the daemon whether it answers, and negotiates the API version
// with it.
func (p *Provider) Ping(ctx context.Context) error {
	if err := p.cli.ready(ctx); err != nil {
		return fmt.Errorf("docker: ping daemon: %w", classify(err))
	}
	return nil
}

func newProvider(cli api, cfg Config, log *slog.Logger) *Provider {
	cfg = cfg.withDefaults()
	clk := cfg.Clock
	if clk == nil {
		clk = wallclock.Clock{}
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Provider{
		id:    cfg.Provider,
		cli:   cli,
		cfg:   cfg,
		log:   log,
		clock: clk,
		state: map[string]*posix.WorldState{},
		ttys:  map[ttyKey]*ttyProc{},
	}
}

// Close releases the client.
func (p *Provider) Close() error { return p.cli.Close() }

func (p *Provider) label(name string) string { return p.cfg.LabelPrefix + "." + name }

// The container labels: the owner under the old runner's key; the
// caller's Label under the old runner's tree key, which environment fills
// with the tree as the old runner did; and the WorldKey Ensure made the
// container for. A container with the owner key (its value may be empty,
// as the old runner's were without auth) is this backend's.
func (p *Provider) ownerLabel() string { return p.label("user_id") }
func (p *Provider) worldLabel() string { return p.label("tree_id") }
func (p *Provider) keyLabel() string   { return p.label("key") }

// withTaskTimeout bounds ctx by TaskTimeout only when the caller set no
// deadline, so an explicit per-call limit can extend past the default.
func (p *Provider) withTaskTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok || p.cfg.TaskTimeout <= 0 {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, p.cfg.TaskTimeout)
}

// classify maps a daemon error onto the seam: a missing container is
// ErrNotFound, a daemon that cannot be reached or a container that is not
// running is ErrUnavailable; ctx errors pass through.
func classify(err error) error {
	var op *net.OpError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case client.IsErrConnectionFailed(err), cerrdefs.IsUnavailable(err), errors.As(err, &op):
		return fmt.Errorf("%w: %v", execenv.ErrUnavailable, err)
	case cerrdefs.IsNotFound(err) && isNoContainer(err):
		return fmt.Errorf("%w: %v", execenv.ErrNotFound, err)
	case notRunning(err):
		return fmt.Errorf("%w: %v", execenv.ErrUnavailable, err)
	}
	return err
}

func isNoContainer(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "no such container")
}

func notRunning(err error) bool {
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "is not running") || strings.Contains(m, "is paused") || strings.Contains(m, "is restarting")
}

// gone reports a container that no longer exists or no longer runs, after
// which a cleanup has nothing left to stop.
func gone(err error) bool {
	return err != nil && (errors.Is(err, execenv.ErrNotFound) || isNoContainer(err) || notRunning(err))
}
