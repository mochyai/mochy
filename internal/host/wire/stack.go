package wire

import (
	"context"
	memoryapp "github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	monitorapp "github.com/mochyai/mochy/internal/monitor/app"
	titlesapp "github.com/mochyai/mochy/internal/titles/app"
	"io"
	"log/slog"
	"net"
	"strconv"
	"sync"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentsql "github.com/mochyai/mochy/internal/agent/data/sql"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/egress"
	egressdata "github.com/mochyai/mochy/internal/egress/data"
	"github.com/mochyai/mochy/internal/egress/direct"
	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/environment/previewproxy"
	"github.com/mochyai/mochy/internal/execenv"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	execworker "github.com/mochyai/mochy/internal/execution/worker"
	"github.com/mochyai/mochy/internal/host/app"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/hostui"
	identityapp "github.com/mochyai/mochy/internal/identity/app"
	identitydata "github.com/mochyai/mochy/internal/identity/data"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdata "github.com/mochyai/mochy/internal/inbox/data"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	msgwire "github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/obs"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	toolsdata "github.com/mochyai/mochy/internal/tools/data"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	usageworker "github.com/mochyai/mochy/internal/usage/worker"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
)

// stack is every native store and use case of one process, built on one DB.
type stack struct {
	extension ExtensionRuntime
	DB        store.DB
	Clock     kernel.Clock
	// Registry is the one msg/wire Extras registry (D-int-63).
	Registry *msgwire.Registry
	// Kinds is the work kind table storesql reads; Assemble fills it with
	// RegisterKinds before the worker starts.
	Kinds *workapp.Registry
	// Batches is the process's send-now registry of tool batches.
	Batches *loopapp.Batches
	Work    *workdata.Store
	// Queue is work's in-Tx commands every other context queues, wakes,
	// voids and ends items with.
	Queue *workapp.Queue
	// WorkProc is work's in-process state: the worker's claim loop and
	// admission's local first-attempt claim share its slots.
	WorkProc *workapp.Process
	Jobs     Jobs

	Conversation *conversationdata.Store
	// Conv is conversation's Service on that store, what other contexts
	// bind and read conversation through.
	Conv      *convapp.Service
	Runs      *runapp.Runs
	ExecStore *executiondata.Store
	Exec      *execapp.Service
	Inbox     *inboxdata.Store
	// InboxSvc is inbox's Service on that store, what other contexts bind
	// and read inbox through.
	InboxSvc *inboxapp.Service
	// convTx and inboxTx are what conversation's and inbox's standalone
	// commands open their own Tx with: each Tx folds its list changes last.
	convTx             convapp.Deps
	inboxTx            inboxapp.Deps
	Env                envapp.Repos
	ResolveWorld       *envapp.ResolveWorld
	Lifecycle          *envapp.Lifecycle
	sandboxReconcileMu sync.Mutex
	sandboxReconciled  bool
	Previews           *envapp.Previews
	PreviewOrigin      *previewproxy.OriginResolver
	PreviewHandler     *previewproxy.Handler
	Agents             *agentsql.Store
	AgentCfg           agentStack
	Model              *modelStack
	Machine            *machineStack
	ClientExec         *clientExecStack
	Worlds             execenv.Registry
	Tools              *toolsapp.Catalog
	// Web is the web settings use cases and each call's resolution of who
	// searches and fetches; web stores the settings it reads.
	Web *toolsapp.Web
	web *toolsdata.Web
	// Activity is the list projection; Feed its one account stream, shared
	// by the native and the old route.
	Activity *activitydata.Store
	Feed     *actapp.FollowFeed
	Files    *filesStack
	// Profiles are the user's own profile: its avatar in blob storage, its
	// time zone, which monitor reads too.
	Profiles *identityapp.Profiles
	// Memory is nil where the deployment has memory off or has neither a local
	// memory directory nor a cloud space. memRoot is set only when MemoryDir
	// is configured.
	memRoot   *localroot.Root
	memoryDir string
	Memory    *memoryapp.Service
	Monitor   *monitorapp.Service
	Titles    *titlesapp.Service

	Admission *runapp.Admission
	Configs   *runapp.Configs
	// Imports is conversation's import, at the deployment's limit.
	Imports   *convapp.Import
	SendNow   *runapp.SendNow
	Queries   *runapp.Queries
	Questions *inboxapp.Questions
	// Environments are the user's paths onto their environments; upload
	// bounds one upload into one, and origins are the terminal's.
	Environments *envapp.UserEnvironments
	upload       int64
	origins      []string
	// screen is the server's own host's screen; nil where pages are shown
	// on other devices.
	screen *hostui.Screen
	// ownHost: this server's own host is one of its machines (desktop).
	ownHost bool
	// sandbox is the deployment's sandbox plan; its Provider is "" without
	// one.
	sandbox envapp.SandboxPlan
	// disableCloudSpace turns off cloud space tools, routes, user skills, and
	// cloud space identity for this process.
	disableCloudSpace bool

	// deleteBranch deletes a branch and stops its executions in one Tx.
	deleteBranch runapp.DeleteBranch
	metrics      *obs.Metrics
	tracer       *obs.Tracer
	drain        chan struct{}
	drainOnce    sync.Once
}

// StartDrain makes running attempts yield at their next boundary.
func (s *stack) StartDrain() { s.drainOnce.Do(func() { close(s.drain) }) }

// RunBatcher runs execution's stream batcher until ctx ends.
func (s *stack) RunBatcher(ctx context.Context) {
	if err := s.ExecStore.Batcher().Run(ctx); err != nil {
		slog.ErrorContext(ctx, "execution: final stream flush", "err", err)
	}
}

// buildStack constructs the stores and use cases in dependency order:
// work (L1) is built first, execution (L2) on work's queue, then higher-layer
// attempt-end and terminal hooks are registered before sealing work.
func buildStack(ctx context.Context, db store.DB, keys Keys, plan hostdomain.DeploymentPlan, cat app.ProviderCatalog, opt Options, install string, metrics *obs.Metrics, tracer *obs.Tracer) (*stack, error) {
	s := &stack{DB: db, Clock: wallclock.Clock{},
		Registry: msgwire.NewRegistry(), Kinds: workapp.NewRegistry(), Batches: loopapp.NewBatches(),
		metrics: metrics, tracer: tracer, drain: make(chan struct{})}
	if err := protocol.RegisterExtras(s.Registry); err != nil {
		return nil, err
	}
	s.Registry.OnWriteDrop(logWriteDrop(slog.Default()))
	es, err := executiondata.New(db, executiondata.BatchOptions{RunsAtCut: plan.Flush == hostdomain.FlushAtCut})
	if err != nil {
		return nil, err
	}
	s.ExecStore = es
	s.Work = workdata.New(db, workdata.Options{Kinds: s.Kinds.Spec})
	s.Queue = workapp.NewQueue(s.Work, s.Clock)
	s.Queue.SetMetrics(metrics)
	wopt := workOptions()
	wopt.Metrics = metrics
	wopt.Tracer = tracer
	s.WorkProc = workapp.NewProcess(db.Process(), wopt)
	execSvc, err := execapp.New(execapp.Deps{Tx: db, Bind: es.Bind, Leases: db.Leases(), Holds: db.Process(), Batcher: es.Batcher(), Tail: es, Hints: db.Hints(),
		Work: s.Queue, Clock: s.Clock, Runs: es.Runs(), HiddenRunKinds: rundomain.LegacyHiddenRunKinds()})
	if err != nil {
		return nil, err
	}
	s.Exec = execSvc
	// The attempt-end hooks in list order: execution first, then usage.
	// run.attempt ends its own attempts with the same chain.
	ends := []workapp.AttemptEndHook{
		execworker.AttemptEnd(s.Exec, es),
		usageworker.AttemptEnd,
	}
	s.Work.RegisterAttemptEnd(ends...)
	s.Work.RegisterAttemptEnd(execworker.PurgeChain(s.Queue))
	s.Work.RegisterOwnAttemptEnd(runapp.KindAttempt, workapp.Chain(ends...))
	s.Conversation = conversationdata.New(db, s.Registry)
	s.Conv = convapp.NewService(s.Conversation.Bind, s.Conversation)
	s.Runs = runapp.NewRuns(s.Exec)
	s.Inbox = inboxdata.New(db)
	s.InboxSvc = inboxapp.NewService(s.Inbox.Bind, s.Inbox)
	s.Env = environmentdata.New(db)
	s.Agents = agentsql.New(db, s.Clock)
	s.Activity = activitydata.New(db)
	s.Feed = actapp.NewFollowFeed(s.Activity, s.Activity, s.Clock, actapp.DefaultCoalesce)
	defer func() {
		if err != nil {
			s.releaseBlob()
		}
	}()
	if opt.Memory.Enabled && plan.Cfg.MemoryDir != "" {
		gate := memoryapp.NewLocalFenceGate(db, memorydata.ReadBinder(db))
		if s.memRoot, err = localroot.Open(plan.Cfg.MemoryDir, opt.MemoryLockDir, gate); err != nil {
			return nil, err
		}
		s.memoryDir = s.memRoot.CanonicalDir()
	}
	fs, err := buildFiles(db, plan, cat, s.Queue, s.Clock, keys.FilesPut, opt)
	if err != nil {
		return nil, err
	}
	s.Files = fs
	s.Conv.WithFiles(s.Files.Keys.Refs(), opt.DisableCloudSpace)
	s.Profiles = identityapp.NewProfiles(identitydata.NewAccounts(db), identitydata.NewAvatars(fs.Blob.Store), slog.Default())
	s.disableCloudSpace = opt.DisableCloudSpace
	var userSkills agentapp.UserSkills
	if !opt.DisableCloudSpace {
		userSkills = s.Files.userSkills()
	}
	s.AgentCfg = agentStack{Global: openSkills(opt.SkillsDirs), User: userSkills, deploy: opt.Deploy}
	if s.Machine, err = buildMachine(db, keys, s.Clock, opt.Machines, opt.SiteURL, opt.TrustedProxies); err != nil {
		return nil, err
	}
	if s.ClientExec, err = buildClientExec(db, keys, s.Clock, opt.ClientExecutor); err != nil {
		return nil, err
	}
	server := serverSender(plan, s.Clock)
	if s.Model, err = buildModel(db, keys, server, s.Clock, opt.Deploy, opt.SiteURL, opt.ModelCatalogURL, s.Machine.Service, s.Machine.sender(s.Clock),
		s.ClientExec.sender(s.Clock), s.Files.Keys, s.Files.Keys.ModelURLReachable(), opt.RetryBackoff, metrics, tracer); err != nil {
		return nil, err
	}
	if build := opt.Extension.Build; build != nil {
		posCredited := usageapp.NewPositiveCreditedChannels(s.Model.Usage)
		s.extension, err = build(ctx, ExtensionDeps{
			DB: db, Clock: s.Clock, Channels: s.Model.Metered,
			DeploymentChannels:       s.Model.System.Keys(),
			ChannelCurrencies:        s.Model.System.Currencies(),
			ChannelBalances:          s.Model.System.BalanceKeys(),
			AccountTimeZone:          s.Profiles.TimeZone,
			PositiveCreditedChannels: posCredited.Do,
			Credit:                   s.Model.Ledger.Credit, Debit: s.Model.Ledger.Debit,
			Sender: server, Queue: s.Queue, Kinds: s.Kinds,
			TrustedProxies: opt.TrustedProxies,
		})
		if err != nil {
			return nil, err
		}
		if s.extension.ChannelGate != nil {
			s.Model.System.SetGate(s.extension.ChannelGate)
		}
		if s.extension.OnTimeZoneChanged != nil {
			s.Profiles.SetTimeZoneHook(s.extension.OnTimeZoneChanged)
		}
	}
	if s.Worlds, err = newExecRegistry(s.Machine.Provider.Driver(), cat, plan); err != nil {
		return nil, err
	}
	if err = s.buildEnvironment(db, plan, opt); err != nil {
		return nil, err
	}
	if s.web, err = toolsdata.New(db, keys.KeyID, keys.WebCred); err != nil {
		return nil, err
	}
	tx := runapp.Stores{Tx: db, Leases: db.Leases(), Process: db.Process(), Hints: db.Hints(), Clock: s.Clock,
		Away: askPolicy(plan.Timings()), Conversation: s.Conv, FileRefs: s.Files.Keys.Refs(),
		Runs: s.Runs, BindRuns: s.Runs.Bind, Exec: s.Exec, Inbox: s.InboxSvc, Work: s.Queue, Models: s.Model.Router,
		Claim: s.localClaim(), Env: environmentdata.Binder(db), Agent: s.Agents.Bind,
		EnvBranches: s.Env.Branches, HasSandbox: s.sandbox.Runs(), WorldHolds: s.Lifecycle.Bind, EnvLifecycle: s.Lifecycle, Activity: s.Activity.Bind,
		Metrics: metrics}
	s.deleteBranch = runapp.NewDeleteBranch(tx.DeleteDeps())
	s.convTx, s.inboxTx = tx.ConvDeps(), tx.InboxDeps()
	s.buildTitles(opt.Titles)
	if opt.Titles.Enabled {
		tx.RunStarted = append(tx.RunStarted, s.Titles.OnRunStarted)
	}
	if err = s.buildUseCases(ctx, tx, plan, opt, install); err != nil {
		return nil, err
	}
	s.Work.Seal()
	return s, nil
}

func serverSender(plan hostdomain.DeploymentPlan, clock kernel.Clock) egress.Sender {
	return direct.New(egressdata.New(egressdata.WithClock(clock)), egressdomain.NetPolicy{
		BlockPrivateNetworks: plan.Egress.BlockPrivateNetworks,
	})
}

// releaseBlob closes what a stack that will not run opened.
func (s *stack) releaseBlob() {
	for _, c := range s.closers() {
		if err := c.Close(); err != nil {
			slog.Warn("closing failed stack", "err", err)
		}
	}
}

// closers are what the stack releases, in order.
func (s *stack) closers() []io.Closer {
	var out []io.Closer
	if s.Files != nil && s.Files.Blob.Closer != nil {
		out = append(out, s.Files.Blob.Closer)
	}
	if s.memRoot != nil {
		out = append(out, s.memRoot)
	}
	return out
}

// askPolicy is the away policy questions are asked with.
func askPolicy(t hostdomain.Timings) inboxdomain.AwayPolicy {
	return inboxdomain.AwayPolicy{AwayTimeout: t.AskAwayOrDefault(), EngagedTimeout: t.AskEngaged}
}

// buildEnvironment wires Lifecycle, Previews, and OriginResolver on db and the
// plan's sandbox/preview policy.
func (s *stack) buildEnvironment(db store.DB, plan hostdomain.DeploymentPlan, opt Options) error {
	worldsRepo := environmentdata.NewWorldsRepo(db)
	providerStateRepo := environmentdata.NewProviderStateRepo(db)
	previewsRepo := environmentdata.NewPreviewsRepo(db)

	var sandboxDriver execenv.Driver
	if plan.Sandbox != "" {
		sandboxDriver = s.Worlds[string(plan.Sandbox)]
	}
	profiles := make([]envdomain.Profile, 0, len(plan.SandboxPolicy.AllowedProfiles))
	for _, p := range plan.SandboxPolicy.AllowedProfiles {
		profiles = append(profiles, envdomain.Profile(p))
	}
	tiers := make([]envdomain.CapabilityTier, 0, len(plan.SandboxPolicy.AllowedTiers))
	for _, t := range plan.SandboxPolicy.AllowedTiers {
		tiers = append(tiers, envdomain.CapabilityTier(t))
	}
	s.sandbox = envapp.SandboxPlan{Gate: s.extension.SandboxGate, Provider: string(plan.Sandbox), Auth: plan.Authenticates()}
	s.Lifecycle = envapp.NewLifecycle(envapp.LifecycleConfig{
		Plan:                       s.sandbox,
		DB:                         db,
		Worlds:                     worldsRepo,
		ProviderState:              providerStateRepo,
		Previews:                   previewsRepo,
		BranchAccess:               s.branchAccess(),
		BackfillBranch:             environmentdata.BackfillBranchFocusWorldID,
		Driver:                     sandboxDriver,
		Clock:                      s.Clock,
		Log:                        slog.Default(),
		AllowedProfiles:            profiles,
		AllowedTiers:               tiers,
		RequireFirewallForIsolated: plan.SandboxPolicy.RequireFirewall,
		IdleSleepAfter:             plan.SandboxPolicy.IdleSleepAfter,
		IsolatedIdleSleepAfter:     plan.SandboxPolicy.IsolatedIdleSleepAfter,
		IsolatedReclaimAfter:       plan.SandboxPolicy.IsolatedReclaimAfter,
	})

	listenPort := parseListenPort(plan.Cfg.Listen)
	previewPort := parseListenPort(plan.SandboxPolicy.PreviewListen)
	siteURLs := []string{plan.Cfg.SiteURL, plan.Cfg.BaseURL}
	if siteURLs[0] == "" {
		siteURLs[0] = opt.SiteURL
	}
	if siteURLs[1] == "" {
		siteURLs[1] = opt.BaseURL
	}
	var originMode previewproxy.OriginMode
	switch plan.SandboxPolicy.PreviewOrigin {
	case hostdomain.PreviewOriginDomain:
		originMode = previewproxy.OriginDomain
	case hostdomain.PreviewOriginDedicatedPort:
		originMode = previewproxy.OriginDedicatedPort
	case hostdomain.PreviewOriginLoopback:
		originMode = previewproxy.OriginLoopback
	default:
		originMode = previewproxy.OriginDisabled
	}
	originRes, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{
		Mode:                       originMode,
		PreviewDomain:              plan.SandboxPolicy.PreviewDomain,
		AllowSameRegistrableDomain: plan.Form == hostdomain.FormSingle,
		SiteURLs:                   siteURLs,
		PreviewPort:                previewPort,
		ListenPort:                 listenPort,
	})
	if err != nil {
		return err
	}
	s.PreviewOrigin = originRes
	var authURL func(previewID, ticket, requestHost string) (string, error)
	if originMode != previewproxy.OriginDisabled {
		authURL = originRes.AuthURL
	}
	s.Previews = envapp.NewPreviews(envapp.PreviewsConfig{
		DB:              db,
		Store:           previewsRepo,
		Lifecycle:       s.Lifecycle,
		Machines:        s.Machine.Service,
		SelfListenPort:  listenPort,
		SelfPreviewPort: previewPort,
		AuthURL:         authURL,
		Clock:           s.Clock,
	})
	return nil
}

func parseListenPort(addr string) uint16 {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, err := strconv.ParseUint(p, 10, 16)
	if err != nil {
		return 0
	}
	return uint16(n)
}
