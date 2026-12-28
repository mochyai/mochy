package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	capturedomain "github.com/mochyai/mochy/internal/capture/domain"
	"github.com/mochyai/mochy/internal/environment/sandbox/docker"
	"github.com/mochyai/mochy/internal/environment/sandbox/e2b"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	hostdata "github.com/mochyai/mochy/internal/host/data"
	"github.com/mochyai/mochy/internal/host/data/logfile"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity/builtin"
	identitydomain "github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/identity/oidc"
	"github.com/mochyai/mochy/internal/kernel"
	memorydomain "github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/obs/otlp"
	titlesdomain "github.com/mochyai/mochy/internal/titles/domain"
)

// ErrFormNotAvailable: this binary serves --form=single and --form=cloud.
var ErrFormNotAvailable = errors.New("server: form not available in this binary")

// ErrStateDirRequired: no --state-dir or MOCHY_STATE_DIR was given.
var ErrStateDirRequired = errors.New("server: state dir required")

// LaunchTokenEnv names the shared launch token variable.
const LaunchTokenEnv = "MOCHY_LAUNCH_TOKEN"

// DefaultListen is the old server's port, on loopback (decision M40); the
// cloud form may be given any address.
const DefaultListen = "127.0.0.1:52538"

// DefaultBaseURL is the old server.base_url default.
const DefaultBaseURL = "http://localhost:52538"

// DefaultConf is the old -conf default (cmd/server/main.go:83). Unlike a
// path given, it may be missing: the built-in catalog then serves.
const DefaultConf = "configs/config.yaml"

// config is the parsed command line.
type config struct {
	Extension wire.Extension
	Raw       domain.RawConfig
	StateDir  string
	// FrontendDir holds the built frontend host serves; empty serves none.
	FrontendDir string
	// DeployConfig is the deployment config file; empty is the built-in
	// catalog with no deployment channel.
	DeployConfig string
	// Deploy is the deployment that file describes, read with the rest of
	// the config so the file is read once.
	Deploy *wire.DeployConfig
	// SkillsDirs is the global skill directories, comma separated:
	// --skills-dirs (the old SKILLS_DIRS) when set, else the file's
	// skills.dirs, else DefaultSkillsDir.
	SkillsDirs string
	// Memory is the file's memories block over the defaults.
	Memory memorydomain.Config
	// Titles is the background session title summarization config.
	Titles titlesdomain.Config
	// Push is the optional APNs or push wake relay config; nil disables push completely.
	Push *wire.PushConfig
	// LaunchToken is MOCHY_LAUNCH_TOKEN: the local identity token every
	// process of one deployment shares; empty generates one per process.
	// It is read from the environment only, so it stays out of argv.
	LaunchToken string
	// PprofAddr is the loopback address of the opt-in pprof listener;
	// empty (the default) serves none.
	PprofAddr string
	// SiteURL is this deployment's site address, which OpenRouter requests
	// carry as HTTP-Referer (main #161); empty sends none.
	SiteURL string
	// BaseURL is the backend's public address (the old server.base_url),
	// whose origin the terminal WebSocket accepts besides the request's
	// own and the site address's.
	BaseURL string
	// ModelAttachmentKey is environment-only so it stays out of argv.
	ModelAttachmentKey kernel.Secret
	// ModelEdge configures direct edge delivery of immutable model attachments.
	// Its Secret is environment-only so it stays out of argv.
	ModelEdge filesapp.ModelEdgeConfig
	// CheckDelivery runs the attachment delivery self-check probe and exits.
	CheckDelivery bool
	// ModelCatalogURL overrides the remote built-in model catalog JSON URL;
	// empty uses catalogsync.DefaultURL, "off"/"none" disables remote sync.
	ModelCatalogURL string
	Log             logConfig
	// OTLP is the validated OTLP/HTTP trace exporter configuration; nil
	// disables outbound trace export.
	OTLP *otlp.Config
	// Env is the file's env section, which run puts in the process
	// environment for the names the process left unset.
	Env map[string]string
	// Builtin is the single-password builtin identity config when
	// MOCHY_PASSWORD is set; OIDC is the OIDC provider's config when the
	// file's auth block is enabled; both nil serves the local identity.
	Builtin *builtin.Config
	OIDC    *oidc.Config
	Admins  []identitydomain.SubjectRef
	// Search and Fetch are the web search and fetch backends' settings;
	// run builds them.
	Search searchConfig
	Fetch  searchConfig
	// Sandbox is the Docker sandbox's settings, used when Raw.Sandbox
	// names it.
	Sandbox docker.Config
	// E2B is the E2B microVM sandbox's settings, used when Raw.Sandbox
	// names it.
	E2B e2b.Config
	// Machines is the old machines section when it is on; nil serves no
	// user machines.
	Machines *wire.Machines
	// TrustedProxies is the deduplicated union of server.trusted_proxies and
	// machines.trusted_proxies.
	TrustedProxies httpkit.TrustedProxies
	// Disabled lists the configured parts this server does not link; run warns of
	// each and starts without it.
	Disabled []string
	// Warnings are values the old loader ignored, which run logs.
	Warnings []string
}

// logConfig is the log level, format and optional file. Zero values take
// the defaults: info, text, no file; a file's zero limits take
// logfile.Config.WithDefaults.
type logConfig struct {
	Level  string
	Format string
	File   logfile.Config
}

// setting is one flag resolved, when the command line does not set it,
// from the first of env that is set, then from the file. file returns ""
// for unset. A lenient setting skips a value that does not parse, with a
// warning, as the old loader ignored it.
type setting struct {
	flag    string
	env     []string
	file    func(*deployFile) string
	lenient bool
}

// settings is the one table of old and new names: MOCHY_* first,
// then the old name, then the old file's field.
var settings = []setting{
	{flag: "form", env: []string{"MOCHY_FORM"}},
	{flag: sandboxSetting, env: []string{"MOCHY_SANDBOX"}},
	{"dsn", []string{"MOCHY_DSN", "DATABASE_DSN"}, func(f *deployFile) string { return f.Database.DSN }, false},
	{flag: "state-dir", env: []string{"MOCHY_STATE_DIR"}},
	{flag: "blob-dir", env: []string{"MOCHY_BLOB_DIR"}},
	{"blob-url", []string{"MOCHY_BLOB_URL"}, func(f *deployFile) string { return f.Storage.BlobURL }, false},
	// New in this server; the old one had no hint bus.
	{flag: "hint-bus-url", env: []string{"MOCHY_HINT_BUS_URL"}},
	{"presign-endpoint", []string{"MOCHY_PRESIGN_ENDPOINT", "STORAGE_PRESIGN_ENDPOINT"},
		func(f *deployFile) string { return f.Storage.PresignEndpoint }, false},
	{"presign-public-origin", []string{"MOCHY_PRESIGN_PUBLIC_ORIGIN"},
		func(f *deployFile) string { return f.Storage.PresignPublicOrigin }, false},
	// Old bytes and seconds; 0 or less is the default.
	{"max-file-size", []string{"MOCHY_MAX_FILE_SIZE"}, func(f *deployFile) string {
		return intOrEmpty(int(max(f.Storage.MaxFileSize, 0)))
	}, false},
	{"presign-expiry", []string{"MOCHY_PRESIGN_EXPIRY"}, func(f *deployFile) string {
		return seconds(f.Storage.PresignExpiry)
	}, false},
	{"model-edge-mode", []string{"MOCHY_MODEL_EDGE_MODE"}, func(f *deployFile) string { return f.Storage.ModelEdgeMode }, false},
	{"model-edge-origin", []string{"MOCHY_MODEL_EDGE_ORIGIN"}, func(f *deployFile) string { return f.Storage.ModelEdgeOrigin }, false},
	{"model-edge-key-id", []string{"MOCHY_MODEL_EDGE_KEY_ID"}, func(f *deployFile) string { return f.Storage.ModelEdgeKeyID }, false},
	{"model-edge-time-bucket", []string{"MOCHY_MODEL_EDGE_TIME_BUCKET"}, func(f *deployFile) string {
		return seconds(f.Storage.ModelEdgeTimeBucket)
	}, false},
	// The recordings' own blob store and retention, the old env names.
	{flag: "experience-blob-url", env: []string{"MOCHY_EXPERIENCE_BLOB_URL", "EXPERIENCE_BLOB_URL"}},
	{flag: "experience-retention-days", env: []string{"MOCHY_EXPERIENCE_RETENTION_DAYS", "EXPERIENCE_RETENTION_DAYS"}},
	{flag: "listen", env: []string{"MOCHY_LISTEN"}},
	{flag: "frontend-dir", env: []string{"MOCHY_FRONTEND_DIR"}},
	{flag: "skills-dirs", env: []string{"SKILLS_DIRS"}},
	{flag: "pprof-addr", env: []string{"MOCHY_PPROF_ADDR"}},
	{flag: "metrics-addr", env: []string{"MOCHY_METRICS_ADDR"}},
	{"site-url", []string{"MOCHY_SITE_URL", "OIDC_FRONTEND_URL"}, func(f *deployFile) string { return f.Auth.FrontendURL }, false},
	{"base-url", []string{"MOCHY_BASE_URL", "SERVER_BASE_URL"}, func(f *deployFile) string { return f.Server.BaseURL }, false},
	{"model-catalog-url", []string{"MOCHY_MODEL_CATALOG_URL"}, func(f *deployFile) string { return f.Eino.ModelCatalogURL }, false},
	{flag: "title-summary", env: []string{"MOCHY_TITLE_SUMMARY"}},
	{"preview-domain", []string{"MOCHY_PREVIEW_DOMAIN"}, func(f *deployFile) string { return f.Server.PreviewDomain }, false},
	{"sandbox-idle-sleep", []string{"MOCHY_SANDBOX_IDLE_SLEEP"}, func(f *deployFile) string { return f.Runner.IdleSleepAfter }, false},
	{"sandbox-isolated-sleep", []string{"MOCHY_SANDBOX_ISOLATED_SLEEP"}, func(f *deployFile) string { return f.Runner.IsolatedIdleSleepAfter }, false},
	{"sandbox-reclaim-after", []string{"MOCHY_SANDBOX_RECLAIM_AFTER"}, func(f *deployFile) string { return f.Runner.IsolatedReclaimAfter }, false},
	{"search-backend", []string{"MOCHY_SEARCH_BACKEND", "WEB_PROVIDER"}, func(f *deployFile) string { return f.Web.Provider }, false},
	{"search-base-url", []string{"MOCHY_SEARCH_BASE_URL", "WEB_BASE_URL"}, func(f *deployFile) string { return f.Web.BaseURL }, false},
	// New in this server; the old one fetched with its search backend.
	{"fetch-backend", []string{"MOCHY_FETCH_BACKEND"}, func(f *deployFile) string { return f.Web.FetchProvider }, false},
	{"fetch-base-url", []string{"MOCHY_FETCH_BASE_URL"}, func(f *deployFile) string { return f.Web.FetchBaseURL }, false},
	{flag: "webfetch-allow-private", env: []string{"MOCHY_WEBFETCH_ALLOW_PRIVATE"}},
	{flag: "lease-ttl", env: []string{"MOCHY_LEASE_TTL"}},
	// A non-positive old budget is passed on for Validate to refuse, as
	// the old loader refused it.
	{"drain-grace", []string{"MOCHY_DRAIN_GRACE", "SERVER_SHUTDOWN_BUDGET"}, func(f *deployFile) string {
		return durationOrEmpty(f.Server.ShutdownBudget)
	}, false},
	{flag: "drain-probe-delay", env: []string{"MOCHY_DRAIN_PROBE_DELAY"}},
	// Old seconds; 0 or less is the default.
	{"ask-away-timeout", []string{"MOCHY_ASK_AWAY_TIMEOUT"}, func(f *deployFile) string {
		return seconds(f.AskUser.TimeoutSeconds)
	}, false},
	{"ask-engaged-timeout", []string{"MOCHY_ASK_ENGAGED_TIMEOUT"}, func(f *deployFile) string {
		return seconds(f.AskUser.EngagedTimeoutSeconds)
	}, false},
	{"log-level", []string{"MOCHY_LOG_LEVEL", "LOG_LEVEL"}, func(f *deployFile) string { return f.Server.LogLevel }, false},
	{"log-format", []string{"MOCHY_LOG_FORMAT"}, func(f *deployFile) string { return f.Server.LogFormat }, false},
	{"log-file", []string{"MOCHY_LOG_FILE", "LOG_FILE"}, func(f *deployFile) string { return f.Server.Log.File }, false},
	// The old loader ignored a LOG_MAX_* it could not parse (conf.go:472-486).
	{"log-max-size", []string{"MOCHY_LOG_MAX_SIZE", "LOG_MAX_SIZE"}, func(f *deployFile) string {
		return intOrEmpty(f.Server.Log.MaxSize)
	}, true},
	{"log-max-backups", []string{"MOCHY_LOG_MAX_BACKUPS", "LOG_MAX_BACKUPS"}, func(f *deployFile) string {
		return intOrEmpty(f.Server.Log.MaxBackups)
	}, true},
	{"log-max-age", []string{"MOCHY_LOG_MAX_AGE", "LOG_MAX_AGE"}, func(f *deployFile) string {
		return intOrEmpty(f.Server.Log.MaxAge)
	}, true},
}

func durationOrEmpty(d time.Duration) string {
	if d == 0 {
		return ""
	}
	return d.String()
}

func seconds(s int) string {
	if s <= 0 {
		return ""
	}
	return (time.Duration(s) * time.Second).String()
}

func intOrEmpty(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// parseConfigWith reads the flags; a flag not given takes its value from the
// settings table. The deploy file is -conf or --deploy-config, else
// MOCHY_DEPLOY_CONFIG, else DefaultConf when it exists; its env section
// fills the names the process left unset. The root key is not read here: statedir
// reads MOCHY_ROOT_KEY itself before falling back to the stored key.
type configureExtension func(raw []byte, getenv func(string) string) (wire.Extension, error)

func parseConfigWith(args []string, getenv func(string) string, stderr io.Writer, linked ...configureExtension) (config, error) {
	if len(linked) > 1 {
		return config{}, errors.New("server: multiple deployment extensions linked")
	}
	set := flag.NewFlagSet("server", flag.ContinueOnError)
	set.SetOutput(stderr)
	def := domain.DefaultTimings()
	var (
		c                       config
		form, dsn, blobDir      string
		sandbox                 string
		blobURL, presign        string
		presignPublicOrigin     string
		hintBusURL              string
		expBlob, expRetention   string
		listen                  string
		metricsAddr             string
		otlpEndpoint            string
		otlpHeaders             string
		otlpServiceName         string
		titleSummary            string
		allowPrivate            bool
		t                       = def
		logMax, logBack, logAge int
		maxFile                 int64
		presignExpiry           time.Duration
		edgeMode                string
		edgeOrigin              string
		edgeKeyID               string
		edgeTimeBucket          time.Duration
		previewDomain           string
		sandboxIdleSleep        time.Duration
		sandboxIsolatedSleep    time.Duration
		sandboxReclaimAfter     time.Duration
	)
	set.StringVar(&form, "form", string(domain.FormSingle), "deployment form: single (one server on loopback) or cloud (PostgreSQL, S3 and OIDC; any listen address)")
	set.StringVar(&dsn, "dsn", "", "store DSN: sqlite:<dir> or postgres://...")
	set.StringVar(&sandbox, sandboxSetting, "", "where agents run commands: docker (containers, the old runner.enabled) or none; empty is the deploy config's runner.enabled")
	set.StringVar(&c.StateDir, "state-dir", "", "host state directory (install id, root key)")
	set.StringVar(&blobDir, "blob-dir", "", "localfs blob root; default <state-dir>/blob")
	set.StringVar(&blobURL, "blob-url", "", "s3:// blob URL (the old storage.blob_url); set, blobs go to S3 instead of --blob-dir")
	set.StringVar(&hintBusURL, "hint-bus-url", "", "redis:// or rediss:// URL: Hints between the processes on one PostgreSQL go over Redis instead of NOTIFY; empty keeps the engine's own")
	set.StringVar(&presign, "presign-endpoint", "", "S3 endpoint used for signing; declares signed URLs reachable by model vendors")
	set.StringVar(&presignPublicOrigin, "presign-public-origin", "", "HTTPS proxy origin substituted after S3 signing; declares signed URLs reachable by model vendors")
	set.Int64Var(&maxFile, "max-file-size", 0, "largest file in bytes; 0 is 100MB")
	set.DurationVar(&presignExpiry, "presign-expiry", 0, "life of a signed download; 0 is 1h (a signed upload lives at most 15m)")
	set.StringVar(&edgeMode, "model-edge-mode", "", "direct edge delivery mode for immutable model attachments: hmac or cloudfront_rsa")
	set.StringVar(&edgeOrigin, "model-edge-origin", "", "public HTTPS origin URL for direct edge model attachment delivery")
	set.StringVar(&edgeKeyID, "model-edge-key-id", "", "signing key identifier for direct edge model attachment delivery")
	set.DurationVar(&edgeTimeBucket, "model-edge-time-bucket", 0, "time bucket for RSA edge URLs (min 2h; 0 defaults to 7d)")
	set.BoolVar(&c.CheckDelivery, "check-delivery", false, "run end-to-end attachment delivery self-check probe and exit")
	set.StringVar(&expBlob, "experience-blob-url", "", "where recordings keep their bytes: file://<dir> or s3://...; default <state-dir>/experience-blobs")
	set.StringVar(&expRetention, "experience-retention-days", "", "days a recording is kept; empty is 30")
	set.StringVar(&listen, "listen", DefaultListen, "listen address; loopback unless --form=cloud")
	set.StringVar(&c.FrontendDir, "frontend-dir", "", "built frontend to serve outside /api/")
	set.StringVar(&c.DeployConfig, "deploy-config", "", "deployment config file (YAML or JSON), the old config file")
	set.StringVar(&c.DeployConfig, "conf", "", "the old name of --deploy-config (default "+DefaultConf+" when it exists)")
	set.StringVar(&c.SkillsDirs, "skills-dirs", "", "comma-separated global skill directories; replaces the deploy config's skills.dirs")
	set.StringVar(&c.PprofAddr, "pprof-addr", "", "loopback address of a net/http/pprof listener; empty serves none")
	set.StringVar(&metricsAddr, "metrics-addr", "", "address of a Prometheus /metrics listener; loopback unless --form=cloud; empty serves none")
	set.StringVar(&otlpEndpoint, "otlp-endpoint", "", "OTLP/HTTP trace exporter endpoint (env MOCHY_OTLP_ENDPOINT, OTEL_EXPORTER_OTLP_TRACES_ENDPOINT, OTEL_EXPORTER_OTLP_ENDPOINT); empty disables trace export")
	set.StringVar(&otlpHeaders, "otlp-headers", "", "comma-separated key=value headers for OTLP trace export (env MOCHY_OTLP_HEADERS, OTEL_EXPORTER_OTLP_TRACES_HEADERS, OTEL_EXPORTER_OTLP_HEADERS)")
	set.StringVar(&otlpServiceName, "otlp-service-name", "", "OTLP resource service.name (env MOCHY_OTLP_SERVICE_NAME, OTEL_SERVICE_NAME; default mochy-server)")
	set.StringVar(&c.SiteURL, "site-url", "", "this deployment's site address, sent to OpenRouter as HTTP-Referer; empty sends none")
	set.StringVar(&c.BaseURL, "base-url", DefaultBaseURL, "the backend's public address (the old server.base_url); the terminal accepts its origin")
	set.StringVar(&c.ModelCatalogURL, "model-catalog-url", "", "remote models.json URL for live preset updates; empty uses the default URL, 'off' disables remote sync")
	set.StringVar(&titleSummary, "title-summary", "", "background session title summarization: empty or 'on' enables, 'off' disables")
	set.StringVar(&previewDomain, "preview-domain", "", "distinct registrable domain (eTLD+1) serving hosted sandbox previews")
	set.DurationVar(&sandboxIdleSleep, "sandbox-idle-sleep", 0, "idle duration before sleeping primary/personal sandboxes; 0 is 30m")
	set.DurationVar(&sandboxIsolatedSleep, "sandbox-isolated-sleep", 0, "idle duration before sleeping isolated sandboxes; 0 is 15m")
	set.DurationVar(&sandboxReclaimAfter, "sandbox-reclaim-after", 0, "stopped duration before auto-reclaiming isolated sandboxes; 0 is 168h (7d)")
	set.StringVar(&c.Search.Backend, "search-backend", "", "web search backend: brave, deepseek, exa, firecrawl or tavily (its key from web.api_key or MOCHY_SEARCH_API_KEY); empty is none")
	set.StringVar(&c.Search.BaseURL, "search-base-url", "", "the search backend's API base URL; empty is its default")
	set.StringVar(&c.Fetch.Backend, "fetch-backend", "", "web fetch backend: direct, deepseek, exa, firecrawl, jina or tavily (its key from web.fetch_api_key or MOCHY_FETCH_API_KEY); empty is the search backend when it fetches, else direct")
	set.StringVar(&c.Fetch.BaseURL, "fetch-base-url", "", "the fetch backend's API base URL; empty is its default")
	set.BoolVar(&allowPrivate, "webfetch-allow-private", false, "let WebFetch reach private networks")
	set.DurationVar(&t.LivenessTTL, "lease-ttl", def.LivenessTTL, "TTL of this process's liveness row: a crash is taken over once it lapses; renewed every TTL/3")
	set.DurationVar(&t.DrainGrace, "drain-grace", def.DrainGrace, "how long a drain may take before it stops at the deadline")
	set.DurationVar(&t.DrainProbeDelay, "drain-probe-delay", def.DrainProbeDelay, "not-ready wait at the start of the drain grace")
	set.DurationVar(&t.AskAway, "ask-away-timeout", def.AskAway, "how long a question waits while nobody watches it, before the user starts answering")
	set.DurationVar(&t.AskEngaged, "ask-engaged-timeout", def.AskEngaged, "how long a question waits while nobody watches it, after the user starts answering")
	set.StringVar(&c.Log.Level, "log-level", "", "debug, info (the default), warn or error")
	set.StringVar(&c.Log.Format, "log-format", "", "text (the default) or json")
	set.StringVar(&c.Log.File.Path, "log-file", "", "also write the log to this file, rotated; empty writes stderr only")
	set.IntVar(&logMax, "log-max-size", 0, "log file size in MB before rotation; 0 is 100")
	set.IntVar(&logBack, "log-max-backups", 0, "rotated log files kept; 0 is 3")
	set.IntVar(&logAge, "log-max-age", 0, "days a rotated log file is kept; 0 is 28")
	if err := set.Parse(args); err != nil {
		return config{}, err
	}
	if set.NArg() > 0 {
		return config{}, fmt.Errorf("server: unexpected arguments %q", set.Args())
	}
	given := map[string]bool{}
	set.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if !given["deploy-config"] && !given["conf"] {
		c.DeployConfig = defaultConf(getenv)
	}
	procEnv := getenv
	var file *deployFile
	if c.DeployConfig != "" {
		file = &deployFile{}
		if err := readDeploy(c.DeployConfig, file); err != nil {
			return config{}, err
		}
		getenv = layered(getenv, file.Env)
		c.Env = file.Env
	}
	if len(linked) == 1 {
		var raw []byte
		if file != nil {
			raw = file.raw
		}
		ext, err := linked[0](raw, getenv)
		if err != nil {
			return config{}, err
		}
		c.Extension = ext
	}
	warnings, err := resolve(set, given, getenv, file)
	if err != nil {
		return config{}, err
	}
	c.Warnings = warnings
	if _, err := parseLevel(c.Log.Level); err != nil {
		// The old server ran at info on a level it did not know.
		c.Warnings = append(c.Warnings, fmt.Sprintf("unknown log level %q; logging at info", c.Log.Level))
		c.Log.Level = ""
	}
	if f := domain.Form(form); f != domain.FormSingle && f != domain.FormCloud {
		return config{}, fmt.Errorf("%w: %q (%q or %q)", ErrFormNotAvailable, form, domain.FormSingle, domain.FormCloud)
	}
	if err := checkPprofAddr(c.PprofAddr); err != nil {
		return config{}, err
	}
	if c.StateDir == "" {
		return config{}, ErrStateDirRequired
	}
	if blobDir == "" {
		blobDir = filepath.Join(c.StateDir, "blob")
	}
	probeSet := false
	set.Visit(func(f *flag.Flag) { probeSet = probeSet || f.Name == "drain-probe-delay" })
	t = t.FitProbeDelay(probeSet)
	if err := t.Validate(); err != nil {
		return config{}, err
	}
	c.Log.File.MaxSizeMB, c.Log.File.MaxBackups, c.Log.File.MaxAgeDays = logMax, logBack, logAge
	if err := c.Log.validate(); err != nil {
		return config{}, err
	}
	otlpRaw := otlp.RawFromFlagsAndEnv(
		otlpEndpoint, given["otlp-endpoint"],
		otlpHeaders, given["otlp-headers"],
		otlpServiceName, given["otlp-service-name"],
		"mochy-server",
		getenv,
	)
	if c.OTLP, err = otlp.ResolveConfig(otlpRaw); err != nil {
		return config{}, fmt.Errorf("%w: %w", domain.ErrInvalidConfig, err)
	}
	if c.Builtin, err = builtinConfig(file, c.SiteURL, procEnv); err != nil {
		return config{}, err
	}
	if file != nil {
		c.Warnings = append(c.Warnings, retryWarnings(file)...)
		c.Warnings = append(c.Warnings, memoryWarnings(file)...)
		c.Warnings = append(c.Warnings, titlesWarnings(file)...)
		if err := applyOldSections(file, c.BaseURL, c.Builtin != nil, getenv); err != nil {
			return config{}, err
		}
		c.Disabled = disabled(file)
		c.Machines = machinesOf(file)
		var err error
		if dsn, err = poolDSN(dsn, file.Database); err != nil {
			return config{}, err
		}
		if file.Auth.Enabled {
			if c.OIDC, c.Admins, err = oidcConfig(file); err != nil {
				return config{}, err
			}
		}
	}
	if c.TrustedProxies, err = trustedProxiesOf(file, getenv); err != nil {
		return config{}, err
	}
	skills := ""
	if c.Deploy, skills, err = deployOf(file, c.DeployConfig, getenv); err != nil {
		return config{}, err
	}
	if c.SkillsDirs == "" {
		c.SkillsDirs = skills
	}
	c.Memory = memoryOf(file)
	if c.Titles, err = titlesOf(file, titleSummary); err != nil {
		return config{}, err
	}
	if c.Push, err = pushConfig(getenv); err != nil {
		return config{}, err
	}
	c.Search.APIKey = searchAPIKey(getenv, file)
	c.Fetch.APIKey = fetchAPIKey(getenv, file)
	if blobURL != "" && !strings.HasPrefix(blobURL, "s3://") {
		c.Disabled = append(c.Disabled, disabledBlobURL)
		blobURL = ""
	}
	retention, err := capturedomain.ParseRetention(expRetention)
	if err != nil {
		return config{}, fmt.Errorf("%w: %w", domain.ErrInvalidConfig, err)
	}
	expDir, expURL, expOff := experienceBlobs(expBlob, c.StateDir)
	if expOff != "" {
		c.Disabled = append(c.Disabled, expOff)
	}
	c.LaunchToken = getenv(LaunchTokenEnv)
	if key := getenv("MOCHY_MODEL_ATTACHMENT_KEY"); key != "" {
		c.ModelAttachmentKey = kernel.NewSecret(key)
	}
	if edgeCfg, err := modelEdgeConfig(edgeMode, edgeOrigin, edgeKeyID, edgeTimeBucket, getenv); err != nil {
		return config{}, err
	} else {
		c.ModelEdge = edgeCfg
	}
	var identity domain.IdentityKind
	switch {
	case c.OIDC != nil:
		identity = domain.IdentityOIDC
	case c.Builtin != nil:
		identity = domain.IdentityBuiltin
	}
	sb, err := planSandbox(sandbox, file)
	if err != nil {
		return config{}, err
	}
	var (
		requireFirewall *bool
		allowElevated   bool
	)
	switch sb {
	case domain.SandboxDocker:
		c.Sandbox, requireFirewall, err = sandboxConfig(file, getenv)
		if err != nil {
			return config{}, fmt.Errorf("%w: %w", domain.ErrInvalidConfig, err)
		}
		if err := c.Sandbox.Validate(); err != nil {
			return config{}, fmt.Errorf("%w: %w", domain.ErrInvalidConfig, err)
		}
		allowElevated = c.Sandbox.AllowElevated
	case domain.SandboxE2B:
		c.E2B, requireFirewall, allowElevated, err = e2bConfig(file, getenv)
		if err != nil {
			return config{}, fmt.Errorf("%w: %w", domain.ErrInvalidConfig, err)
		}
		if err := c.E2B.Validate(); err != nil {
			return config{}, fmt.Errorf("%w: %w", domain.ErrInvalidConfig, err)
		}
	}
	c.Raw = domain.RawConfig{
		Form:                   domain.Form(form),
		Identity:               identity,
		Sandbox:                sb,
		SandboxAllowElevated:   allowElevated,
		SandboxRequireFirewall: requireFirewall,
		SandboxIdleSleep:       sandboxIdleSleep,
		SandboxIsolatedSleep:   sandboxIsolatedSleep,
		SandboxReclaimAfter:    sandboxReclaimAfter,
		PreviewDomain:          previewDomain,
		DSN:                    dsn,
		BlobDir:                blobDir,
		BlobURL:                blobURL,
		HintBusURL:             hintBusURL,
		PresignEndpoint:        presign,
		PresignPublicOrigin:    presignPublicOrigin,
		MaxFileSize:            maxFile,
		PresignExpiry:          presignExpiry,
		ExperienceBlobDir:      expDir,
		ExperienceBlobURL:      expURL,
		ExperienceRetention:    retention,
		ImportsPerMinute:       importsPerMinute(file),
		Listen:                 listen,
		MetricsAddr:            metricsAddr,
		WebFetchAllowPrivate:   allowPrivate,
		Timings:                t,
	}
	// A form with more than one process (s3 on PG) keeps no root key in a
	// state dir: every process must be given the same key.
	if k := getenv(hostdata.RootKeyEnv); k != "" {
		c.Raw.RootKey = kernel.NewSecret(k)
	}
	return c, nil
}

// experienceBlobs reads the recordings' blob URL: s3:// is blob/s3,
// file:// a localfs root, empty <state-dir>/experience-blobs. Another
// scheme is not linked; it is reported (off) and the default root serves.
func experienceBlobs(raw, stateDir string) (dir, s3URL, off string) {
	def := filepath.Join(stateDir, "experience-blobs")
	switch {
	case raw == "":
		return def, "", ""
	case strings.HasPrefix(raw, "s3://"):
		return "", raw, ""
	case strings.HasPrefix(raw, "file://"):
		if u, err := url.Parse(raw); err == nil && u.Path != "" {
			return filepath.FromSlash(u.Path), "", ""
		}
	}
	return def, "", "experience-blob-url " + raw + ": only s3:// and file:// are linked; recordings stay in " + def
}

// defaultConf is MOCHY_DEPLOY_CONFIG, else DefaultConf when it exists.
func defaultConf(getenv func(string) string) string {
	if v := getenv("MOCHY_DEPLOY_CONFIG"); v != "" {
		return v
	}
	if _, err := os.Stat(DefaultConf); errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	return DefaultConf
}

// resolve sets each flag the command line left alone from the first source
// in the table that is set. A value that does not parse names where it
// came from; on a lenient setting it is skipped with a warning and the
// next source is tried.
func resolve(set *flag.FlagSet, given map[string]bool, getenv func(string) string, file *deployFile) (warnings []string, err error) {
	for _, s := range settings {
		if given[s.flag] {
			continue
		}
		type source struct{ v, from string }
		var srcs []source
		for _, k := range s.env {
			srcs = append(srcs, source{getenv(k), k})
		}
		if s.file != nil && file != nil {
			srcs = append(srcs, source{s.file(file), "the deploy config's " + s.flag})
		}
		for _, src := range srcs {
			if src.v == "" {
				continue
			}
			err := set.Set(s.flag, src.v)
			if err == nil {
				break
			}
			if !s.lenient {
				return nil, fmt.Errorf("%w: %s: %w", domain.ErrInvalidConfig, src.from, err)
			}
			warnings = append(warnings, fmt.Sprintf("%s=%q does not parse; ignored", src.from, src.v))
		}
	}
	return warnings, nil
}

// validate refuses an unknown format; an unknown level was already warned
// of and cleared, and negative file limits mean no limit (logfile).
func (l logConfig) validate() error {
	switch strings.ToLower(l.Format) {
	case "", "text", "json":
	default:
		return fmt.Errorf("%w: log format %q (text or json)", domain.ErrInvalidConfig, l.Format)
	}
	return nil
}

func modelEdgeConfig(mode, origin, keyID string, timeBucket time.Duration, getenv func(string) string) (filesapp.ModelEdgeConfig, error) {
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "" || m == "off" || m == "none" {
		return filesapp.ModelEdgeConfig{}, nil
	}
	var secret kernel.Secret
	if key := getenv("MOCHY_MODEL_EDGE_KEY"); key != "" {
		secret = kernel.NewSecret(key)
	} else if keyFile := strings.TrimSpace(getenv("MOCHY_MODEL_EDGE_KEY_FILE")); keyFile != "" {
		b, err := os.ReadFile(keyFile)
		if err != nil {
			return filesapp.ModelEdgeConfig{}, fmt.Errorf("%w: MOCHY_MODEL_EDGE_KEY_FILE: %w", domain.ErrInvalidConfig, err)
		}
		secret = kernel.NewSecret(strings.TrimSpace(string(b)))
	}
	return filesapp.ModelEdgeConfig{
		Mode:       filesapp.ModelEdgeMode(m),
		Origin:     strings.TrimSpace(origin),
		KeyID:      strings.TrimSpace(keyID),
		Secret:     secret,
		TimeBucket: timeBucket,
	}, nil
}
