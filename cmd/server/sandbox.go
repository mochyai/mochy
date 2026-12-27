package main

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/environment/sandbox/docker"
	"github.com/mochyai/mochy/internal/environment/sandbox/e2b"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// sandboxSetting picks the sandbox: --sandbox=docker|e2b|none, MOCHY_SANDBOX,
// or the deploy file's runner.enabled / e2b.enabled; "none" or empty runs none.
const sandboxSetting = "sandbox"

// sandboxConfig resolves docker.Config and the optional RequireFirewall
// override from YAML runner.* fields plus MOCHY_SANDBOX_* env vars (with
// legacy RUNNER_* aliases). Zero fields defer to docker.Defaults.
func sandboxConfig(f *deployFile, getenv func(string) string) (docker.Config, *bool, error) {
	var (
		c               docker.Config
		requireFirewall *bool
	)
	if f != nil {
		r := f.Runner
		c = docker.Config{
			LabelPrefix:    r.LabelPrefix,
			Image:          r.DefaultImage,
			MemoryBytes:    r.MemoryLimit,
			NanoCPUs:       r.NanoCPUs,
			ShmSize:        r.ShmSize,
			PidsLimit:      r.PidsLimit,
			DisableInit:    r.DisableInit,
			PullPolicy:     r.PullPolicy,
			MaxOutputBytes: r.MaxOutputBytes,
			NetworkMode:    r.NetworkMode,
			WorkDir:        r.WorkDir,
			Runtime:        r.Runtime,
			AllowElevated:  r.AllowElevated,
			ElevatedCaps:   strings.Join(r.ElevatedCaps, ","),
			HeavyProfile: docker.ProfileSpec{
				MemoryBytes: r.HeavyMemoryLimit,
				NanoCPUs:    r.HeavyNanoCPUs,
				ShmSize:     r.HeavyShmSize,
				PidsLimit:   r.HeavyPidsLimit,
			},
			MaxResources: docker.ProfileSpec{
				MemoryBytes: r.MaxMemoryLimit,
				NanoCPUs:    r.MaxNanoCPUs,
				ShmSize:     r.MaxShmSize,
				PidsLimit:   r.MaxPidsLimit,
			},
			BridgeName:   r.BridgeName,
			BridgeIface:  r.BridgeIface,
			BridgeSubnet: r.BridgeSubnet,
			DNS:          strings.Join(r.DNS, ","),
			BlockedCIDRs: strings.Join(r.BlockedCIDRs, ","),
			CanaryAddr:   r.CanaryAddr,
			HelperDir:    r.HelperDir,
		}
		if r.TaskTimeout > 0 {
			c.TaskTimeout = time.Duration(r.TaskTimeout) * time.Second
		}
		requireFirewall = r.RequireFirewall
	}

	firstEnv := func(names ...string) string {
		for _, k := range names {
			if v := getenv(k); v != "" {
				return v
			}
		}
		return ""
	}

	if v := firstEnv("MOCHY_SANDBOX_LABEL_PREFIX"); v != "" {
		c.LabelPrefix = v
	}
	if v := firstEnv("MOCHY_SANDBOX_IMAGE", "RUNNER_DEFAULT_IMAGE"); v != "" {
		c.Image = v
	}
	if v := firstEnv("MOCHY_SANDBOX_WORK_DIR", "RUNNER_WORK_DIR"); v != "" {
		c.WorkDir = v
	}
	if v := firstEnv("MOCHY_SANDBOX_PULL_POLICY"); v != "" {
		c.PullPolicy = v
	}
	if v := firstEnv("MOCHY_SANDBOX_NETWORK_MODE"); v != "" {
		c.NetworkMode = v
	}
	if v := firstEnv("MOCHY_SANDBOX_RUNTIME"); v != "" {
		c.Runtime = v
	}
	if v := firstEnv("MOCHY_SANDBOX_ELEVATED_CAPS"); v != "" {
		c.ElevatedCaps = v
	}
	if v := firstEnv("MOCHY_SANDBOX_BRIDGE_NAME"); v != "" {
		c.BridgeName = v
	}
	if v := firstEnv("MOCHY_SANDBOX_BRIDGE_IFACE"); v != "" {
		c.BridgeIface = v
	}
	if v := firstEnv("MOCHY_SANDBOX_BRIDGE_SUBNET"); v != "" {
		c.BridgeSubnet = v
	}
	if v := firstEnv("MOCHY_SANDBOX_DNS"); v != "" {
		c.DNS = v
	}
	if v := firstEnv("MOCHY_SANDBOX_BLOCKED_CIDRS"); v != "" {
		c.BlockedCIDRs = v
	}
	if v := firstEnv("MOCHY_SANDBOX_CANARY_ADDR"); v != "" {
		c.CanaryAddr = v
	}
	if v := firstEnv("MOCHY_SANDBOX_HELPER_DIR"); v != "" {
		c.HelperDir = v
	}

	int64Envs := []struct {
		key string
		dst *int64
	}{
		{"MOCHY_SANDBOX_MEMORY_BYTES", &c.MemoryBytes},
		{"MOCHY_SANDBOX_NANO_CPUS", &c.NanoCPUs},
		{"MOCHY_SANDBOX_SHM_SIZE", &c.ShmSize},
		{"MOCHY_SANDBOX_PIDS_LIMIT", &c.PidsLimit},
		{"MOCHY_SANDBOX_HEAVY_MEMORY_BYTES", &c.HeavyProfile.MemoryBytes},
		{"MOCHY_SANDBOX_HEAVY_NANO_CPUS", &c.HeavyProfile.NanoCPUs},
		{"MOCHY_SANDBOX_HEAVY_SHM_SIZE", &c.HeavyProfile.ShmSize},
		{"MOCHY_SANDBOX_HEAVY_PIDS_LIMIT", &c.HeavyProfile.PidsLimit},
		{"MOCHY_SANDBOX_MAX_MEMORY_BYTES", &c.MaxResources.MemoryBytes},
		{"MOCHY_SANDBOX_MAX_NANO_CPUS", &c.MaxResources.NanoCPUs},
		{"MOCHY_SANDBOX_MAX_SHM_SIZE", &c.MaxResources.ShmSize},
		{"MOCHY_SANDBOX_MAX_PIDS_LIMIT", &c.MaxResources.PidsLimit},
	}
	for _, item := range int64Envs {
		if v := getenv(item.key); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return docker.Config{}, nil, fmt.Errorf("%s: %w", item.key, err)
			}
			*item.dst = n
		}
	}
	if v := getenv("MOCHY_SANDBOX_MAX_OUTPUT_BYTES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return docker.Config{}, nil, fmt.Errorf("MOCHY_SANDBOX_MAX_OUTPUT_BYTES: %w", err)
		}
		c.MaxOutputBytes = n
	}
	if v := getenv("MOCHY_SANDBOX_TASK_TIMEOUT"); v != "" {
		d, err := parseDurationOrSeconds(v)
		if err != nil {
			return docker.Config{}, nil, fmt.Errorf("MOCHY_SANDBOX_TASK_TIMEOUT: %w", err)
		}
		c.TaskTimeout = d
	}
	if v := getenv("MOCHY_SANDBOX_DISABLE_INIT"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return docker.Config{}, nil, fmt.Errorf("MOCHY_SANDBOX_DISABLE_INIT: %w", err)
		}
		c.DisableInit = b
	}
	if v := getenv("MOCHY_SANDBOX_ALLOW_ELEVATED"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return docker.Config{}, nil, fmt.Errorf("MOCHY_SANDBOX_ALLOW_ELEVATED: %w", err)
		}
		c.AllowElevated = b
	}
	if v := getenv("MOCHY_SANDBOX_REQUIRE_FIREWALL"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return docker.Config{}, nil, fmt.Errorf("MOCHY_SANDBOX_REQUIRE_FIREWALL: %w", err)
		}
		requireFirewall = &b
	}

	if err := validateSandboxNetworkMode(c.NetworkMode, c.BridgeName, requireFirewall); err != nil {
		return docker.Config{}, nil, err
	}
	c.Provider = string(domain.SandboxDocker)
	return c, requireFirewall, nil
}

func parseDurationOrSeconds(raw string) (time.Duration, error) {
	if n, err := strconv.Atoi(raw); err == nil {
		return time.Duration(n) * time.Second, nil
	}
	return time.ParseDuration(raw)
}

// validateSandboxNetworkMode refuses insecure network modes: "bridge" and
// "default" fail with migration guidance toward the managed mochy-sandbox
// bridge, while "host" and "container:*" are rejected outright. When firewall
// enforcement is required (the default), arbitrary unverified network names
// other than the configured managed bridge are also refused.
func validateSandboxNetworkMode(mode, bridgeName string, requireFirewall *bool) error {
	trimmed := strings.TrimSpace(mode)
	m := strings.ToLower(trimmed)
	expectedBridge := strings.TrimSpace(bridgeName)
	if expectedBridge == "" {
		expectedBridge = docker.DefaultBridgeName
	}
	switch {
	case m == "", m == "none":
		return nil
	case m == "bridge", m == "default":
		return fmt.Errorf("sandbox network_mode %q is not supported (Docker's default bridge allows container-to-container and host/LAN access); omit network_mode to use the managed %s bridge with scripts/sandbox/setup-firewall.sh, or set %q for offline sandboxes", mode, expectedBridge, "none")
	case m == "host":
		return fmt.Errorf("sandbox network_mode %q is refused", mode)
	case strings.HasPrefix(m, "container:"):
		return fmt.Errorf("sandbox network_mode %q is refused", mode)
	case trimmed == expectedBridge:
		return nil
	default:
		if requireFirewall == nil || *requireFirewall {
			return fmt.Errorf("sandbox network_mode %q is not verified by firewall enforcement (only %q or %q is allowed unless require_firewall is explicitly false)", mode, expectedBridge, "none")
		}
		return nil
	}
}

// resolveDockerNetworkMode maps empty NetworkMode onto the managed bridge
// (c.BridgeName or mochy-sandbox) so sandboxes never attach to Docker's
// default bridge.
func resolveDockerNetworkMode(c docker.Config) docker.Config {
	if c.NetworkMode == "" {
		if c.BridgeName != "" {
			c.NetworkMode = c.BridgeName
		} else {
			c.NetworkMode = docker.DefaultBridgeName
		}
	}
	return c
}

// planSandbox is the sandbox the flag names, or with none given the deploy
// file's runner.enabled or e2b.enabled.
func planSandbox(flagValue string, f *deployFile) (domain.SandboxProviderID, error) {
	switch flagValue {
	case "":
		if f != nil && f.Runner.Enabled && f.E2B.Enabled {
			return "", fmt.Errorf("%w: both runner.enabled and e2b.enabled are set; pass --sandbox=docker or --sandbox=e2b", domain.ErrInvalidConfig)
		}
		if f != nil && f.E2B.Enabled {
			return domain.SandboxE2B, nil
		}
		if f != nil && f.Runner.Enabled {
			return domain.SandboxDocker, nil
		}
		return "", nil
	case "none":
		return "", nil
	case string(domain.SandboxDocker):
		return domain.SandboxDocker, nil
	case string(domain.SandboxE2B):
		return domain.SandboxE2B, nil
	}
	return "", fmt.Errorf("%w: sandbox %q (docker, e2b, or none)", domain.ErrInvalidConfig, flagValue)
}

// e2bConfig resolves e2b.Config, the optional RequireFirewall override, and
// whether elevated tier was requested from YAML e2b.* plus E2B_* and shared
// MOCHY_SANDBOX_* env vars. E2B_API_KEY is stored as kernel.Secret.
func e2bConfig(f *deployFile, getenv func(string) string) (e2b.Config, *bool, bool, error) {
	var (
		c               e2b.Config
		requireFirewall *bool
		allowElevated   bool
		extraBlocked    string
	)
	if f != nil {
		e := f.E2B
		c = e2b.Config{
			LabelPrefix:            e.LabelPrefix,
			APIKey:                 kernel.NewSecret(e.APIKey),
			Domain:                 e.Domain,
			APIURL:                 e.APIURL,
			SandboxURL:             e.SandboxURL,
			Template:               e.Template,
			HeavyTemplate:          e.HeavyTemplate,
			Resizable:              e.Resizable,
			TimeoutSeconds:         e.Timeout,
			PausedRetentionSeconds: e.PausedRetentionSeconds,
			DenyOut:                strings.Join(e.NetworkDenyOut, ","),
			AllowOut:               strings.Join(e.NetworkAllowOut, ","),
			DNS:                    strings.Join(e.DNS, ","),
			AllowPublicTraffic:     e.AllowPublicTraffic,
			User:                   e.User,
			HelperDir:              e.HelperDir,
			MaxOutputBytes:         e.MaxOutputBytes,
			LegacyAPI:              e.LegacyAPI,
		}
		if e.TaskTimeout > 0 {
			c.TaskTimeout = time.Duration(e.TaskTimeout) * time.Second
		}
		if c.HelperDir == "" {
			c.HelperDir = f.Runner.HelperDir
		}
		extraBlocked = strings.Join(f.Runner.BlockedCIDRs, ",")
		requireFirewall = f.Runner.RequireFirewall
	}

	if v := getenv("E2B_API_KEY"); v != "" {
		c.APIKey = kernel.NewSecret(v)
	}
	if v := getenv("E2B_LABEL_PREFIX"); v != "" {
		c.LabelPrefix = v
	}
	if v := getenv("E2B_DOMAIN"); v != "" {
		c.Domain = v
	}
	if v := getenv("E2B_API_URL"); v != "" {
		c.APIURL = v
	}
	if v := getenv("E2B_SANDBOX_URL"); v != "" {
		c.SandboxURL = v
	}
	if v := getenv("E2B_TEMPLATE"); v != "" {
		c.Template = v
	}
	if v := getenv("E2B_HEAVY_TEMPLATE"); v != "" {
		c.HeavyTemplate = v
	}
	if v := getenv("E2B_NETWORK_DENY_OUT"); v != "" {
		c.DenyOut = v
	}
	if v := getenv("E2B_NETWORK_ALLOW_OUT"); v != "" {
		c.AllowOut = v
	}
	if v := getenv("E2B_DNS"); v != "" {
		c.DNS = v
	}
	if v := getenv("E2B_USER"); v != "" {
		c.User = v
	}
	if v := getenv("MOCHY_SANDBOX_HELPER_DIR"); v != "" {
		c.HelperDir = v
	}
	if v := getenv("MOCHY_SANDBOX_BLOCKED_CIDRS"); v != "" {
		extraBlocked = v
	}
	if strings.TrimSpace(extraBlocked) != "" {
		base := strings.TrimSpace(c.DenyOut)
		if base == "" {
			base = e2b.DefaultDenyOut
		}
		c.DenyOut = base + "," + strings.TrimSpace(extraBlocked)
	}

	if v := getenv("E2B_RESIZABLE"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return e2b.Config{}, nil, false, fmt.Errorf("E2B_RESIZABLE: %w", err)
		}
		c.Resizable = b
	}
	if v := getenv("E2B_TIMEOUT"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return e2b.Config{}, nil, false, fmt.Errorf("E2B_TIMEOUT: %w", err)
		}
		c.TimeoutSeconds = n
	}
	if v := getenv("E2B_PAUSED_RETENTION_SECONDS"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return e2b.Config{}, nil, false, fmt.Errorf("E2B_PAUSED_RETENTION_SECONDS: %w", err)
		}
		c.PausedRetentionSeconds = n
	}
	if v := getenv("E2B_ALLOW_PUBLIC_TRAFFIC"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return e2b.Config{}, nil, false, fmt.Errorf("E2B_ALLOW_PUBLIC_TRAFFIC: %w", err)
		}
		c.AllowPublicTraffic = b
	}
	if v := getenv("E2B_LEGACY_API"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return e2b.Config{}, nil, false, fmt.Errorf("E2B_LEGACY_API: %w", err)
		}
		c.LegacyAPI = b
	}
	if v := getenv("MOCHY_SANDBOX_MAX_OUTPUT_BYTES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return e2b.Config{}, nil, false, fmt.Errorf("MOCHY_SANDBOX_MAX_OUTPUT_BYTES: %w", err)
		}
		c.MaxOutputBytes = n
	}
	if v := getenv("MOCHY_SANDBOX_TASK_TIMEOUT"); v != "" {
		d, err := parseDurationOrSeconds(v)
		if err != nil {
			return e2b.Config{}, nil, false, fmt.Errorf("MOCHY_SANDBOX_TASK_TIMEOUT: %w", err)
		}
		c.TaskTimeout = d
	}
	if v := getenv("MOCHY_SANDBOX_ALLOW_ELEVATED"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return e2b.Config{}, nil, false, fmt.Errorf("MOCHY_SANDBOX_ALLOW_ELEVATED: %w", err)
		}
		allowElevated = b
	}
	if v := getenv("MOCHY_SANDBOX_REQUIRE_FIREWALL"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return e2b.Config{}, nil, false, fmt.Errorf("MOCHY_SANDBOX_REQUIRE_FIREWALL: %w", err)
		}
		requireFirewall = &b
	}

	c.Provider = string(domain.SandboxE2B)
	return c, requireFirewall, allowElevated, nil
}

// e2bSandbox builds the E2B microVM provider. Like dockerSandbox, an
// unreachable control plane at boot is logged and non-sandbox chat keeps
// serving until E2B answers.
func e2bSandbox(c e2b.Config, log *slog.Logger) func(domain.DeploymentPlan) (execenv.Driver, error) {
	return func(plan domain.DeploymentPlan) (execenv.Driver, error) {
		p, err := e2b.New(c, log)
		if err != nil {
			return execenv.Driver{}, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := p.Ping(ctx); err != nil {
			log.Warn("server: the E2B control plane does not answer; sandbox operations fail until it does", "err", err)
			return p.Driver(), nil
		}
		ds, err := p.DaemonStatus(ctx)
		if err != nil {
			log.Warn("server: E2B isolation check failed", "err", err)
			return p.Driver(), nil
		}
		if ds.IsolationVerified {
			log.Info("server: E2B sandbox isolation verified", "daemon_id", ds.ID, "runtime", ds.ActiveRuntime, "strong_isolation", ds.StrongIsolation)
		} else {
			log.Error("server: E2B sandbox isolation not verified; isolated sandboxes fail closed until network policy is configured",
				"form", plan.Form, "daemon_id", ds.ID, "detail", ds.IsolationError)
		}
		return p.Driver(), nil
	}
}

type sandboxBootVerifier interface {
	Ping(ctx context.Context) error
	EnsureBridge(ctx context.Context) (string, error)
	VerifyIsolation(ctx context.Context) (docker.IsolationReport, error)
}

// verifySandboxStartup pings Docker, ensures the managed bridge, and runs
// VerifyIsolation when networking is enabled and plan.SandboxPolicy requires
// firewall enforcement. Non-sandbox chat remains available if Docker is
// unreachable.
func verifySandboxStartup(ctx context.Context, p sandboxBootVerifier, netMode string, plan domain.DeploymentPlan, log *slog.Logger) {
	if err := p.Ping(ctx); err != nil {
		log.Warn("server: the Docker daemon does not answer; sandbox operations fail until it does", "err", err)
		return
	}
	if strings.EqualFold(strings.TrimSpace(netMode), "none") {
		return
	}
	if _, err := p.EnsureBridge(ctx); err != nil {
		log.Error("server: failed to ensure managed sandbox bridge; isolated sandboxes remain closed until fixed", "err", err)
		return
	}
	if !plan.SandboxPolicy.RequireFirewall {
		return
	}
	if rep, err := p.VerifyIsolation(ctx); err != nil {
		log.Error("server: sandbox firewall/isolation verification failed; isolated sandboxes fail closed until scripts/sandbox/setup-firewall.sh is applied",
			"form", plan.Form, "runtime", rep.ActiveRuntime, "err", err)
	} else {
		log.Info("server: sandbox isolation verified", "daemon_id", rep.DaemonID, "runtime", rep.ActiveRuntime, "strong_isolation", rep.StrongIsolation)
	}
}

// dockerSandbox builds the Docker provider using the resolved DeploymentPlan
// policy. A daemon that does not answer now is logged and the server starts:
// every operation on a world is unavailable until it answers, so non-sandbox
// chat stays available.
func dockerSandbox(c docker.Config, log *slog.Logger) func(domain.DeploymentPlan) (execenv.Driver, error) {
	return func(plan domain.DeploymentPlan) (execenv.Driver, error) {
		resolved := resolveDockerNetworkMode(c)
		reqFW := plan.SandboxPolicy.RequireFirewall
		if err := validateSandboxNetworkMode(resolved.NetworkMode, resolved.BridgeName, &reqFW); err != nil {
			return execenv.Driver{}, fmt.Errorf("%w: %v", domain.ErrInvalidConfig, err)
		}
		p, err := docker.New(resolved, log)
		if err != nil {
			return execenv.Driver{}, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		verifySandboxStartup(ctx, p, resolved.NetworkMode, plan, log)
		return p.Driver(), nil
	}
}
