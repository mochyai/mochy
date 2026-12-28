package wire

import (
	"context"
	"net"
	"net/url"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	agentapp "github.com/mochyai/mochy/internal/agent/app"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxtool "github.com/mochyai/mochy/internal/inbox/tool"
	monitortool "github.com/mochyai/mochy/internal/monitor/tool"
	"github.com/mochyai/mochy/internal/netguard"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/run/delegatetool"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
	titlestool "github.com/mochyai/mochy/internal/titles/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
	"github.com/mochyai/mochy/internal/tools/web/httpfetch"
	"github.com/mochyai/mochy/internal/tools/web/modelsearch"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	"golang.org/x/net/http/httpproxy"
)

// buildTools registers the general tools over the cloud files and the
// execution service (the shell tools' sessions and reads), the cloud and
// object tools over the cloud space, the web tools on the search settings
// (opt.Web as the deployment default, the direct fetcher behind the dial
// guard last), the inbox ask tool, the environment tools and the monitor
// tools, whose stopper TaskStop also reaches.
func (s *stack) buildTools(ctx context.Context, plan hostdomain.DeploymentPlan, opt Options, env toolsapp.EnvDeps, world *envapp.ResolveWorld) error {
	allow := opt.WebAllowPrivate || plan.Cfg.WebFetchAllowPrivate
	direct, err := httpfetch.New(httpfetch.Config{Dial: envDialer(netguard.Policy{AllowPrivate: allow}),
		MaxRedirects: toolsdomain.FetchRedirects, Timeout: toolsdomain.FetchTimeout})
	if err != nil {
		return err
	}
	s.Web, err = toolsapp.NewWeb(toolsapp.WebDeps{Repo: s.web, Models: s.Model.Models,
		Model: modelsearch.Provider{Router: s.Model.Router}, Hosted: hostedForUsers(),
		Default: opt.Web, Direct: direct})
	if err != nil {
		return err
	}
	bg := execapp.NewToolExecs(s.Exec)
	var cloudSpace toolsapp.CloudSpace
	if !opt.DisableCloudSpace {
		cloudSpace = s.Files.Space
	}
	tools := toolsapp.GeneralTools(toolsapp.GeneralDeps{
		Images: s.Files.Keys, CloudSpace: cloudSpace, Conversation: s.Conv,
		Sessions: bg, Reads: bg, Notices: inboxapp.NewPendingNotice(s.Inbox), Worlds: s.Worlds, Resolve: world, Clock: s.Clock,
		TaskStopper: monitortool.Stopper{Svc: s.Monitor}, MaxFileSize: plan.Cfg.MaxFileSize,
		LocalMemoryRoot: s.memRoot,
	})
	tools = append(tools, toolsapp.NewWebTools(s.Web)...)
	reads := s.sessionReads()
	tools = append(tools, delegatetool.ListSessions{Reads: reads}, delegatetool.ReadSession{Reads: reads}, inboxtool.AskUser{Policy: askPolicy(plan.Timings())}, s.AgentCfg.skillTool(),
		delegatetool.New(runapp.NewDelegations(s.Runs, s.Conv)), delegatetool.SendMessage{})
	tools = append(tools, toolsapp.EnvTools(env)...)
	tools = append(tools, toolsapp.ImageTools(toolsapp.ImageDeps{
		Images:        s.Files.Keys,
		CloudSpace:    cloudSpace,
		Conversation:  s.Conv,
		Models:        s.Model.Models,
		ImageSettings: s.Model.Settings,
		Runner:        s.Model.Router,
		Clock:         s.Clock,
	})...)
	tools = append(tools, monitortool.Tools(s.Monitor)...)
	tools = append(tools, titlestool.New(s.Titles))
	s.Tools, err = toolsapp.RegisterTools(ctx, toolsapp.Deps{Clock: s.Clock, Worlds: s.Worlds, Deferrer: s.Worlds, Resolve: world, Images: s.Files.Keys, YieldAfter: toolsdomain.ExecYieldDefault}, tools)
	return err
}

func (s *stack) sessionReads() runapp.SessionReads {
	return runapp.SessionReads{
		DB:           s.DB,
		Exec:         s.Exec,
		Inbox:        s.InboxSvc,
		Activity:     actapp.NewGetSessions(s.Activity.SessionEntries),
		Conversation: s.Conv,
		EnvBranches:  s.Env.Branches,
	}
}

// buildDriver is run's loop Driver on the lower services and its writes
// on tx's stores. The tool catalog checks for file changes before each model call.
func (s *stack) buildDriver(tx runapp.Stores, world *envapp.ResolveWorld) *loopapp.Driver {
	var cloudSpace loopapp.CloudSpace
	if !s.disableCloudSpace {
		cloudSpace = s.Files.Space
	}
	p := loopapp.Ports{
		History:     s.Conv,
		Inputs:      s.InboxSvc,
		Settlements: loopapp.Settlements{Inbox: s.InboxSvc, Exec: s.Exec},
		Tools:       s.Tools,
		Worlds:      world,
		Execs:       execapp.NewToolExecs(s.Exec),
		Models:      s.Model.Router,
		Attachments: s.Files.Keys,
		Files:       s.Tools,
		DB:          s.DB,
		Catalog:     agentapp.NewLiveCatalog(s.Agents, s.AgentCfg.Global, s.AgentCfg.User),
		ImageModels: s.Model.Models,
		CloudSpace:  cloudSpace,
		Usage:       usageapp.NewRunUsage(s.Model.Usage),
		EnvBranches: s.Env.Branches,
		EnvBinder:   environmentdata.Binder(s.DB),
		EnvResolver: world,
	}
	opts := loopapp.Options{
		Registry:             s.Registry,
		Clock:                s.Clock,
		Batches:              s.Batches,
		EpochContributors:    s.epochContributors(),
		RunScopeContributors: s.runScopeContributors(),
		HostScope:            s.memoryDir,
		Metrics:              s.metrics,
		Tracer:               s.tracer,
	}
	if s.Memory != nil {
		opts.RebakePolicy = loopdomain.ScopeRebakePolicy
	}
	return loopapp.NewDriver(p, tx.Loop(), toolrt.Exec(s.Tools.Execute), opts)
}

// epochContributors are memory's static epoch fragments where memory is on.
func (s *stack) epochContributors() []loopapp.EpochContributor {
	if s.Memory == nil {
		return nil
	}
	return []loopapp.EpochContributor{s.Memory}
}

// runScopeContributors are memory's per-attempt world override, path policy,
// and maintenance allowlist contributors where memory is on.
func (s *stack) runScopeContributors() []loopapp.RunScopeContributor {
	if s.Memory == nil {
		return nil
	}
	return []loopapp.RunScopeContributor{s.Memory}
}

// envDialer freezes the environment at assembly and applies NO_PROXY to
// each target before sending it through the IP guard. HTTP_PROXY remains
// the fallback for WebFetch, which upgrades initial URLs to HTTPS.
func envDialer(policy netguard.Policy) func(context.Context, string, string) (net.Conn, error) {
	cfg := httpproxy.FromEnvironment()
	if cfg.HTTPSProxy == "" {
		cfg.HTTPSProxy = cfg.HTTPProxy
	}
	proxy := cfg.ProxyFunc()
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		u, err := proxy(&url.URL{Scheme: "https", Host: addr})
		if err != nil {
			return nil, err
		}
		return netguard.Dialer(policy, u)(ctx, network, addr)
	}
}
