package wire

import (
	"log/slog"
	"net/http"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	acthttp "github.com/mochyai/mochy/internal/activity/httpapi"
	actsse "github.com/mochyai/mochy/internal/activity/sse"
	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agenthttp "github.com/mochyai/mochy/internal/agent/httpapi"
	clientws "github.com/mochyai/mochy/internal/clientexec/ws"
	convhttp "github.com/mochyai/mochy/internal/conversation/httpapi"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	envhttp "github.com/mochyai/mochy/internal/environment/httpapi"
	envwsterm "github.com/mochyai/mochy/internal/environment/wsterm"
	exechttp "github.com/mochyai/mochy/internal/execution/httpapi"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	fileshttp "github.com/mochyai/mochy/internal/files/httpapi"
	hosthttp "github.com/mochyai/mochy/internal/host/httpapi"
	identityapp "github.com/mochyai/mochy/internal/identity/app"
	identitydata "github.com/mochyai/mochy/internal/identity/data"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxhttp "github.com/mochyai/mochy/internal/inbox/httpapi"
	machinehttp "github.com/mochyai/mochy/internal/machine/httpapi"
	memoryapp "github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	memoryhttp "github.com/mochyai/mochy/internal/memory/httpapi"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modelhttp "github.com/mochyai/mochy/internal/model/httpapi"
	monitorhttp "github.com/mochyai/mochy/internal/monitor/httpapi"
	runapp "github.com/mochyai/mochy/internal/run/app"
	runhttp "github.com/mochyai/mochy/internal/run/httpapi"
	runsse "github.com/mochyai/mochy/internal/run/sse"
	"github.com/mochyai/mochy/internal/store"
	toolshttp "github.com/mochyai/mochy/internal/tools/httpapi"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	usagehttp "github.com/mochyai/mochy/internal/usage/httpapi"
)

// nativeMuxes builds the shared REST and stream ServeMuxes by registering
// every native context entry directly onto them. Each context owns its own
// route patterns and optional-slice guards.
func (s *stack) nativeMuxes() (rest, stream *http.ServeMux) {
	rest = http.NewServeMux()
	stream = http.NewServeMux()

	s.registerRun(rest)
	s.registerConversation(rest)
	exechttp.Register(rest, s.Exec)
	s.registerInbox(rest)
	s.registerEnvironment(rest)
	s.registerMachine(rest)
	s.registerClientExecRest(rest)
	fileshttp.Register(rest, s.filesConfig())
	hosthttp.RegisterHostUI(rest, s.screen, slog.Default())
	s.registerMemory(rest)
	monitorhttp.Register(rest, s.Monitor)
	s.registerAgent(rest)
	s.registerModel(rest)
	s.registerUsage(rest)
	toolshttp.Register(rest, s.Tools, s.Web, ClientGroups...)
	acthttp.Register(rest, s.activityUseCases())

	s.registerRunEvents(stream)
	s.registerEnvironmentTerminal(stream)
	s.registerClientExecStream(stream)
	actsse.Register(stream, s.Feed)

	return rest, stream
}

func (s *stack) branchAccess() *actapp.BranchAccess {
	return actapp.NewBranchAccess(s.DB, actapp.NewGetSessions(s.Activity.SessionEntries)).WithExisting(s.Activity.ExistingBranches)
}

func (s *stack) registerInbox(mux *http.ServeMux) {
	inboxhttp.Register(mux, inboxhttp.UseCases{
		Withdraw:  inboxapp.NewWithdrawItem(s.inboxTx),
		Turns:     inboxapp.NewListTurns(s.Inbox),
		Questions: s.Questions,
		Files:     s.Files.Keys,
		Clock:     s.Clock,
	}, s.branchAccess())
}

func (s *stack) stopByKey() *runapp.StopByKey {
	return runapp.NewStopByKey(s.Runs, inboxapp.NewWithdrawItem(s.inboxTx).Do, s.Exec)
}

func (s *stack) registerRun(mux *http.ServeMux) {
	runhttp.Register(mux, runhttp.UseCases{
		Admission:         s.Admission,
		SendNow:           s.SendNow,
		Queries:           s.Queries,
		Stop:              s.stopByKey(),
		Delete:            s.deleteBranch,
		Files:             s.Files.Keys,
		DisableCloudSpace: s.disableCloudSpace,
		Router:            s.Model.Router,
		Models:            s.Model.Models,
		Tools:             s.Tools,
		SetDelivery:       inboxapp.NewSetDelivery(s.inboxTx),
		Turns:             inboxapp.NewListTurns(s.Inbox),
		Exec:              s.Exec,
		Conversation:      s.Conv,
		Configs:           s.Configs,
		Branches:          s.branchAccess(),
		Log:               slog.Default(),
	})
}

func (s *stack) registerRunEvents(mux *http.ServeMux) {
	runsse.Register(mux, runsse.Config{
		Queries: s.Queries,
		Exec:    s.Exec,
		Files:   s.Files.Keys,
		Models:  s.Model.Models,
		Clock:   s.Clock,
		Log:     slog.Default(),
	})
}

func (s *stack) registerConversation(mux *http.ServeMux) {
	var space *filesapp.Space
	if !s.disableCloudSpace {
		space = s.Files.Space
	}
	convhttp.Register(mux, s.Conv, s.convTx, convhttp.Config{
		Files:    s.Files.Keys,
		Space:    space,
		Imports:  s.Imports,
		Registry: s.Registry,
		Branches: s.branchAccess(),
		Clock:    s.Clock,
		Log:      slog.Default(),
	})
}

func (s *stack) registerEnvironment(mux *http.ServeMux) {
	machines, access := s.Machine.Service, s.branchAccess()
	var space *filesapp.Space
	if !s.disableCloudSpace {
		space = s.Files.Space
	}
	envhttp.Register(mux, envhttp.UseCases{
		GetBranchEnv:  envapp.NewGetBranchEnv(s.Env, access, machines),
		SetFocus:      envapp.NewSetFocus(s.Env, access).WithLifecycle(s.Lifecycle),
		MountMachine:  envapp.NewMountMachine(s.Env, access, machines, s.Clock),
		MountWorld:    envapp.NewMountWorld(s.Env, access, s.Lifecycle),
		DetachMount:   envapp.NewDetachMount(s.Env, access).WithSandbox(s.sandbox).WithStatus(machines),
		DetachWorld:   envapp.NewDetachWorld(s.Env, access, s.Lifecycle).WithSandbox(s.sandbox).WithStatus(machines),
		SetBranchLock: envapp.NewSetBranchLock(s.Env, access),
		Default:       envapp.NewOwnerDefault(s.Env, machines, s.sandbox, s.Clock),
		NotFound:      store.ErrNotFound,
		Environments:  s.Environments,
		Space:         space,
		Previews:      s.Previews,
		UploadLimit:   s.upload,
		Log:           slog.Default(),
	})
}

func (s *stack) registerEnvironmentTerminal(mux *http.ServeMux) {
	envwsterm.Register(mux, envwsterm.Config{
		Environments:    s.Environments,
		TerminalOrigins: s.origins,
		Clock:           s.Clock,
		Log:             slog.Default(),
	})
}

func (s *stack) registerClientExecRest(mux *http.ServeMux) {
	if s.ClientExec == nil || s.ClientExec.cfg == nil {
		return
	}
	clientws.RegisterRest(mux, clientws.Config{
		Service:        s.ClientExec.Service,
		AllowedOrigins: s.ClientExec.cfg.AllowedOrigins,
		Clock:          s.Clock,
		Log:            slog.Default(),
	})
}

func (s *stack) registerClientExecStream(mux *http.ServeMux) {
	if s.ClientExec == nil || s.ClientExec.cfg == nil {
		return
	}
	clientws.RegisterStream(mux, clientws.Config{
		Service:        s.ClientExec.Service,
		AllowedOrigins: s.ClientExec.cfg.AllowedOrigins,
		Clock:          s.Clock,
		Log:            slog.Default(),
	})
}

func (s *stack) registerMachine(mux *http.ServeMux) {
	switch {
	case s.Machine.Daemon != nil:
		machinehttp.RegisterUser(mux, machinehttp.UserConfig{
			Service:     s.Machine.Service,
			DownloadURL: s.Machine.downloadURL(),
			Log:         slog.Default(),
		})
	case s.ownHost:
		machinehttp.RegisterUser(mux, machinehttp.UserConfig{
			Service:  s.Machine.Service,
			HostOnly: true,
			Log:      slog.Default(),
		})
	}
}

func (s *stack) filesConfig() fileshttp.Config {
	cfg := fileshttp.Config{
		Keys:        s.Files.Keys,
		UploadLimit: s.upload,
		Clock:       s.Clock,
		Log:         slog.Default(),
	}
	if !s.disableCloudSpace {
		cfg.Space = s.Files.Space
		cfg.Activity = actapp.NewGetList(s.Activity)
	}
	return cfg
}

func (s *stack) filesSigned() http.Handler {
	return fileshttp.SignedHandler(s.filesConfig())
}

func (s *stack) registerMemory(mux *http.ServeMux) {
	memoryhttp.Register(mux, memoryhttp.Services{
		Settings: memoryapp.NewSettingsService(s.DB, memorydata.Binder(s.DB)),
		Service:  s.Memory,
		Log:      slog.Default(),
	})
}

func (s *stack) registerAgent(mux *http.ServeMux) {
	models, groups := s.Model.Models, s.Tools
	a, opts := s.Agents, s.AgentCfg.opts
	var defaultModel string
	if s.AgentCfg.deploy != nil {
		defaultModel = s.AgentCfg.deploy.DefaultModel
	}
	agenthttp.Register(mux, agenthttp.UseCases{
		ListAgents:           agentapp.NewListAgents(a, opts...),
		GetAgent:             agentapp.NewGetAgent(a, opts...),
		CreatePreset:         agentapp.NewCreatePreset(a, models, groups, s.AgentCfg.Global, s.AgentCfg.User),
		UpdatePreset:         agentapp.NewUpdatePreset(a, models, groups, s.AgentCfg.Global, s.AgentCfg.User),
		PatchPresetOverrides: agentapp.NewPatchPresetOverrides(a, groups, s.AgentCfg.Global, s.AgentCfg.User),
		DeletePreset:         agentapp.NewDeletePreset(a),
		GetDraft:             agentapp.NewGetDraft(s.DB, a.Bind, a.BindRead),
		EditDraft:            agentapp.NewEditDraft(a, s.Conv, s.DB, a.Bind, groups, s.AgentCfg.Global, s.AgentCfg.User, opts...),
		DiscardDraft:         agentapp.NewDiscardDraft(s.DB, a.Bind),
		PromoteDraft:         agentapp.NewPromoteDraft(s.DB, a.Bind, a, a),
		SaveDraftAs:          agentapp.NewSaveDraftAs(s.DB, a.Bind, a),
		ListSkills:           agentapp.NewListSkills(s.AgentCfg.Global, s.AgentCfg.User),
		ReorderPresets:       agentapp.NewReorderPresets(a),
		DefaultConfig:        agentapp.NewDefaultConfig(opts...),
		DefaultModel:         defaultModel,
		Models:               models,
		ClientGroups:         ClientGroups,
	})
}

func (s *stack) registerModel(mux *http.ServeMux) {
	m := s.Model
	modelhttp.Register(mux, modelhttp.Services{
		Credit:                modelapp.ManualCredit{DB: s.DB, Channels: m.Metered, BalanceKeys: m.System.BalanceKeys(), Ledger: m.Ledger.Credit},
		Channels:              m.ChannelOps,
		Catalog:               m.Models,
		Router:                m.Router,
		Remote:                m.Probe,
		Keyring:               m.Keyring,
		Settings:              m.Settings,
		Balance:               m.Ledger.Balance,
		OfficialModels:        m.OfficialModels,
		SiteStats:             usageapp.NewSiteStats(m.Usage),
		Directory:             identityapp.NewDirectory(identitydata.NewAccounts(s.DB)),
		ClientExecutorEnabled: s.ClientExec != nil && s.ClientExec.cfg != nil,
		Clock:                 s.Clock,
		Log:                   slog.Default(),
	})
}

func (s *stack) registerUsage(mux *http.ServeMux) {
	v := s.Model.Usage
	usagehttp.Register(mux, usagehttp.UseCases{
		OwnerStats:        usageapp.NewOwnerStats(v),
		ConversationUsage: usageapp.NewConversationUsage(v),
		RunUsage:          usageapp.NewRunUsage(v),
		SiteStats:         usageapp.NewSiteStats(v),
		ListRequests:      usageapp.NewListRequests(v),
	})
}

// activityUseCases are the activity use cases the native and the old routes call.
func (s *stack) activityUseCases() acthttp.UseCases {
	a := s.Activity
	return acthttp.UseCases{GetList: actapp.NewGetList(a), Search: actapp.NewSearch(a),
		MarkRead: actapp.NewMarkRead(s.DB, a.Bind), MarkUnread: actapp.NewMarkUnread(s.DB, a.Bind), AckRuns: actapp.NewAckRuns(s.DB, a.Bind)}
}
