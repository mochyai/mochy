package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/sandbox/docker"
	"github.com/mochyai/mochy/internal/environment/sandbox/docker/dockertest"
	"github.com/mochyai/mochy/internal/environment/sandbox/e2b"
	"github.com/mochyai/mochy/internal/host/domain"
)

// The sandbox is the flag's, MOCHY_SANDBOX's, or the old runner.enabled
// (RUNNER_ENABLED=true); its settings are the old runner block's and
// RUNNER_DEFAULT_IMAGE, RUNNER_WORK_DIR; a bad value is refused.
func TestSandboxConfig(t *testing.T) {
	file := writeFile(t, `runner:
  enabled: true
  label_prefix: acme
  default_image: img:1
  memory_limit: 1073741824
  nano_cpus: 2000000000
  task_timeout: 90
  network_mode: none
  work_dir: /work
`)
	for _, tc := range []struct {
		name string
		args []string
		env  map[string]string
		want domain.SandboxProviderID
		cfg  docker.Config
		err  error
	}{
		{name: "none configured", args: []string{"--state-dir", "/s"}},
		{name: "the old runner block", args: []string{"--state-dir", "/s", "-conf", file}, want: domain.SandboxDocker,
			cfg: docker.Config{Provider: "docker", LabelPrefix: "acme", Image: "img:1", MemoryBytes: 1 << 30, NanoCPUs: 2_000_000_000,
				TaskTimeout: 90 * time.Second, NetworkMode: "none", WorkDir: "/work"}},
		{name: "the old env overrides", args: []string{"--state-dir", "/s", "-conf", file},
			env: map[string]string{"RUNNER_DEFAULT_IMAGE": "img:2", "RUNNER_WORK_DIR": "/w2"}, want: domain.SandboxDocker,
			cfg: docker.Config{Provider: "docker", LabelPrefix: "acme", Image: "img:2", MemoryBytes: 1 << 30, NanoCPUs: 2_000_000_000,
				TaskTimeout: 90 * time.Second, NetworkMode: "none", WorkDir: "/w2"}},
		{name: "RUNNER_ENABLED", args: []string{"--state-dir", "/s", "-conf", writeFile(t, "runner: {}\n")},
			env: map[string]string{"RUNNER_ENABLED": "true"}, want: domain.SandboxDocker,
			cfg: docker.Config{Provider: "docker", LabelPrefix: "devops"}},
		{name: "the flag", args: []string{"--state-dir", "/s", "--sandbox", "docker"}, want: domain.SandboxDocker,
			cfg: docker.Config{Provider: "docker"}},
		{name: "none overrides the file", args: []string{"--state-dir", "/s", "-conf", file, "--sandbox", "none"}},
		{name: "MOCHY_SANDBOX", args: []string{"--state-dir", "/s"}, env: map[string]string{"MOCHY_SANDBOX": "docker"},
			want: domain.SandboxDocker, cfg: docker.Config{Provider: "docker"}},
		{name: "unknown", args: []string{"--state-dir", "/s", "--sandbox", "vm"}, err: domain.ErrInvalidConfig},
		{name: "relative work dir", args: []string{"--state-dir", "/s", "--sandbox", "docker"},
			env: map[string]string{"RUNNER_WORK_DIR": "work"}, err: domain.ErrInvalidConfig},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := parseConfig(tc.args, func(k string) string { return tc.env[k] }, io.Discard)
			if !errors.Is(err, tc.err) || (err == nil) != (tc.err == nil) {
				t.Fatalf("err = %v, want %v", err, tc.err)
			}
			if err == nil && (c.Raw.Sandbox != tc.want || c.Sandbox != tc.cfg) {
				t.Fatalf("sandbox %q %+v, want %q %+v", c.Raw.Sandbox, c.Sandbox, tc.want, tc.cfg)
			}
		})
	}
}

// TestSmokeDockerSandbox: --sandbox=docker assembles the single form with
// the Docker sandbox; the old environment list answers from the daemon.
func TestSmokeDockerSandbox(t *testing.T) {
	t.Parallel()
	dockertest.New(t)
	dir := t.TempDir()
	smoke(t, "sqlite:"+filepath.Join(dir, "db"), dir, smokeRun{
		args:   []string{"--sandbox", "docker"},
		env:    []string{"RUNNER_DEFAULT_IMAGE=" + docker.Defaults.Image},
		logged: []string{"sandbox=docker"},
		step: func(t *testing.T, base, token string) {
			var envs []map[string]any
			call(t, http.MethodGet, base+"/api/environments", token, "", nil, &envs)
			if len(envs) != 0 {
				t.Fatalf("a fresh owner lists %v", envs)
			}
		},
	})
}

// TestSmokeTerminalBaseURLOrigin: behind a proxy that does not keep Host,
// the terminal handshake comes from the base address's origin; the server
// lets it past the origin check (here to the unknown container's 404),
// and refuses any other origin.
func TestSmokeTerminalBaseURLOrigin(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	smoke(t, "sqlite:"+filepath.Join(dir, "db"), dir, smokeRun{
		env: []string{"SERVER_BASE_URL=https://mochy.example.com/"},
		step: func(t *testing.T, base, token string) {
			for origin, want := range map[string]int{
				"https://mochy.example.com": http.StatusNotFound,
				"https://other.example.com": http.StatusForbidden,
			} {
				req, err := http.NewRequest(http.MethodGet, base+"/api/environments/nope/terminal?cols=80&rows=24", nil)
				if err != nil {
					t.Fatal(err)
				}
				for k, v := range map[string]string{"Authorization": "Bearer " + token, "Origin": origin, "Connection": "Upgrade",
					"Upgrade": "websocket", "Sec-WebSocket-Version": "13", "Sec-WebSocket-Key": "dGhlIHNhbXBsZSBub25jZQ==",
					"Sec-WebSocket-Protocol": "terminal.v1"} {
					req.Header.Set(k, v)
				}
				resp, err := testClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				b, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				if resp.StatusCode != want {
					t.Errorf("handshake from %s = %d %s, want %d", origin, resp.StatusCode, b, want)
				}
			}
		},
	})
}

func TestSandboxConfigExpandedAndNetworkValidation(t *testing.T) {
	file := writeFile(t, `server:
  preview_domain: previews.example.net
runner:
  enabled: true
  default_image: debian:bookworm-slim
  memory_limit: 2147483648
  nano_cpus: 2000000000
  shm_size: 268435456
  pids_limit: 1024
  pull_policy: if-not-present
  max_output_bytes: 8388608
  runtime: runsc
  allow_elevated: true
  elevated_caps: [SYS_PTRACE]
  heavy_memory_limit: 4294967296
  heavy_nano_cpus: 4000000000
  heavy_shm_size: 1073741824
  heavy_pids_limit: 4096
  max_memory_limit: 8589934592
  max_nano_cpus: 8000000000
  max_shm_size: 2147483648
  max_pids_limit: 8192
  bridge_name: mochy-sandbox
  bridge_iface: br-mochy-sb
  bridge_subnet: 10.200.0.0/16
  dns: [1.1.1.1, 8.8.8.8]
  blocked_cidrs: [198.51.100.0/24]
  canary_addr: 10.200.0.1:80
  helper_dir: /opt/mochy/libexec
  idle_sleep_after: 40m
  isolated_idle_sleep_after: 10m
  isolated_reclaim_after: 72h
`)
	c, err := parseConfig([]string{"--state-dir", "/s", "-conf", file}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	if c.Raw.PreviewDomain != "previews.example.net" ||
		c.Raw.SandboxIdleSleep != 40*time.Minute ||
		c.Raw.SandboxIsolatedSleep != 10*time.Minute ||
		c.Raw.SandboxReclaimAfter != 72*time.Hour ||
		!c.Raw.SandboxAllowElevated {
		t.Fatalf("raw sandbox/preview fields = %+v", c.Raw)
	}
	if c.Sandbox.Runtime != "runsc" || c.Sandbox.ShmSize != 256<<20 || c.Sandbox.PidsLimit != 1024 ||
		c.Sandbox.ElevatedCaps != "SYS_PTRACE" || c.Sandbox.DNS != "1.1.1.1,8.8.8.8" ||
		c.Sandbox.BlockedCIDRs != "198.51.100.0/24" || c.Sandbox.HelperDir != "/opt/mochy/libexec" ||
		c.Sandbox.HeavyProfile.MemoryBytes != 4<<30 || c.Sandbox.MaxResources.PidsLimit != 8192 {
		t.Fatalf("parsed Sandbox config = %+v", c.Sandbox)
	}

	// Empty NetworkMode defaults to managed bridge mochy-sandbox when building provider.
	resolved := resolveDockerNetworkMode(docker.Config{Provider: "docker"})
	if resolved.NetworkMode != docker.DefaultBridgeName {
		t.Fatalf("default NetworkMode = %q, want %q", resolved.NetworkMode, docker.DefaultBridgeName)
	}

	// Explicit "bridge", "default", "host", "container:*", and unverified
	// custom networks (under default require_firewall=true) are rejected.
	for _, bad := range []struct {
		mode string
		want string
	}{
		{"bridge", docker.DefaultBridgeName},
		{"default", docker.DefaultBridgeName},
		{"host", "refused"},
		{"container:abc", "refused"},
		{"custom-net", "not verified"},
	} {
		_, err := parseConfig([]string{"--state-dir", "/s", "--sandbox", "docker"}, func(k string) string {
			if k == "MOCHY_SANDBOX_NETWORK_MODE" {
				return bad.mode
			}
			return ""
		}, io.Discard)
		if !errors.Is(err, domain.ErrInvalidConfig) || !strings.Contains(err.Error(), bad.want) {
			t.Fatalf("network_mode=%q err = %v, want ErrInvalidConfig mentioning %q", bad.mode, err, bad.want)
		}
	}

	// Configured bridge name is allowed with require_firewall=true.
	if _, err := parseConfig([]string{"--state-dir", "/s", "--sandbox", "docker"}, func(k string) string {
		switch k {
		case "MOCHY_SANDBOX_BRIDGE_NAME":
			return "my-sandbox-br"
		case "MOCHY_SANDBOX_NETWORK_MODE":
			return "my-sandbox-br"
		default:
			return ""
		}
	}, io.Discard); err != nil {
		t.Fatalf("matching bridge_name unexpectedly rejected: %v", err)
	}

	// Custom network is allowed only when require_firewall is explicitly false,
	// while FormCloud still refuses it at provider construction time.
	customCfg, err := parseConfig([]string{"--state-dir", "/s", "--sandbox", "docker"}, func(k string) string {
		switch k {
		case "MOCHY_SANDBOX_NETWORK_MODE":
			return "custom-net"
		case "MOCHY_SANDBOX_REQUIRE_FIREWALL":
			return "false"
		default:
			return ""
		}
	}, io.Discard)
	if err != nil {
		t.Fatalf("custom-net with require_firewall=false: %v", err)
	}
	if _, err := dockerSandbox(customCfg.Sandbox, slog.New(slog.DiscardHandler))(domain.DeploymentPlan{
		Form:          domain.FormCloud,
		SandboxPolicy: domain.SandboxPolicy{RequireFirewall: true},
	}); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("FormCloud custom-net err = %v, want ErrInvalidConfig", err)
	}

	// MOCHY_SANDBOX_* env overrides take precedence over YAML and RUNNER_* aliases.
	env := map[string]string{
		"MOCHY_SANDBOX_IMAGE":            "custom:latest",
		"RUNNER_DEFAULT_IMAGE":           "legacy:ignored",
		"MOCHY_SANDBOX_REQUIRE_FIREWALL": "false",
		"MOCHY_PREVIEW_DOMAIN":           "env-preview.example.org",
		"MOCHY_PREVIEW_LISTEN":           "0.0.0.0:52539",
		"MOCHY_SITE_URL":                 "https://mochy.example.org",
	}
	c2, err := parseConfig([]string{"--state-dir", "/s", "-conf", file}, func(k string) string { return env[k] }, io.Discard)
	if err != nil {
		t.Fatalf("parseConfig with env: %v", err)
	}
	if c2.Sandbox.Image != "custom:latest" || c2.Raw.PreviewDomain != "env-preview.example.org" ||
		c2.Raw.PreviewListen != "0.0.0.0:52539" || c2.Raw.SiteURL != "https://mochy.example.org" ||
		c2.Raw.SandboxRequireFirewall == nil || *c2.Raw.SandboxRequireFirewall {
		t.Fatalf("env overrides = %+v / %+v", c2.Sandbox, c2.Raw)
	}
}

type fakeBootVerifier struct {
	pingErr   error
	bridgeErr error
	isoErr    error
	pinged    int
	bridged   int
	verified  int
}

func (f *fakeBootVerifier) Ping(context.Context) error {
	f.pinged++
	return f.pingErr
}

func (f *fakeBootVerifier) EnsureBridge(context.Context) (string, error) {
	f.bridged++
	return "br-id", f.bridgeErr
}

func (f *fakeBootVerifier) VerifyIsolation(context.Context) (docker.IsolationReport, error) {
	f.verified++
	return docker.IsolationReport{DaemonID: "d1", ActiveRuntime: "runsc", Verified: f.isoErr == nil}, f.isoErr
}

func TestVerifySandboxStartup(t *testing.T) {
	log := slog.New(slog.DiscardHandler)

	// Daemon down: skips bridge and isolation, keeping non-sandbox chat available.
	vDown := &fakeBootVerifier{pingErr: errors.New("down")}
	cloudPlan := domain.DeploymentPlan{Form: domain.FormCloud, SandboxPolicy: domain.SandboxPolicy{RequireFirewall: true}}
	verifySandboxStartup(t.Context(), vDown, docker.DefaultBridgeName, cloudPlan, log)
	if vDown.pinged != 1 || vDown.bridged != 0 || vDown.verified != 0 {
		t.Fatalf("down calls = %+v", vDown)
	}

	// Offline mode ("none"): pings, skips bridge and isolation probe.
	vNone := &fakeBootVerifier{}
	verifySandboxStartup(t.Context(), vNone, "none", domain.DeploymentPlan{Form: domain.FormSingle, SandboxPolicy: domain.SandboxPolicy{RequireFirewall: true}}, log)
	if vNone.pinged != 1 || vNone.bridged != 0 || vNone.verified != 0 {
		t.Fatalf("none calls = %+v", vNone)
	}

	// Cloud policy (RequireFirewall=true): runs EnsureBridge + VerifyIsolation.
	vCloud := &fakeBootVerifier{}
	verifySandboxStartup(t.Context(), vCloud, docker.DefaultBridgeName, cloudPlan, log)
	if vCloud.pinged != 1 || vCloud.bridged != 1 || vCloud.verified != 1 {
		t.Fatalf("cloud calls = %+v", vCloud)
	}
}

func TestE2BSandboxConfigAndBoot(t *testing.T) {
	file := writeFile(t, `e2b:
  enabled: true
  label_prefix: acme
  api_key: e2b_yaml_secret
  domain: e2b.internal
  template: dev-base
  heavy_template: dev-heavy
  resizable: true
  timeout: 900
  paused_retention_seconds: 86400
  network_allow_out: [1.1.1.1/32]
  dns: [1.1.1.1, 8.8.8.8]
  user: dev
  helper_dir: /opt/mochy/libexec
  task_timeout: 45
  max_output_bytes: 4194304
`)
	c, err := parseConfig([]string{"--state-dir", "/s", "-conf", file}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatalf("parseConfig e2b yaml: %v", err)
	}
	if c.Raw.Sandbox != domain.SandboxE2B ||
		c.E2B.Provider != "e2b" ||
		c.E2B.LabelPrefix != "acme" ||
		c.E2B.APIKey.Reveal() != "e2b_yaml_secret" ||
		c.E2B.Domain != "e2b.internal" ||
		c.E2B.Template != "dev-base" ||
		c.E2B.HeavyTemplate != "dev-heavy" ||
		!c.E2B.Resizable ||
		c.E2B.TimeoutSeconds != 900 ||
		c.E2B.PausedRetentionSeconds != 86400 ||
		c.E2B.AllowOut != "1.1.1.1/32" ||
		c.E2B.DNS != "1.1.1.1,8.8.8.8" ||
		c.E2B.User != "dev" ||
		c.E2B.HelperDir != "/opt/mochy/libexec" ||
		c.E2B.TaskTimeout != 45*time.Second ||
		c.E2B.MaxOutputBytes != 4<<20 {
		t.Fatalf("parsed E2B config = %+v", c.E2B)
	}
	// Secret must never leak via %v / %+v formatting.
	if strings.Contains(fmt.Sprintf("%+v", c.E2B), "e2b_yaml_secret") {
		t.Fatal("E2B API key leaked in formatted Config")
	}

	// Env vars override YAML, and MOCHY_SANDBOX_BLOCKED_CIDRS merges onto DefaultDenyOut.
	env := map[string]string{
		"E2B_API_KEY":                 "e2b_env_secret",
		"E2B_TEMPLATE":                "env-tmpl",
		"MOCHY_SANDBOX_BLOCKED_CIDRS": "198.51.100.0/24",
	}
	c2, err := parseConfig([]string{"--state-dir", "/s", "-conf", file}, func(k string) string { return env[k] }, io.Discard)
	if err != nil {
		t.Fatalf("parseConfig e2b env: %v", err)
	}
	if c2.E2B.APIKey.Reveal() != "e2b_env_secret" || c2.E2B.Template != "env-tmpl" ||
		!strings.HasPrefix(c2.E2B.DenyOut, e2b.DefaultDenyOut+",") ||
		!strings.HasSuffix(c2.E2B.DenyOut, ",198.51.100.0/24") {
		t.Fatalf("env overrides = %+v", c2.E2B)
	}

	// Missing API key is refused.
	if _, err := parseConfig([]string{"--state-dir", "/s", "--sandbox", "e2b"}, func(string) string { return "" }, io.Discard); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("missing E2B_API_KEY err = %v, want ErrInvalidConfig", err)
	}

	// Both runner.enabled and e2b.enabled without --sandbox is refused as ambiguous.
	both := writeFile(t, "runner:\n  enabled: true\ne2b:\n  enabled: true\n  api_key: k\n")
	if _, err := parseConfig([]string{"--state-dir", "/s", "-conf", both}, func(string) string { return "" }, io.Discard); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("both enabled err = %v, want ErrInvalidConfig", err)
	}

	// e2bSandbox constructs the provider and verifies isolation via DaemonStatus.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("[]"))
	}))
	defer srv.Close()
	c2.E2B.APIURL = srv.URL
	c2.E2B.SandboxURL = srv.URL
	drv, err := e2bSandbox(c2.E2B, slog.New(slog.DiscardHandler))(domain.DeploymentPlan{Form: domain.FormCloud})
	if err != nil {
		t.Fatalf("e2bSandbox: %v", err)
	}
	if drv.DaemonInfo == nil {
		t.Fatal("e2b driver missing DaemonInfo")
	}
	ds, err := drv.DaemonInfo.DaemonStatus(t.Context())
	if err != nil || !ds.IsolationVerified || !ds.StrongIsolation || ds.ActiveRuntime != "firecracker" {
		t.Fatalf("DaemonStatus = %+v, %v", ds, err)
	}
}
