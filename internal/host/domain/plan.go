package domain

import (
	"fmt"
	"maps"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/kernel"
)

// Form is the deployment form: desktop, single (one server on loopback,
// D-form-1, D-id-1) or cloud (N identical servers behind a proxy).
type Form string

const (
	FormDesktop Form = "desktop"
	FormSingle  Form = "single"
	FormCloud   Form = "cloud"
)

// Binary is the executable that boots: server or desktop.
type Binary string

const (
	BinaryServer  Binary = "server"
	BinaryDesktop Binary = "desktop"
)

// EngineKind is the storage engine, parsed from the DSN scheme only.
type EngineKind string

const (
	EngineSQLite EngineKind = "sqlite"
	EnginePG     EngineKind = "pg"
)

// BlobKind is the blob provider. localfs implies a single process, enforced
// by blob/localfs's exclusive lock on its root; s3 takes none.
type BlobKind string

const (
	BlobLocalFS BlobKind = "localfs"
	BlobS3      BlobKind = "s3"
)

// The file limits when none are configured: the old storage.max_file_size
// and storage.presign_expiry defaults (internal/conf/conf.go:361-366).
const (
	DefaultMaxFileSize   = 100 << 20
	DefaultPresignExpiry = time.Hour
)

// IdentityKind is the authentication provider; the form says which it may
// be, local unless the config picks another.
type IdentityKind string

const (
	IdentityLocal IdentityKind = "local"
	// IdentityBuiltin is the single-password login configured via MOCHY_PASSWORD.
	IdentityBuiltin IdentityKind = "builtin"
	// IdentityOIDC is the multi-user login against the deployment's IdP
	// (the old auth.enabled).
	IdentityOIDC IdentityKind = "oidc"
)

// SandboxProviderID is an execenv sandbox provider registered in the
// catalog. machine is always present and is not a sandbox. The empty
// SandboxProviderID is none: tools that need a World reach the user's
// machines only.
type SandboxProviderID string

// SandboxDocker is the Docker container sandbox (environment/sandbox/docker),
// the old runner.enabled. SandboxE2B is the E2B Firecracker microVM sandbox
// (environment/sandbox/e2b).
const (
	SandboxDocker SandboxProviderID = "docker"
	SandboxE2B    SandboxProviderID = "e2b"
)

// PreviewMode values reported in Capabilities and SandboxPolicy.
const (
	PreviewModeIsolatedProxy = "isolated_proxy"
	PreviewModeDisabled      = "disabled"
)

// PreviewOriginKind is the mutually exclusive preview origin strategy chosen
// once by Plan from form, listen address, site URLs, and preview config.
type PreviewOriginKind string

const (
	PreviewOriginDisabled      PreviewOriginKind = "disabled"
	PreviewOriginDomain        PreviewOriginKind = "domain"
	PreviewOriginDedicatedPort PreviewOriginKind = "dedicated_port"
	PreviewOriginLoopback      PreviewOriginKind = "loopback"
)

// Default sandbox lifecycle intervals.
const (
	DefaultPrimaryIdleSleep    = 30 * time.Minute
	DefaultIsolatedIdleSleep   = 15 * time.Minute
	DefaultIsolatedReclaimWait = 7 * 24 * time.Hour
)

// SandboxPolicy holds the form-derived sandbox and preview defaults resolved
// once by Plan.
type SandboxPolicy struct {
	AllowedTiers           []string
	AllowedProfiles        []string
	RequireFirewall        bool
	IdleSleepAfter         time.Duration
	IsolatedIdleSleepAfter time.Duration
	IsolatedReclaimAfter   time.Duration
	PreviewOrigin          PreviewOriginKind
	PreviewDomain          string
	PreviewListen          string
	PreviewMode            string
}

// HintTransport carries the store's wake-up Hints between processes. It
// is the engine's own unless the config names a hint bus the forms table
// allows for that engine.
type HintTransport string

const (
	HintInproc   HintTransport = "inproc"
	HintPGNotify HintTransport = "pgnotify"
	// HintRedis is Redis pub/sub (store/hintbus/redisbus).
	HintRedis HintTransport = "redis"
)

// engineHints is each engine's own transport, which its store provider
// starts itself.
var engineHints = map[EngineKind]HintTransport{EngineSQLite: HintInproc, EnginePG: HintPGNotify}

// Builtin reports whether h is an engine's own transport, which needs no
// bus provider.
func (h HintTransport) Builtin() bool {
	return slices.Contains(slices.Collect(maps.Values(engineHints)), h)
}

// StreamFlush is when a run stream's chunks are written to the store. It
// follows from the process topology and is not configured on its own: on a
// store only one process can open, every reader of a stream is in the
// writing process and reads the chunks not yet written from its LiveHub,
// so they need to be durable only by the round's cut, which writes them
// anyway; where another process can share the store, its readers see only
// what is written, so the batcher flushes every period. Only SQLite keeps
// a second process out (its state-directory lock); a localfs blob root
// locks the blobs, not the database, and two processes on one PG are a
// topology the server runs. Tool and command streams flush every period in every
// form: the model reads them back by offset while they run.
type StreamFlush string

const (
	FlushPeriodic StreamFlush = "periodic"
	FlushAtCut    StreamFlush = "cut"
)

// streamFlush is the StreamFlush of a store engine: cut only where the
// engine admits one process.
func streamFlush(e EngineKind) StreamFlush {
	if e == EngineSQLite {
		return FlushAtCut
	}
	return FlushPeriodic
}

// ListenScope is where the HTTP listener may bind.
type ListenScope string

const (
	ListenLoopback ListenScope = "loopback"
	// ListenAny admits any address: the cloud form serves through a port
	// mapping and a reverse proxy, and its identity is OIDC, not loopback.
	ListenAny ListenScope = "any"
)

// EgressPolicy follows from the form (D-egress-1).
type EgressPolicy struct{ BlockPrivateNetworks bool }

// RawConfig is the raw boot input from flags and env.
type RawConfig struct {
	Form    Form
	DSN     string
	BlobDir string // localfs root
	// BlobURL, an s3:// blob URL, picks blob/s3 instead of localfs.
	BlobURL string
	// PresignEndpoint overrides the S3 signing endpoint. PresignPublicOrigin
	// replaces the origin after signing. Either declares public reachability.
	PresignEndpoint     string
	PresignPublicOrigin string
	// MaxFileSize bounds one file; zero is DefaultMaxFileSize.
	MaxFileSize int64
	// PresignExpiry is the life of a signed download; zero is
	// DefaultPresignExpiry. A signed upload lives at most 15 minutes.
	PresignExpiry time.Duration
	// HintBusURL, a redis:// or rediss:// URL, picks the Redis hint bus
	// instead of the engine's own transport; empty keeps the engine's.
	HintBusURL           string
	ImportsPerMinute     int          // each owner's import requests; 0 is the default
	Listen               string       // host:port
	MetricsAddr          string       // optional Prometheus /metrics host:port; empty disables
	Identity             IdentityKind // empty is local
	Sandbox              SandboxProviderID
	RootKey              kernel.Secret
	WebFetchAllowPrivate bool
	Timings              Timings
	// MemoryDir, when set, keeps memory in local Markdown files there
	// instead of cloud space. The directory has no owner in it, so only
	// the local identity, the deployment's one user, may have it.
	MemoryDir string

	// Sandbox and preview policy overrides.
	SandboxAllowElevated   bool
	SandboxRequireFirewall *bool // nil uses form default (cloud always true)
	SandboxIdleSleep       time.Duration
	SandboxIsolatedSleep   time.Duration
	SandboxReclaimAfter    time.Duration
	SiteURL                string
	BaseURL                string
	PreviewDomain          string
	PreviewListen          string
}

// DeploymentPlan is the form plus the provider chosen on every axis. Only
// Plan builds one; Boot rejects any other value with ErrPlanNotBuilt.
type DeploymentPlan struct {
	Form     Form
	Engine   EngineKind
	Blob     BlobKind
	Identity IdentityKind
	// Sandbox is the provider new environments are created on; empty is
	// none.
	Sandbox       SandboxProviderID
	SandboxPolicy SandboxPolicy
	Hints         HintTransport
	Listen        ListenScope
	Egress        EgressPolicy
	SingleProcess bool
	Flush         StreamFlush
	// Cfg is the input the plan was built from; wire reads provider settings
	// (DSN, blob root, root key) from it.
	Cfg RawConfig

	built bool
}

// Built reports whether p came from Plan.
func (p DeploymentPlan) Built() bool { return p.built }

// Authenticates reports whether the deployment tells its users apart (the
// old auth.enabled): the local identity is its one user.
func (p DeploymentPlan) Authenticates() bool { return p.Identity != IdentityLocal }

// Timings are the validated liveness and drain durations.
func (p DeploymentPlan) Timings() Timings { return p.Cfg.Timings }

// StoreDSN is the DSN the store opens: Cfg.DSN with the liveness TTL as
// its liveness_ttl, unless the DSN sets one itself.
func (p DeploymentPlan) StoreDSN() string {
	dsn := p.Cfg.DSN
	if strings.Contains(dsn, "liveness_ttl=") {
		return dsn
	}
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	return dsn + sep + "liveness_ttl=" + p.Cfg.Timings.LivenessTTL.String()
}

// ParseEngine picks the engine from the DSN scheme only.
func ParseEngine(dsn string) (EngineKind, error) {
	scheme, _, ok := strings.Cut(dsn, ":")
	if !ok {
		return "", fmt.Errorf("%w: no scheme", ErrUnknownDSNScheme)
	}
	switch strings.ToLower(scheme) {
	case "sqlite":
		return EngineSQLite, nil
	case "postgres", "postgresql":
		return EnginePG, nil
	}
	return "", fmt.Errorf("%w: %q", ErrUnknownDSNScheme, scheme)
}

// formRule is one row of the form table.
type formRule struct {
	binary     Binary
	engines    []EngineKind
	blobs      []BlobKind
	identities []IdentityKind
	sandboxes  []SandboxProviderID
	// buses are the hint transports an engine may take instead of its own;
	// only an engine more than one process can open has a use for one.
	buses           map[EngineKind][]HintTransport
	listen          ListenScope
	egress          EgressPolicy
	allowedTiers    []string
	allowElevated   bool
	allowedProfiles []string
	requireFirewall bool
	firewallFixed   bool
}

// forms is the only form and axis table. desktop and single listen on
// loopback and do not block private networks; single may keep its blobs in
// S3, log users in through OIDC, run its environments in Docker containers
// and, on PG, carry its Hints over Redis. cloud is the multi-process form:
// PG, S3 and OIDC only, any listen address, and model requests that may
// not reach private networks: those belong to its operator, while a
// desktop or single user points channels at a model on the LAN.
var forms = map[Form]formRule{
	FormDesktop: {binary: BinaryDesktop, engines: []EngineKind{EngineSQLite},
		blobs: []BlobKind{BlobLocalFS}, identities: []IdentityKind{IdentityLocal},
		listen: ListenLoopback},
	FormSingle: {binary: BinaryServer, engines: []EngineKind{EngineSQLite, EnginePG},
		blobs: []BlobKind{BlobLocalFS, BlobS3}, identities: []IdentityKind{IdentityLocal, IdentityBuiltin, IdentityOIDC},
		sandboxes:       []SandboxProviderID{SandboxDocker, SandboxE2B},
		buses:           map[EngineKind][]HintTransport{EnginePG: {HintRedis}},
		listen:          ListenLoopback,
		allowedTiers:    []string{"standard"},
		allowElevated:   true,
		allowedProfiles: []string{"default", "heavy"},
		requireFirewall: true,
	},
	FormCloud: {binary: BinaryServer, engines: []EngineKind{EnginePG},
		blobs: []BlobKind{BlobS3}, identities: []IdentityKind{IdentityOIDC},
		sandboxes:       []SandboxProviderID{SandboxDocker, SandboxE2B},
		buses:           map[EngineKind][]HintTransport{EnginePG: {HintRedis}},
		listen:          ListenAny,
		egress:          EgressPolicy{BlockPrivateNetworks: true},
		allowedTiers:    []string{"standard"},
		allowedProfiles: []string{"default", "heavy"},
		requireFirewall: true,
		firewallFixed:   true,
	},
}

// Plan applies the form table to cfg for binary bin. The desktop binary
// takes an empty form as desktop.
func Plan(bin Binary, cfg RawConfig) (DeploymentPlan, error) {
	if bin == BinaryDesktop && cfg.Form == "" {
		cfg.Form = FormDesktop
	}
	rule, ok := forms[cfg.Form]
	if !ok || rule.binary != bin {
		return DeploymentPlan{}, fmt.Errorf("%w: %s binary, form %q", ErrFormNotInBinary, bin, cfg.Form)
	}
	if cfg.DSN == "" {
		return DeploymentPlan{}, fmt.Errorf("%w: dsn", ErrMissingConfig)
	}
	engine, err := ParseEngine(cfg.DSN)
	if err != nil {
		return DeploymentPlan{}, err
	}
	if !slices.Contains(rule.engines, engine) {
		return DeploymentPlan{}, fmt.Errorf("%w: %s with %s", ErrFormEngineMismatch, cfg.Form, engine)
	}
	blob, err := planBlob(&cfg)
	if err != nil {
		return DeploymentPlan{}, err
	}
	if !slices.Contains(rule.blobs, blob) {
		return DeploymentPlan{}, fmt.Errorf("%w: %s with blob %s", ErrAxisProviderNotAllowed, cfg.Form, blob)
	}
	id := cfg.Identity
	if id == "" {
		id = IdentityLocal
	}
	if !slices.Contains(rule.identities, id) {
		return DeploymentPlan{}, fmt.Errorf("%w: %s with identity %q", ErrAxisProviderNotAllowed, cfg.Form, id)
	}
	if cfg.MemoryDir != "" && id != IdentityLocal {
		return DeploymentPlan{}, fmt.Errorf("%w: local memory directory %q requires single-tenant local identity", ErrAxisProviderNotAllowed, cfg.MemoryDir)
	}
	if cfg.Sandbox != "" && !slices.Contains(rule.sandboxes, cfg.Sandbox) {
		return DeploymentPlan{}, fmt.Errorf("%w: %s with sandbox %q", ErrAxisProviderNotAllowed, cfg.Form, cfg.Sandbox)
	}
	hints, err := planHints(cfg.HintBusURL, engine)
	if err != nil {
		return DeploymentPlan{}, err
	}
	if !hints.Builtin() && !slices.Contains(rule.buses[engine], hints) {
		return DeploymentPlan{}, fmt.Errorf("%w: %s on %s with hint bus %s", ErrAxisProviderNotAllowed, cfg.Form, engine, hints)
	}
	listen := rule.listen
	if listen == ListenLoopback && id != IdentityLocal {
		// Once real authentication (builtin or oidc) guards the server, single
		// may bind container or host interfaces; unauthenticated local stays
		// strictly loopback-only, and metrics keeps rule.listen.
		listen = ListenAny
	}
	if err := checkListen(cfg.Listen, listen); err != nil {
		return DeploymentPlan{}, err
	}
	if err := checkMetricsAddr(cfg.MetricsAddr, cfg.Listen, rule.listen); err != nil {
		return DeploymentPlan{}, err
	}
	if err := checkPreviewConfig(cfg, listen); err != nil {
		return DeploymentPlan{}, err
	}
	if err := cfg.Timings.Validate(); err != nil {
		return DeploymentPlan{}, err
	}
	sbPolicy, err := planSandboxPolicy(cfg, rule)
	if err != nil {
		return DeploymentPlan{}, err
	}
	return DeploymentPlan{
		Form:          cfg.Form,
		Engine:        engine,
		Blob:          blob,
		Identity:      id,
		Sandbox:       cfg.Sandbox,
		SandboxPolicy: sbPolicy,
		Hints:         hints,
		Listen:        listen,
		Egress:        rule.egress,
		SingleProcess: engine == EngineSQLite || blob == BlobLocalFS,
		Flush:         streamFlush(engine),
		Cfg:           cfg,
		built:         true,
	}, nil
}

func planSandboxPolicy(cfg RawConfig, rule formRule) (SandboxPolicy, error) {
	if cfg.SandboxIdleSleep < 0 {
		return SandboxPolicy{}, fmt.Errorf("%w: sandbox idle sleep %v cannot be negative", ErrInvalidConfig, cfg.SandboxIdleSleep)
	}
	if cfg.SandboxIsolatedSleep < 0 {
		return SandboxPolicy{}, fmt.Errorf("%w: sandbox isolated idle sleep %v cannot be negative", ErrInvalidConfig, cfg.SandboxIsolatedSleep)
	}
	if cfg.SandboxReclaimAfter < 0 {
		return SandboxPolicy{}, fmt.Errorf("%w: sandbox reclaim wait %v cannot be negative", ErrInvalidConfig, cfg.SandboxReclaimAfter)
	}
	allowElevated := rule.allowElevated && cfg.Sandbox != SandboxE2B
	if cfg.SandboxAllowElevated && !allowElevated {
		return SandboxPolicy{}, fmt.Errorf("%w: %s does not allow elevated sandbox tier", ErrAxisProviderNotAllowed, cfg.Form)
	}
	requireFirewall := rule.requireFirewall
	if cfg.SandboxRequireFirewall != nil {
		if rule.firewallFixed && !*cfg.SandboxRequireFirewall {
			return SandboxPolicy{}, fmt.Errorf("%w: %s requires sandbox firewall (non-overridable)", ErrAxisProviderNotAllowed, cfg.Form)
		}
		requireFirewall = *cfg.SandboxRequireFirewall
	}

	tiers := slices.Clone(rule.allowedTiers)
	if cfg.SandboxAllowElevated && allowElevated {
		tiers = append(tiers, "elevated")
	}
	profiles := slices.Clone(rule.allowedProfiles)

	idleSleep := cfg.SandboxIdleSleep
	if idleSleep == 0 {
		idleSleep = DefaultPrimaryIdleSleep
	}
	isolatedSleep := cfg.SandboxIsolatedSleep
	if isolatedSleep == 0 {
		isolatedSleep = DefaultIsolatedIdleSleep
	}
	reclaimAfter := cfg.SandboxReclaimAfter
	if reclaimAfter == 0 {
		reclaimAfter = DefaultIsolatedReclaimWait
	}

	previewDomain := strings.TrimSpace(cfg.PreviewDomain)
	previewListen := strings.TrimSpace(cfg.PreviewListen)
	previewOrigin := PreviewOriginDisabled
	switch {
	case previewDomain != "":
		previewOrigin = PreviewOriginDomain
	case previewListen != "":
		previewOrigin = PreviewOriginDedicatedPort
	case cfg.Form == FormDesktop:
		previewOrigin = PreviewOriginLoopback
	case cfg.Form == FormSingle && isLoopbackListen(cfg.Listen) &&
		isEmptyOrLoopbackURL(cfg.SiteURL) && isEmptyOrLoopbackURL(cfg.BaseURL):
		previewOrigin = PreviewOriginLoopback
	}
	previewMode := PreviewModeDisabled
	if previewOrigin != PreviewOriginDisabled {
		previewMode = PreviewModeIsolatedProxy
	}

	return SandboxPolicy{
		AllowedTiers:           tiers,
		AllowedProfiles:        profiles,
		RequireFirewall:        requireFirewall,
		IdleSleepAfter:         idleSleep,
		IsolatedIdleSleepAfter: isolatedSleep,
		IsolatedReclaimAfter:   reclaimAfter,
		PreviewOrigin:          previewOrigin,
		PreviewDomain:          previewDomain,
		PreviewListen:          previewListen,
		PreviewMode:            previewMode,
	}, nil
}

// planHints picks the hint transport: the engine's own, or the one the
// hint bus URL's scheme names.
func planHints(busURL string, engine EngineKind) (HintTransport, error) {
	if busURL == "" {
		return engineHints[engine], nil
	}
	scheme, _, _ := strings.Cut(busURL, "://")
	switch strings.ToLower(scheme) {
	case "redis", "rediss":
		return HintRedis, nil
	}
	return "", fmt.Errorf("%w: hint bus URL scheme: only redis:// and rediss:// are linked", ErrInvalidConfig)
}

// planBlob picks the blob provider from cfg and fills in the default file
// limits.
func planBlob(cfg *RawConfig) (BlobKind, error) {
	switch {
	case cfg.MaxFileSize < 0:
		return "", fmt.Errorf("%w: max file size %d", ErrInvalidConfig, cfg.MaxFileSize)
	case cfg.PresignExpiry < 0 || cfg.PresignExpiry > blob.MaxGetTTL:
		return "", fmt.Errorf("%w: presign expiry %v outside (0, %v]", ErrInvalidConfig, cfg.PresignExpiry, blob.MaxGetTTL)
	}
	if cfg.MaxFileSize == 0 {
		cfg.MaxFileSize = DefaultMaxFileSize
	}
	if cfg.PresignExpiry == 0 {
		cfg.PresignExpiry = DefaultPresignExpiry
	}
	if cfg.BlobURL != "" {
		if !strings.HasPrefix(cfg.BlobURL, "s3://") {
			return "", fmt.Errorf("%w: blob URL scheme: only s3:// is linked", ErrInvalidConfig)
		}
		return BlobS3, nil
	}
	if cfg.PresignPublicOrigin != "" {
		return "", fmt.Errorf("%w: presign public origin requires an s3:// blob URL", ErrInvalidConfig)
	}
	if cfg.BlobDir == "" {
		return "", fmt.Errorf("%w: blob dir", ErrMissingConfig)
	}
	return BlobLocalFS, nil
}

// checkListen requires listen to be host:port, on a loopback host unless
// the scope admits any.
func checkListen(listen string, scope ListenScope) error {
	if listen == "" {
		return fmt.Errorf("%w: listen address", ErrMissingConfig)
	}
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return fmt.Errorf("%w: listen %q: %v", ErrMissingConfig, listen, err)
	}
	if scope == ListenAny || isLoopbackHost(host) {
		return nil
	}
	return fmt.Errorf("%w: listen %q is not loopback", ErrAxisProviderNotAllowed, listen)
}

// checkMetricsAddr validates the optional Prometheus listener address against
// the form's listen scope and rejects sharing the main HTTP listen address.
func checkMetricsAddr(addr, listen string, scope ListenScope) error {
	if addr == "" {
		return nil
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%w: metrics addr %q: %v", ErrInvalidConfig, addr, err)
	}
	if port == "" {
		return fmt.Errorf("%w: metrics addr %q: missing port", ErrInvalidConfig, addr)
	}
	if scope != ListenAny && !isLoopbackHost(host) {
		return fmt.Errorf("%w: metrics addr %q is not loopback", ErrAxisProviderNotAllowed, addr)
	}
	if port != "0" && addr == listen {
		return fmt.Errorf("%w: metrics addr %q must differ from listen address", ErrInvalidConfig, addr)
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

func isLoopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	return err == nil && isLoopbackHost(host)
}

func isEmptyOrLoopbackURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return true
	}
	s := raw
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	host := u.Hostname()
	return host != "" && isLoopbackHost(host)
}

func checkPreviewConfig(cfg RawConfig, scope ListenScope) error {
	dom := strings.TrimSpace(cfg.PreviewDomain)
	addr := strings.TrimSpace(cfg.PreviewListen)
	if cfg.Form == FormDesktop && (dom != "" || addr != "") {
		return fmt.Errorf("%w: desktop form uses loopback previews only", ErrAxisProviderNotAllowed)
	}
	if addr != "" && cfg.Form != FormSingle {
		return fmt.Errorf("%w: %s does not allow dedicated preview listener %q", ErrAxisProviderNotAllowed, cfg.Form, addr)
	}
	if dom != "" && addr != "" {
		return fmt.Errorf("%w: preview domain and preview listen are mutually exclusive", ErrInvalidConfig)
	}
	if addr == "" {
		return nil
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%w: preview listen %q: %v", ErrInvalidConfig, addr, err)
	}
	if port == "" {
		return fmt.Errorf("%w: preview listen %q: missing port", ErrInvalidConfig, addr)
	}
	if scope != ListenAny && !isLoopbackHost(host) {
		return fmt.Errorf("%w: preview listen %q is not loopback", ErrAxisProviderNotAllowed, addr)
	}
	if port != "0" && (addr == cfg.Listen || (cfg.MetricsAddr != "" && addr == cfg.MetricsAddr)) {
		return fmt.Errorf("%w: preview listen %q must differ from listen and metrics addresses", ErrInvalidConfig, addr)
	}
	return nil
}
