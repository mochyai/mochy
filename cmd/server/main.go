// Command server runs the server binary in the single or the cloud form.
// single: local identity, or OIDC logins when the deploy file enables
// auth, on a loopback listener, sqlite or PostgreSQL by DSN scheme, the
// engine's own wake-up transport or, on PostgreSQL, Redis by
// --hint-bus-url, localfs blobs or S3 by --blob-url, Firecrawl web search
// and fetch by --search-backend, and the Docker sandbox by --sandbox.
// cloud (--form=cloud) is the same binary on PostgreSQL, S3 and OIDC only,
// on any listen address, with model requests kept off private networks.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	// A cron monitor's zone resolves the same whether or not the host has
	// a time zone database.
	_ "time/tzdata"

	"github.com/mochyai/mochy/internal/blob/localfs"
	"github.com/mochyai/mochy/internal/blob/s3"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/host/app"
	hostdata "github.com/mochyai/mochy/internal/host/data"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/signal"
	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/builtin"
	"github.com/mochyai/mochy/internal/identity/local"
	"github.com/mochyai/mochy/internal/identity/oidc"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/model/data/catalogsync"
	"github.com/mochyai/mochy/internal/netguard"
	obspprof "github.com/mochyai/mochy/internal/obs/pprof"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/hintbus"
	"github.com/mochyai/mochy/internal/store/hintbus/redisbus"
	"github.com/mochyai/mochy/internal/store/pg"
	"github.com/mochyai/mochy/internal/store/sqlite"
)

// version is the build version GET /api/health reports, set with
// -ldflags "-X main.version=<commit>".
var version = "dev"

// Collect linked entries so a second registration cannot silently replace the first.
var deployments []configureExtension

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

// announcement is the one line written to stdout once the server serves;
// the launch token is the bearer every request must carry, empty when
// users log in through OIDC or a builtin password.
type announcement struct {
	Addr        string `json:"addr"`
	LaunchToken string `json:"launch_token"`
}

// run boots the server and blocks until the first SIGTERM or SIGINT has
// drained it. It returns the process exit code: 2 for a configuration
// error, 1 for a failure past it.
func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	cfg, err := parseConfigWith(args, getenv, stderr, deployments...)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	// The file's env section reaches the process as the old loader put it
	// there: only names the process left unset.
	for k, v := range cfg.Env {
		if os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
	logger, logFile, closeLog, err := openLog(cfg.Log, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "server: log:", err)
		return 1
	}
	defer closeLog()
	prev := slog.Default()
	slog.SetDefault(logger)
	defer slog.SetDefault(prev)
	for _, w := range cfg.Warnings {
		logger.Warn("server: config", "warning", w)
	}
	webDefault, off := webBackends(cfg.Search, cfg.Fetch)
	cfg.Disabled = append(cfg.Disabled, off...)
	for _, d := range cfg.Disabled {
		logger.Warn("server: part disabled", "part", d)
	}
	if cfg.CheckDelivery {
		return runCheckDelivery(ctx, cfg, stdout, stderr)
	}
	var pprofSrv *obspprof.Server
	if cfg.PprofAddr != "" {
		pprofSrv, err = startPprof(cfg.PprofAddr)
		if err != nil {
			logger.Error("server: pprof", "err", err)
			return 1
		}
		defer pprofSrv.Close()
		logger.Info("server: pprof", "addr", pprofSrv.Addr())
	}
	sd, err := hostdata.Open(cfg.StateDir)
	if err != nil {
		logger.Error("server: state dir", "err", err)
		return 1
	}
	idp := local.New()
	if cfg.LaunchToken != "" {
		if idp, err = local.WithToken(cfg.LaunchToken); err != nil {
			logger.Error("server: "+LaunchTokenEnv, "err", err)
			return 2
		}
	}
	clk := wallclock.Clock{}
	cat := catalog(app.IdentityProvider{Provider: idp, BootID: idp.BootID()}, builtinProvider(cfg, clk, logger), oidcProvider(cfg, clk, logger))
	switch cfg.Raw.Sandbox {
	case domain.SandboxDocker:
		cat.Exec = map[domain.SandboxProviderID]func(domain.DeploymentPlan) (execenv.Driver, error){
			domain.SandboxDocker: dockerSandbox(cfg.Sandbox, logger),
		}
	case domain.SandboxE2B:
		cat.Exec = map[domain.SandboxProviderID]func(domain.DeploymentPlan) (execenv.Driver, error){
			domain.SandboxE2B: e2bSandbox(cfg.E2B, logger),
		}
	}
	opt := wire.Options{Extension: cfg.Extension, Version: version, Deploy: cfg.Deploy, SkillsDirs: cfg.SkillsDirs,
		SiteURL: cfg.SiteURL, BaseURL: cfg.BaseURL, ModelAttachmentKey: cfg.ModelAttachmentKey, ModelEdge: cfg.ModelEdge,
		Web: webDefault, Memory: cfg.Memory, Titles: cfg.Titles, Machines: cfg.Machines, ClientExecutor: cfg.ClientExecutor, TrustedProxies: cfg.TrustedProxies,
		ModelCatalogURL: catalogsync.ResolveURL(cfg.ModelCatalogURL), OTLP: cfg.OTLP}
	if cfg.FrontendDir != "" {
		opt.Frontend = os.DirFS(cfg.FrontendDir)
	}
	if pprofSrv != nil {
		opt.OnMetrics = pprofSrv.SetMetrics
	}
	asm := wire.New(cat, sd, sd, opt)
	boot := app.NewBoot(cat, asm, clk)
	drain := app.NewDrain(boot.Process(), clk)

	running, err := signal.Serve(ctx, boot, drain, app.BootInput{Bin: domain.BinaryServer, Cfg: cfg.Raw}, func(r *app.Running) {
		plan := r.Proc.Plan()
		pprofAddr := cfg.PprofAddr
		if pprofSrv != nil {
			pprofAddr = pprofSrv.Addr()
		}
		metricsAddr := cfg.Raw.MetricsAddr
		previewAddr := cfg.Raw.PreviewListen
		if rt, ok := r.RT.(*wire.Runtime); ok {
			if rt.MetricsAddr() != "" {
				metricsAddr = rt.MetricsAddr()
			}
			if rt.PreviewAddr() != "" {
				previewAddr = rt.PreviewAddr()
			}
		}
		logger.Info("server: serving", "addr", r.RT.Addr(), "version", version, "form", plan.Form,
			"engine", plan.Engine, "hints", plan.Hints, "blob", plan.Blob, "blob_public_url", r.Caps.BlobPublicURL,
			"identity", r.Caps.Identity, "sandbox", plan.Sandbox, "web_search", r.Caps.WebSearch,
			"memory", r.Caps.Memory, "pairing", r.Caps.Pairing,
			"default_model", cfg.Deploy.DefaultModel, "deploy_channels", len(cfg.Deploy.Channels), "skills_dirs", cfg.SkillsDirs,
			"frontend", cfg.FrontendDir, "log_file", logFile.Path, "pprof", pprofAddr, "metrics", metricsAddr, "preview", previewAddr, "otlp", cfg.OTLP.RedactedEndpoint())
		a := announcement{Addr: r.RT.Addr()}
		if cfg.OIDC == nil && cfg.Builtin == nil {
			a.LaunchToken = idp.LaunchToken().Reveal()
		}
		line, _ := json.Marshal(a) // string-only struct always marshals
		fmt.Fprintln(stdout, string(line))
	}, nil)
	if running == nil {
		logger.Error("server: boot", "err", err)
		return 1
	}
	// Past the drain deadline the process exits at once with 1, as a crash
	// would: the release may still run, and the leases hand what it left to
	// the next process. Close is never deferred here, so no second wait
	// follows.
	if err != nil && !errors.Is(err, signal.ErrPastDeadline) {
		logger.Error("server: drain", "err", err)
	}
	logger.Info("server: stopped: " + string(running.Proc.Reason()))
	if err != nil {
		return 1
	}
	return 0
}

// builtinProvider builds the single-password identity provider over the
// store's sessions once the store opens; nil when MOCHY_PASSWORD is unset.
func builtinProvider(cfg config, clk kernel.Clock, log *slog.Logger) func(domain.RawConfig, identity.BuiltinDeps) (app.IdentityProvider, error) {
	if cfg.Builtin == nil {
		return nil
	}
	return func(_ domain.RawConfig, d identity.BuiltinDeps) (app.IdentityProvider, error) {
		p, err := builtin.New(*cfg.Builtin, builtin.Deps{Sessions: d.Sessions, Clock: clk, Log: log})
		if err != nil {
			return app.IdentityProvider{}, err
		}
		return app.IdentityProvider{Provider: p}, nil
	}
}

// oidcProvider builds the OIDC identity over the store's sessions and login
// states once the store opens; nil when the config serves the local identity.
func oidcProvider(cfg config, clk kernel.Clock, log *slog.Logger) func(domain.RawConfig, identity.BuiltinDeps) (app.IdentityProvider, error) {
	if cfg.OIDC == nil {
		return nil
	}
	return func(raw domain.RawConfig, d identity.BuiltinDeps) (app.IdentityProvider, error) {
		p, err := oidc.New(*cfg.OIDC, oidc.Deps{
			Sessions: d.Sessions,
			States:   d.LoginStates,
			Clock:    clk,
			HTTP:     oidcHTTPClient(raw.Form),
			Log:      log,
		})
		if err != nil {
			return app.IdentityProvider{}, err
		}
		return app.IdentityProvider{Provider: p, Admins: cfg.Admins}, nil
	}
}

// oidcHTTPClient guards IdP traffic through netguard so cloud metadata,
// link-local, multicast, broadcast, unspecified, and reserved addresses are
// always refused, while still allowing operator-configured private/loopback IdPs.
func oidcHTTPClient(form domain.Form) *http.Client {
	policy := netguard.Policy{AllowPrivate: true, AllowLoopback: true}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		var proxyURL *url.URL
		if form != domain.FormCloud {
			u, err := http.ProxyFromEnvironment(&http.Request{URL: &url.URL{Scheme: "https", Host: addr}})
			if err != nil {
				return nil, err
			}
			proxyURL = u
		}
		return netguard.Dialer(policy, proxyURL)(ctx, network, addr)
	}
	return &http.Client{Transport: tr}
}

// catalog registers the providers this binary links: both store engines,
// the Redis hint bus, localfs, s3, the prebuilt local identity and, when
// configured, OIDC; run adds the Docker sandbox when it is configured.
func catalog(idp app.IdentityProvider, builtinp, oidcp func(domain.RawConfig, identity.BuiltinDeps) (app.IdentityProvider, error)) app.ProviderCatalog {
	cat := app.ProviderCatalog{
		Store: map[domain.EngineKind]func(hintbus.New) func(context.Context, string, []store.Migrations) (store.DB, error){
			domain.EngineSQLite: sqlite.OpenWith,
			domain.EnginePG:     pg.OpenWith,
		},
		// Redis carries the Hints only when the config names it; without a
		// hint bus URL the store keeps the engine's own transport.
		Bus: map[domain.HintTransport]func(domain.RawConfig) (hintbus.New, error){
			domain.HintRedis: func(cfg domain.RawConfig) (hintbus.New, error) { return redisbus.New(cfg.HintBusURL) },
		},
		Blob: map[domain.BlobKind]func(domain.RawConfig) (app.BlobProvider, error){
			domain.BlobLocalFS: func(cfg domain.RawConfig) (app.BlobProvider, error) {
				s, err := localfs.New(localfs.Config{Root: cfg.BlobDir, BaseURL: app.BlobPath})
				if err != nil {
					return app.BlobProvider{}, err
				}
				return app.BlobProvider{Store: s, Handler: s.Handler(), Closer: s}, nil
			},
			// Clients reach S3 directly or through a proxy, so there is no handler.
			domain.BlobS3: func(cfg domain.RawConfig) (app.BlobProvider, error) {
				s, err := s3.New(context.Background(), s3.Config{
					URL: cfg.BlobURL, PresignEndpoint: cfg.PresignEndpoint, PresignPublicOrigin: cfg.PresignPublicOrigin,
				})
				if err != nil {
					return app.BlobProvider{}, err
				}
				return app.BlobProvider{Store: s, Bucket: s.Bucket(), KeyPrefix: s.Prefix()}, nil
			},
		},
		Identity: map[domain.IdentityKind]func(domain.RawConfig, identity.BuiltinDeps) (app.IdentityProvider, error){
			domain.IdentityLocal: func(domain.RawConfig, identity.BuiltinDeps) (app.IdentityProvider, error) {
				return idp, nil
			},
		},
	}
	if builtinp != nil {
		cat.Identity[domain.IdentityBuiltin] = builtinp
	}
	if oidcp != nil {
		cat.Identity[domain.IdentityOIDC] = oidcp
	}
	return cat
}
