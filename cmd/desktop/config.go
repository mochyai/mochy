//go:build darwin || linux || windows

package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
	"github.com/mochyai/mochy/internal/obs/otlp"
	obspprof "github.com/mochyai/mochy/internal/obs/pprof"
	titlesdomain "github.com/mochyai/mochy/internal/titles/domain"
)

// StateDirEnv overrides the default state directory.
const StateDirEnv = "MOCHY_STATE_DIR"

// ModeEnv overrides the desktop launch mode ("web" or "local").
const ModeEnv = "MOCHY_DESKTOP_MODE"

// WebURLEnv overrides the remote server URL used in online mode.
const WebURLEnv = "MOCHY_WEB_URL"

// ModelCatalogURLEnv overrides the remote built-in models.json URL.
const ModelCatalogURLEnv = "MOCHY_MODEL_CATALOG_URL"

// LaunchTokenEnv, when set, is the launch token instead of a random one.
const LaunchTokenEnv = "MOCHY_LAUNCH_TOKEN"

// SkillsDirsEnv overrides the default local skill directory (~/.agents/skills).
const SkillsDirsEnv = "SKILLS_DIRS"

// MemoriesDirEnv overrides the default local memory directory (~/.agents/memories).
const MemoriesDirEnv = "MOCHY_MEMORIES_DIR"

// TitleSummaryEnv controls background session title summarization ("on"/"off").
const TitleSummaryEnv = "MOCHY_TITLE_SUMMARY"

// PprofAddrEnv enables the loopback diagnostic pprof listener.
const PprofAddrEnv = "MOCHY_PPROF_ADDR"

// MetricsAddrEnv enables the loopback Prometheus /metrics listener.
const MetricsAddrEnv = "MOCHY_METRICS_ADDR"

// LogLevelEnv sets the desktop log level ("debug", "info", "warn", or "error").
const LogLevelEnv = "MOCHY_LOG_LEVEL"

// LogFormatEnv sets the desktop log format ("text" or "json").
const LogFormatEnv = "MOCHY_LOG_FORMAT"

// OTLPEndpointEnv sets the OTLP/HTTP trace exporter base endpoint.
const OTLPEndpointEnv = "MOCHY_OTLP_ENDPOINT"

// OTLPHeadersEnv sets comma-separated key=value OTLP exporter headers.
const OTLPHeadersEnv = "MOCHY_OTLP_HEADERS"

// OTLPServiceNameEnv sets the OTLP resource service.name.
const OTLPServiceNameEnv = "MOCHY_OTLP_SERVICE_NAME"

// config is the parsed command line.
type config struct {
	StateDir string
	// Listen empty is this install's own port (domain.DesktopListen), or
	// any free one when that is taken.
	Listen      string
	Timings     domain.Timings
	LaunchToken string
	// SkillsDirs is comma-separated local skill directories; empty defaults
	// to ~/.agents/skills at boot.
	SkillsDirs string
	// MemoriesDir is the local memory mirror/seed directory; empty defaults to
	// ~/.agents/memories at boot unless MemoriesDirDisabled is true.
	MemoriesDir string
	// MemoriesDirDisabled explicitly disables local memory mirroring and
	// seeding (set via --memories-dir="" or --memories-dir=off /
	// MOCHY_MEMORIES_DIR=off) while keeping database memory active.
	MemoriesDirDisabled bool
	// ModelCatalogURL is the remote models.json URL for live preset updates;
	// empty disables remote sync (e.g. in tests or when configured as "off").
	ModelCatalogURL string
	// Titles controls background session title summarization.
	Titles titlesdomain.Config
	// PprofAddr is the loopback address of the opt-in pprof listener; empty disables it.
	PprofAddr string
	// MetricsAddr is the loopback address of the opt-in Prometheus /metrics listener; empty disables it.
	MetricsAddr string
	// LogLevel is the slog level name (debug, info, warn, error); defaults to info.
	LogLevel string
	// LogFormat is the slog output format (text or json); defaults to text.
	LogFormat string
	// OTLP is the validated OTLP/HTTP trace exporter configuration; nil
	// disables outbound trace export.
	OTLP *otlp.Config
	// Mode overrides the launch mode ("web" or "local"); empty uses shell.json.
	Mode string
	// WebURL overrides the normalized remote server URL for online mode.
	WebURL string
	// Headless serves without windows, as tests and scripted runs do.
	Headless bool
}

// parseConfig reads the flags; the state dir and the timings default to
// their MOCHY_* environment variables.
func parseConfig(args []string, getenv func(string) string, stderr io.Writer) (config, error) {
	fs := flag.NewFlagSet("desktop", flag.ContinueOnError)
	fs.SetOutput(stderr)
	stateDir := fs.String("state-dir", defaultStateDir(getenv), "state directory (env "+StateDirEnv+")")
	listen := fs.String("listen", "", "loopback address to listen on (default: this install's own port, or any free one when it is taken)")
	skillsDirs := fs.String("skills-dirs", getenv(SkillsDirsEnv), "comma-separated local skill directories (env "+SkillsDirsEnv+"; default: ~/.agents/skills)")
	memoriesDir := fs.String("memories-dir", getenv(MemoriesDirEnv), "local memory directory (env "+MemoriesDirEnv+"; default: ~/.agents/memories)")
	modelCatalogURL := fs.String("model-catalog-url", getenv(ModelCatalogURLEnv), "remote models.json URL for live preset updates (env "+ModelCatalogURLEnv+"; empty uses default, 'off' disables)")
	titleSummary := fs.String("title-summary", getenv(TitleSummaryEnv), "background session title summarization (env "+TitleSummaryEnv+"; empty or 'on' enables, 'off' disables)")
	pprofAddr := fs.String("pprof-addr", getenv(PprofAddrEnv), "loopback address of a net/http/pprof listener (env "+PprofAddrEnv+"; empty serves none)")
	metricsAddr := fs.String("metrics-addr", getenv(MetricsAddrEnv), "loopback address of a Prometheus /metrics listener (env "+MetricsAddrEnv+"; empty serves none)")
	logLevel := fs.String("log-level", defaultOr(getenv(LogLevelEnv), "info"), "log level: debug, info, warn or error (env "+LogLevelEnv+")")
	logFormat := fs.String("log-format", defaultOr(getenv(LogFormatEnv), "text"), "log format: text or json (env "+LogFormatEnv+")")
	otlpEndpoint := fs.String("otlp-endpoint", "", "OTLP/HTTP trace exporter endpoint (env "+OTLPEndpointEnv+", OTEL_EXPORTER_OTLP_TRACES_ENDPOINT, OTEL_EXPORTER_OTLP_ENDPOINT); empty disables trace export")
	otlpHeaders := fs.String("otlp-headers", "", "comma-separated key=value headers for OTLP trace export (env "+OTLPHeadersEnv+", OTEL_EXPORTER_OTLP_TRACES_HEADERS, OTEL_EXPORTER_OTLP_HEADERS)")
	otlpServiceName := fs.String("otlp-service-name", "", "OTLP resource service.name (env "+OTLPServiceNameEnv+", OTEL_SERVICE_NAME; default: mochy-desktop)")
	mode := fs.String("mode", getenv(ModeEnv), "launch mode: web or local (env "+ModeEnv+")")
	webURL := fs.String("web-url", getenv(WebURLEnv), "remote server URL for online mode (env "+WebURLEnv+")")
	headless := fs.Bool("headless", false, "serve without windows")
	t := domain.DesktopTimings()
	for _, f := range []struct {
		name, env, usage string
		v                *time.Duration
	}{
		{"lease-ttl", "MOCHY_LEASE_TTL", "TTL of this process's liveness row: a crash is taken over once it lapses; renewed every TTL/3", &t.LivenessTTL},
		{"drain-grace", "MOCHY_DRAIN_GRACE", "how long a drain may take before it stops at the deadline", &t.DrainGrace},
		{"drain-probe-delay", "MOCHY_DRAIN_PROBE_DELAY", "not-ready wait at the start of the drain grace", &t.DrainProbeDelay},
	} {
		if v := getenv(f.env); v != "" {
			d, err := time.ParseDuration(v)
			if err != nil {
				return config{}, fmt.Errorf("desktop: %s: %w", f.env, err)
			}
			*f.v = d
		}
		fs.DurationVar(f.v, f.name, *f.v, f.usage+" (env "+f.env+")")
	}
	if err := fs.Parse(filterPlatformArgs(args, runtime.GOOS)); err != nil {
		return config{}, err
	}
	if fs.NArg() > 0 {
		return config{}, fmt.Errorf("desktop: unexpected arguments %q", fs.Args())
	}
	if err := t.Validate(); err != nil {
		return config{}, err
	}
	titlesEnabled, err := titlesdomain.ParseEnabled(*titleSummary)
	if err != nil {
		return config{}, fmt.Errorf("%w: %w", domain.ErrInvalidConfig, err)
	}
	if err := obspprof.CheckLoopbackAddr(*pprofAddr); err != nil {
		return config{}, fmt.Errorf("desktop: --pprof-addr: %w", err)
	}
	if _, _, err := parseLogOptions(*logLevel, *logFormat); err != nil {
		return config{}, err
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	otlpRaw := otlp.RawFromFlagsAndEnv(
		*otlpEndpoint, given["otlp-endpoint"],
		*otlpHeaders, given["otlp-headers"],
		*otlpServiceName, given["otlp-service-name"],
		"mochy-desktop",
		getenv,
	)
	otlpCfg, err := otlp.ResolveConfig(otlpRaw)
	if err != nil {
		return config{}, fmt.Errorf("%w: %w", domain.ErrInvalidConfig, err)
	}
	parsedMode := strings.TrimSpace(*mode)
	switch parsedMode {
	case "", string(modeWeb), string(modeLocal):
	default:
		return config{}, fmt.Errorf("%w: desktop: --mode must be web or local, got %q", domain.ErrInvalidConfig, parsedMode)
	}
	parsedWebURL := strings.TrimSpace(*webURL)
	if parsedWebURL != "" {
		norm, err := wsclient.NormalizeServer(parsedWebURL)
		if err != nil {
			return config{}, fmt.Errorf("%w: desktop: --web-url: %w", domain.ErrInvalidConfig, err)
		}
		parsedWebURL = norm
	}
	memoriesDirVal := strings.TrimSpace(*memoriesDir)
	memoriesDirDisabled := (given["memories-dir"] && memoriesDirVal == "") || strings.EqualFold(memoriesDirVal, "off")
	if memoriesDirDisabled {
		memoriesDirVal = ""
	}
	return config{
		StateDir:            *stateDir,
		Listen:              *listen,
		Timings:             t,
		LaunchToken:         getenv(LaunchTokenEnv),
		SkillsDirs:          *skillsDirs,
		MemoriesDir:         memoriesDirVal,
		MemoriesDirDisabled: memoriesDirDisabled,
		ModelCatalogURL:     *modelCatalogURL,
		Titles:              titlesdomain.Config{Enabled: titlesEnabled},
		PprofAddr:           *pprofAddr,
		MetricsAddr:         *metricsAddr,
		LogLevel:            *logLevel,
		LogFormat:           *logFormat,
		OTLP:                otlpCfg,
		Mode:                parsedMode,
		WebURL:              parsedWebURL,
		Headless:            *headless,
	}, nil
}

func defaultOr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// filterPlatformArgs drops OS-injected launch switches that are not desktop
// flags. On Windows, DCOM passes -Embedding or /Embedding when activating the
// registered toast notification LocalServer32 while Mochy is closed.
func filterPlatformArgs(args []string, goos string) []string {
	if goos != "windows" {
		return args
	}
	out := make([]string, 0, len(args))
	for _, a := range args {
		if strings.EqualFold(a, "-Embedding") || strings.EqualFold(a, "/Embedding") {
			continue
		}
		out = append(out, a)
	}
	return out
}

// defaultStateDir is UserConfigDir/mochy/desktop: the user's-machine client
// (cmd/mochy) keeps its pairing in UserConfigDir/mochy, so a desktop reset
// that removes its own directory leaves the pairing alone.
func defaultStateDir(getenv func(string) string) string {
	if v := getenv(StateDirEnv); v != "" {
		return v
	}
	if dir, err := os.UserConfigDir(); err == nil {
		return filepath.Join(dir, "mochy", "desktop")
	}
	return ".mochy"
}
