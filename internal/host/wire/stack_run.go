package wire

import (
	"context"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	"net/url"
	"slices"
	"strings"

	agentapp "github.com/mochyai/mochy/internal/agent/app"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/hostui"
	inboxworker "github.com/mochyai/mochy/internal/inbox/worker"
	memoryapp "github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	runapp "github.com/mochyai/mochy/internal/run/app"
	runworker "github.com/mochyai/mochy/internal/run/worker"
	"github.com/mochyai/mochy/internal/store"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// buildUseCases builds environment, the monitor, tools, admission, memory, the
// loop, run and the job use cases on the stores, and adds run's, memory's and
// the monitor's hooks to terminal.
func (s *stack) buildUseCases(ctx context.Context, tx runapp.Stores, plan hostdomain.DeploymentPlan, opt Options,
	install string, terminal map[workdomain.KindName]workapp.TerminalHook) error {
	machines := s.Machine.Service
	apply := envapp.NewApplyMountApproval(s.Machine.Service, machines, s.DB, environmentdata.Binder(s.DB), s.Clock)
	s.Questions = tx.Questions()
	sandbox := s.sandbox
	world, err := envapp.NewResolveWorld(s.Env, envapp.Worlds(s.Worlds), sandbox, machines,
		s.Machine.Service, s.Clock)
	if err != nil {
		return err
	}
	world.WithLifecycle(s.Lifecycle).WithHints(s.DB.Hints()).WithReadBinder(environmentdata.ReadBinder(s.DB))
	s.ResolveWorld = world
	sandboxes := envapp.NewSandboxes(sandbox, envapp.Worlds(s.Worlds), s.Env)
	if sandboxes != nil {
		sandboxes.WithLifecycle(s.Lifecycle)
	}
	s.buildMonitor(tx, world, terminal)
	s.Environments = envapp.NewUserEnvironments(sandboxes, s.Machine.Service).WithMachines(s.Worlds[envapp.MachineProvider]).WithLifecycle(s.Lifecycle)
	s.upload, s.origins = plan.Cfg.MaxFileSize, terminalOrigins(opt.SiteURL, opt.BaseURL)
	if opt.HostUI != nil {
		s.screen = hostui.NewScreen(opt.HostUI)
	}
	s.ownHost = opt.LocalMachine != nil
	env := toolsapp.EnvDeps{
		Use:       envapp.NewUseMachine(s.Machine.Service, s.Env, machines, sandbox, s.Questions, apply, s.Clock),
		Current:   world,
		List:      envapp.NewListMachines(s.Machine.Service, s.Env, machines, sandbox),
		Sandboxes: sandboxes,

		Previews: s.Previews,
	}
	s.buildMemoryCards(opt.Memory, plan.Cfg.MemoryDir, install, opt.DisableCloudSpace)
	if err := s.buildTools(ctx, plan, opt, env, world); err != nil {
		return err
	}
	s.AgentCfg.opts = s.agentOptions()
	resolve := agentapp.NewResolveRunConfig(s.Agents, s.DB, s.Agents.Bind, s.Model.Models,
		s.Tools, s.AgentCfg.Global, s.AgentCfg.User,
		slices.Concat(s.AgentCfg.opts, []agentapp.Option{agentapp.WithReadBinder(s.Agents.BindRead)})...)
	selections := agentapp.NewBranchSelectionService(resolve, s.DB, s.Agents.Bind, s.Clock)
	branches := s.Conv
	cfg := runapp.Configs{Agents: resolve, Selections: selections, Runs: s.Runs, FgWindow: opt.FgWindow}
	s.Configs = &cfg
	access := s.branchAccess()
	s.Admission = runapp.NewAdmission(s.Runs, branches, cfg, tx, s.Files.Keys, s.Model.Models,
		runapp.WithFirstAttempt(s.localClaim()), runapp.WithMounts(envapp.NewSessionMachine(s.Env, access, machines, s.Clock).WithSandbox(sandbox)),
		runapp.WithCloudSpace(!opt.DisableCloudSpace),
		runapp.WithBranchAccess(access))
	s.buildMemory(opt.Memory, terminal)
	if s.Memory != nil {
		tx.RunEnded = append(tx.RunEnded, s.Memory.OnRunEnded)
	}
	tx.BranchesPurged = append(tx.BranchesPurged, memoryapp.PurgeBranches(memorydata.Binder(s.DB)))
	if opt.Titles.Enabled {
		tx.RunEnded = append(tx.RunEnded, s.Titles.OnRunEnded)
	}
	attempts := runapp.NewAttempts(runapp.AttemptsDeps{Runs: s.Runs, Branches: branches, Config: cfg,
		Models: s.Model.Models, Drive: s.buildDriver(tx, world).Drive, Drain: s.drain,
		Stores: tx, BranchesIn: branchesIn(s.Conversation), Stops: s.Exec, Clock: s.Clock, Access: access})
	awaits := runapp.NewAwaits(toolsapp.NewAwaitBackground(execapp.NewToolExecs(s.Exec), s.Tools.AwaitCall, s.Exec), tx)
	s.SendNow = runapp.NewSendNow(s.Admission)
	s.Imports = convapp.NewImport(s.convTx, s.DB.Process(), plan.Cfg.ImportsPerMinute)
	s.Queries = runapp.NewQueries(s.Runs)
	s.Jobs = Jobs{
		Attempts:    attempts,
		Wakes:       runapp.NewWakes(s.Admission, s.InboxSvc),
		Await:       awaits,
		Questions:   s.Questions,
		InboxPurge:  inboxworker.NewJobs(s.inboxTx, s.Clock),
		Purger:      s.Exec,
		Items:       s.Work,
		Reclaim:     s.Files.reclaim,
		Sweep:       s.Capture.Retention,
		Purge:       runapp.NewPurgeDeleted(tx.DeleteDeps()),
		Clock:       s.Clock,
		Memory:      s.Memory,
		Monitor:     s.Monitor,
		Titles:      s.Titles,
		Machine:     s.Machine.kinds(s.Clock),
		EnvSweep:    s.Lifecycle,
		EnvPreSweep: s.reconcileSandbox,
	}
	s.fillWork(attempts, awaits, terminal)
	return nil
}

// fillWork adds the run.attempt and both tools.await give-up hooks to the map
// the work store was built with.
func (s *stack) fillWork(attempts *runapp.Attempts, awaits *runapp.Awaits, terminal map[workdomain.KindName]workapp.TerminalHook) {
	terminal[runapp.KindAttempt] = runworker.GiveUpTerminal(attempts, attempts.ScopeIn)
	terminal[toolsapp.KindAwait] = runworker.AwaitGivenUpTerminal(awaits, s.Tools.ReleaseCancelled)
	terminal[toolsapp.KindAwaitLocal] = runworker.AwaitGivenUpTerminal(awaits, nil)
}

// branchesIn reads the conversation in a Tx another context opened.
func branchesIn(c *conversationdata.Store) func(store.Tx) runapp.BranchReader {
	return func(t store.Tx) runapp.BranchReader { return convapp.BranchReads{R: c.ReadBind(t)} }
}

// terminalOrigins are the origins of the site and base addresses, which
// the terminal WebSocket accepts besides the request's own (the old
// frontend_url and server.base_url); an empty or unparsable one adds none.
func terminalOrigins(addrs ...string) []string {
	var out []string
	for _, a := range addrs {
		u, err := url.Parse(strings.TrimSpace(a))
		if a == "" || err != nil || u.Scheme == "" || u.Host == "" {
			continue
		}
		out = append(out, u.Scheme+"://"+u.Host)
	}
	return out
}
