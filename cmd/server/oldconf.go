package main

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/httpkit"
)

// The old file's blocks that the settings table does not read whole. Each
// keeps the old loader's env overrides, defaults and validation
// (internal/conf/conf.go Load, validateMachinesConfig,
// validateClientExecutorConfig), so a file the old server refused is
// refused and one it accepted is accepted. Until the context that owns a
// part exists, its rules live here with their reader; they move to the
// owner with it.

// serverSection is the old server block.
type serverSection struct {
	// BaseURL is the backend's public address; the remote-execution checks
	// read it. Unset is http://localhost:52538.
	BaseURL        string        `yaml:"base_url"`
	PreviewDomain  string        `yaml:"preview_domain"`
	PreviewListen  string        `yaml:"preview_listen"`
	TrustedProxies []string      `yaml:"trusted_proxies"`
	LogLevel       string        `yaml:"log_level"`
	LogFormat      string        `yaml:"log_format"`
	Log            logSection    `yaml:"log"`
	ShutdownBudget time.Duration `yaml:"shutdown_budget"`
}

type logSection struct {
	File       string `yaml:"file"`
	MaxSize    int    `yaml:"max_size"`
	MaxBackups int    `yaml:"max_backups"`
	MaxAge     int    `yaml:"max_age"`
}

// databaseSection is the old database block; the pool settings are in
// seconds and reach store/pg as DSN keys (poolDSN).
type databaseSection struct {
	DSN          string `yaml:"dsn"`
	MaxOpenConns int    `yaml:"max_open_conns"`
	MaxIdleConns int    `yaml:"max_idle_conns"`
	MaxLifetime  int    `yaml:"max_lifetime"`
	MaxIdleTime  int    `yaml:"max_idle_time"`
}

// The blocks below hold only the fields a check or the disabled report
// reads; the others decode into nothing until their part is linked.

// storageSection is the old storage block. presign_expiry and
// model_edge_time_bucket are in seconds.
type storageSection struct {
	BlobURL             string `yaml:"blob_url"`
	PresignEndpoint     string `yaml:"presign_endpoint"`
	PresignPublicOrigin string `yaml:"presign_public_origin"`
	MaxFileSize         int64  `yaml:"max_file_size"`
	PresignExpiry       int    `yaml:"presign_expiry"`
	ModelEdgeMode       string `yaml:"model_edge_mode"`
	ModelEdgeOrigin     string `yaml:"model_edge_origin"`
	ModelEdgeKeyID      string `yaml:"model_edge_key_id"`
	ModelEdgeTimeBucket int    `yaml:"model_edge_time_bucket"`
}

// runnerSection is the Docker sandbox block (legacy runner.* keys plus
// expanded resource, security, bridge, and lifecycle settings); task_timeout
// is seconds, memory/shm limits are bytes.
type runnerSection struct {
	Enabled                bool     `yaml:"enabled"`
	LabelPrefix            string   `yaml:"label_prefix"`
	DefaultImage           string   `yaml:"default_image"`
	MemoryLimit            int64    `yaml:"memory_limit"`
	NanoCPUs               int64    `yaml:"nano_cpus"`
	ShmSize                int64    `yaml:"shm_size"`
	PidsLimit              int64    `yaml:"pids_limit"`
	DisableInit            bool     `yaml:"disable_init"`
	PullPolicy             string   `yaml:"pull_policy"`
	MaxOutputBytes         int      `yaml:"max_output_bytes"`
	TaskTimeout            int      `yaml:"task_timeout"`
	NetworkMode            string   `yaml:"network_mode"`
	WorkDir                string   `yaml:"work_dir"`
	Runtime                string   `yaml:"runtime"`
	AllowElevated          bool     `yaml:"allow_elevated"`
	ElevatedCaps           []string `yaml:"elevated_caps"`
	HeavyMemoryLimit       int64    `yaml:"heavy_memory_limit"`
	HeavyNanoCPUs          int64    `yaml:"heavy_nano_cpus"`
	HeavyShmSize           int64    `yaml:"heavy_shm_size"`
	HeavyPidsLimit         int64    `yaml:"heavy_pids_limit"`
	MaxMemoryLimit         int64    `yaml:"max_memory_limit"`
	MaxNanoCPUs            int64    `yaml:"max_nano_cpus"`
	MaxShmSize             int64    `yaml:"max_shm_size"`
	MaxPidsLimit           int64    `yaml:"max_pids_limit"`
	BridgeName             string   `yaml:"bridge_name"`
	BridgeIface            string   `yaml:"bridge_iface"`
	BridgeSubnet           string   `yaml:"bridge_subnet"`
	DNS                    []string `yaml:"dns"`
	BlockedCIDRs           []string `yaml:"blocked_cidrs"`
	CanaryAddr             string   `yaml:"canary_addr"`
	HelperDir              string   `yaml:"helper_dir"`
	RequireFirewall        *bool    `yaml:"require_firewall"`
	IdleSleepAfter         string   `yaml:"idle_sleep_after"`
	IsolatedIdleSleepAfter string   `yaml:"isolated_idle_sleep_after"`
	IsolatedReclaimAfter   string   `yaml:"isolated_reclaim_after"`
}

// e2bSection is the E2B cloud microVM sandbox block; timeout and task_timeout
// are seconds.
type e2bSection struct {
	Enabled                bool     `yaml:"enabled"`
	LabelPrefix            string   `yaml:"label_prefix"`
	APIKey                 string   `yaml:"api_key"`
	Domain                 string   `yaml:"domain"`
	APIURL                 string   `yaml:"api_url"`
	SandboxURL             string   `yaml:"sandbox_url"`
	Template               string   `yaml:"template"`
	HeavyTemplate          string   `yaml:"heavy_template"`
	Resizable              bool     `yaml:"resizable"`
	Timeout                int      `yaml:"timeout"`
	PausedRetentionSeconds int64    `yaml:"paused_retention_seconds"`
	NetworkDenyOut         []string `yaml:"network_deny_out"`
	NetworkAllowOut        []string `yaml:"network_allow_out"`
	DNS                    []string `yaml:"dns"`
	AllowPublicTraffic     bool     `yaml:"allow_public_traffic"`
	User                   string   `yaml:"user"`
	HelperDir              string   `yaml:"helper_dir"`
	TaskTimeout            int      `yaml:"task_timeout"`
	MaxOutputBytes         int      `yaml:"max_output_bytes"`
	LegacyAPI              bool     `yaml:"legacy_api"`
}

// webSection is the old web block, with the fetch_* keys new in this
// server.
type webSection struct {
	Provider      string `yaml:"provider"`
	APIKey        string `yaml:"api_key"`
	BaseURL       string `yaml:"base_url"`
	FetchProvider string `yaml:"fetch_provider"`
	FetchAPIKey   string `yaml:"fetch_api_key"`
	FetchBaseURL  string `yaml:"fetch_base_url"`
}

type clientExecutorSection struct {
	Enabled                      bool     `yaml:"enabled"`
	AllowUnauthenticatedLoopback bool     `yaml:"allow_unauthenticated_loopback"`
	AllowedOrigins               []string `yaml:"allowed_origins"`
	ConnectsPerMinute            int      `yaml:"connects_per_minute"`
	LeasesPerMinute              int      `yaml:"leases_per_minute"`
	RequestsPerMinute            int      `yaml:"requests_per_minute"`
	TransferBytesPerMinute       int64    `yaml:"transfer_bytes_per_minute"`
}

type importSection struct {
	RequestsPerMinute int `yaml:"requests_per_minute"`
}

type machinesSection struct {
	Enabled                      bool     `yaml:"enabled"`
	AllowUnauthenticatedLoopback bool     `yaml:"allow_unauthenticated_loopback"`
	MaxMachinesPerUser           int      `yaml:"max_machines_per_user"`
	MaxMessageBytes              int64    `yaml:"max_message_bytes"`
	MaxConcurrency               int      `yaml:"max_concurrency"`
	PingIntervalSeconds          int      `yaml:"ping_interval_seconds"`
	PendingGraceSeconds          *int     `yaml:"pending_grace_seconds"`
	TrustedProxies               []string `yaml:"trusted_proxies"`
	PairingStartsPerIPMinute     int64    `yaml:"pairing_starts_per_ip_minute"`
	PairingStartsPerMinute       int64    `yaml:"pairing_starts_per_minute"`
	PairingLookupsPerUserMinute  int64    `yaml:"pairing_lookups_per_user_minute"`
	DownloadURL                  string   `yaml:"download_url"`
}

type executionsSection struct {
	BackgroundPerTree int `yaml:"background_per_tree"`
	BackgroundTotal   int `yaml:"background_total"`
	SubagentsPerRoot  int `yaml:"subagents_per_root"`
}

// The machine protocol's bounds: the smallest message limit a client
// accepts and the read deadline pings must beat.
const (
	minMachineMessageBytes = 1 << 20
	machineReadTimeout     = 45 * time.Second
)

var validLabelPrefix = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

// applyOldSections applies the old loader's env overrides and defaults to
// the fields it validates or reports, then validates them. Every error wraps
// domain.ErrInvalidConfig.
func applyOldSections(f *deployFile, baseURL string, builtinAuth bool, getenv func(string) string) error {
	f.Server.BaseURL = baseURL
	applyAuth(&f.Auth, getenv)
	for k, dst := range map[string]*bool{
		"RUNNER_ENABLED": &f.Runner.Enabled, "MACHINES_ENABLED": &f.Machines.Enabled,
		"MACHINES_ALLOW_UNAUTHENTICATED_LOOPBACK":        &f.Machines.AllowUnauthenticatedLoopback,
		"CLIENT_EXECUTOR_ENABLED":                        &f.ClientExecutor.Enabled,
		"CLIENT_EXECUTOR_ALLOW_UNAUTHENTICATED_LOOPBACK": &f.ClientExecutor.AllowUnauthenticatedLoopback,
	} {
		if getenv(k) == "true" {
			*dst = true
		}
	}
	if v := getenv("CLIENT_EXECUTOR_ALLOWED_ORIGINS"); v != "" {
		f.ClientExecutor.AllowedOrigins = trimAll(strings.Split(v, ","))
	}
	if v := getenv("MACHINES_TRUSTED_PROXIES"); v != "" {
		f.Machines.TrustedProxies = strings.Split(v, ",")
	}
	if f.Runner.LabelPrefix == "" {
		f.Runner.LabelPrefix = "devops"
	}
	oldDefaults(f)
	errs := []error{}
	if !validLabelPrefix.MatchString(f.Runner.LabelPrefix) {
		errs = append(errs, fmt.Errorf("runner.label_prefix contains invalid characters: %q (allowed: letters, digits, '.', '-', '_')", f.Runner.LabelPrefix))
	}
	errs = append(errs, validateMachinesConfig(f, f.Auth.Enabled || builtinAuth), validateClientExecutorConfig(f))
	if e := f.Executions; e.BackgroundPerTree < 0 || e.BackgroundTotal < 0 || e.SubagentsPerRoot < 0 {
		errs = append(errs, fmt.Errorf("executions limits cannot be negative"))
	}
	for _, err := range errs {
		if err != nil {
			return fmt.Errorf("%w: %w", domain.ErrInvalidConfig, err)
		}
	}
	return nil
}

// importsPerMinute is the file's conversation_import.requests_per_minute,
// which validateClientExecutorConfig refused when negative; zero, or no
// file, takes conversation's default.
func importsPerMinute(f *deployFile) int {
	if f == nil {
		return 0
	}
	return f.ConversationImport.RequestsPerMinute
}

// trustedProxiesOf combines server.trusted_proxies (overridden by
// MOCHY_TRUSTED_PROXIES) with machines.trusted_proxies when user machines are
// enabled.
func trustedProxiesOf(f *deployFile, getenv func(string) string) (httpkit.TrustedProxies, error) {
	var serverRaw []string
	if f != nil {
		serverRaw = f.Server.TrustedProxies
	}
	if v := getenv("MOCHY_TRUSTED_PROXIES"); v != "" {
		serverRaw = strings.Split(v, ",")
	}
	out, err := httpkit.ParseTrustedProxies(serverRaw)
	if err != nil {
		return nil, fmt.Errorf("%w: server.trusted_proxies: %w", domain.ErrInvalidConfig, err)
	}
	if f == nil || !f.Machines.Enabled {
		return out, nil
	}
	machineProxies, err := httpkit.ParseTrustedProxies(f.Machines.TrustedProxies)
	if err != nil {
		return nil, fmt.Errorf("%w: machines.trusted_proxies: %w", domain.ErrInvalidConfig, err)
	}
	for _, prefix := range machineProxies {
		if !slices.Contains(out, prefix) {
			out = append(out, prefix)
		}
	}
	return out, nil
}

// oldDefaults are the old loader's defaults of the validated limits.
func oldDefaults(f *deployFile) {
	ce, m := &f.ClientExecutor, &f.Machines
	for dst, def := range map[*int]int{
		&ce.ConnectsPerMinute: 30, &ce.LeasesPerMinute: 240, &ce.RequestsPerMinute: 120,
		&m.MaxMachinesPerUser: 10, &m.MaxConcurrency: 8,
		&m.PingIntervalSeconds: 20,
	} {
		if *dst == 0 {
			*dst = def
		}
	}
	for dst, def := range map[*int64]int64{
		&ce.TransferBytesPerMinute: 1 << 30, &m.MaxMessageBytes: 32 << 20, &m.PairingStartsPerIPMinute: 10,
		&m.PairingStartsPerMinute: 300, &m.PairingLookupsPerUserMinute: 5,
	} {
		if *dst == 0 {
			*dst = def
		}
	}
}

func trimAll(ss []string) []string {
	for i := range ss {
		ss[i] = strings.TrimSpace(ss[i])
	}
	return ss
}

func validateMachinesConfig(cfg *deployFile, authEnabled bool) error {
	m := cfg.Machines
	if !m.Enabled {
		return nil
	}
	if !authEnabled && !m.AllowUnauthenticatedLoopback {
		return fmt.Errorf("machines.enabled requires auth.enabled")
	}
	if !authEnabled && !isLoopbackURL(cfg.Server.BaseURL) {
		// Behind a reverse proxy every request arrives from loopback, so the
		// dev identity would be handed to the whole internet.
		return fmt.Errorf("machines.allow_unauthenticated_loopback requires a loopback server.base_url")
	}
	if m.MaxMachinesPerUser < 0 || m.MaxConcurrency < 0 {
		return fmt.Errorf("machines limits cannot be negative")
	}
	// Clients refuse a smaller announced limit as misconfiguration.
	if m.MaxMessageBytes < minMachineMessageBytes {
		return fmt.Errorf("machines.max_message_bytes must be at least %d", minMachineMessageBytes)
	}
	if m.PairingStartsPerIPMinute < 0 || m.PairingStartsPerMinute < 0 || m.PairingLookupsPerUserMinute < 0 {
		return fmt.Errorf("machines pairing rate limits cannot be negative")
	}
	if _, err := httpkit.ParseTrustedProxies(m.TrustedProxies); err != nil {
		return fmt.Errorf("machines.trusted_proxies: %w", err)
	}
	// Pings must arrive well within the read deadline both sides keep.
	maxPing := int(machineReadTimeout / time.Second * 2 / 3)
	if m.PingIntervalSeconds < 1 || m.PingIntervalSeconds > maxPing {
		return fmt.Errorf("machines.ping_interval_seconds must be between 1 and %d", maxPing)
	}
	if g := m.PendingGraceSeconds; g != nil && (*g < 0 || *g > 3600) {
		return fmt.Errorf("machines.pending_grace_seconds must be between 0 and 3600")
	}
	return nil
}

func validateClientExecutorConfig(cfg *deployFile) error {
	if cfg.ConversationImport.RequestsPerMinute < 0 {
		return fmt.Errorf("conversation_import.requests_per_minute cannot be negative")
	}
	ce := cfg.ClientExecutor
	if !ce.Enabled {
		return nil
	}
	if ce.ConnectsPerMinute < 0 || ce.LeasesPerMinute < 0 || ce.RequestsPerMinute < 0 || ce.TransferBytesPerMinute < 0 {
		return fmt.Errorf("client executor per-user rate limits cannot be negative")
	}
	if !cfg.Auth.Enabled && !ce.AllowUnauthenticatedLoopback {
		return fmt.Errorf("client_executor.enabled requires auth.enabled")
	}
	if len(ce.AllowedOrigins) == 0 {
		return fmt.Errorf("client_executor.allowed_origins must be explicitly configured")
	}
	for _, raw := range ce.AllowedOrigins {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
			return fmt.Errorf("invalid client_executor.allowed_origins entry %q", raw)
		}
		originLoopback := isLoopbackHost(u.Hostname())
		if !originLoopback && u.Scheme != "https" {
			return fmt.Errorf("client_executor.allowed_origins requires HTTPS for non-loopback origin %q", raw)
		}
		if ce.AllowUnauthenticatedLoopback && !originLoopback {
			return fmt.Errorf("unauthenticated client executor requires loopback origin %q", raw)
		}
	}
	serverURL, err := url.Parse(cfg.Server.BaseURL)
	if err != nil || serverURL.Hostname() == "" {
		return fmt.Errorf("invalid server.base_url for client executor")
	}
	if serverURL.Scheme != "http" && serverURL.Scheme != "https" {
		return fmt.Errorf("client executor server.base_url scheme must be http or https")
	}
	isLoopback := isLoopbackHost(serverURL.Hostname())
	if !isLoopback && serverURL.Scheme != "https" {
		return fmt.Errorf("client executor requires HTTPS for non-loopback server.base_url")
	}
	if ce.AllowUnauthenticatedLoopback && !isLoopback {
		return fmt.Errorf("unauthenticated client executor requires loopback server.base_url")
	}
	if !isLoopback && !cfg.Auth.CookieSecure {
		return fmt.Errorf("client executor requires auth.cookie_secure for non-loopback server.base_url")
	}
	return nil
}

func isLoopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && isLoopbackHost(u.Hostname())
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// disabled lists the configured parts this server does not link, each reported off
// at start while the server runs on, as the old server ran without a blob
// store or a web backend (cmd/server/main.go:280-384).
// storage.blob_url is the separate disabledBlobURL, since its value may
// come from the environment.
func disabled(f *deployFile) []string {
	var out []string
	add := func(on bool, what string) {
		if on {
			out = append(out, what)
		}
	}
	e := f.Executions
	add(e.BackgroundPerTree > 0 || e.BackgroundTotal > 0 || e.SubagentsPerRoot > 0,
		"executions: limits are not configurable in this server; ignored")
	return out
}

func clientExecutorOf(f *deployFile) *wire.ClientExecutor {
	if f == nil || !f.ClientExecutor.Enabled {
		return nil
	}
	return &wire.ClientExecutor{
		AllowedOrigins:         append([]string(nil), f.ClientExecutor.AllowedOrigins...),
		ConnectsPerMinute:      f.ClientExecutor.ConnectsPerMinute,
		LeasesPerMinute:        f.ClientExecutor.LeasesPerMinute,
		RequestsPerMinute:      f.ClientExecutor.RequestsPerMinute,
		TransferBytesPerMinute: f.ClientExecutor.TransferBytesPerMinute,
	}
}

// disabledBlobURL reports a blob URL blob/s3 does not take (the old
// file:// fileblob): blobs stay in --blob-dir. The URL is not quoted, as it
// may hold credentials.
const disabledBlobURL = "storage.blob_url: only s3:// is linked; blobs stay in --blob-dir"

// poolDSN adds the file's pool settings (seconds) to a PG DSN under the
// store/pg keys the DSN does not set itself; store/pg parses both alike,
// negative values included.
func poolDSN(dsn string, d databaseSection) (string, error) {
	if e, err := domain.ParseEngine(dsn); err != nil || e != domain.EnginePG {
		return dsn, nil
	}
	u, err := url.Parse(dsn)
	if err != nil {
		// The DSN may hold a password, so the error does not quote it.
		return "", fmt.Errorf("%w: the PG dsn is not a URL", domain.ErrInvalidConfig)
	}
	q := u.Query()
	set := func(key string, v int, unit time.Duration) {
		if v == 0 || q.Has(key) {
			return
		}
		if unit == 0 {
			q.Set(key, strconv.Itoa(v))
			return
		}
		q.Set(key, (time.Duration(v) * unit).String())
	}
	set("max_conns", d.MaxOpenConns, 0)
	set("max_idle_conns", d.MaxIdleConns, 0)
	set("max_conn_lifetime", d.MaxLifetime, time.Second)
	set("max_conn_idle_time", d.MaxIdleTime, time.Second)
	u.RawQuery = q.Encode()
	return u.String(), nil
}
