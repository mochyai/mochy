package wire

import (
	"context"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	"log/slog"
	"net/http"

	agentapp "github.com/mochyai/mochy/internal/agent/app"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/kernel"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/host/compat"
	"github.com/mochyai/mochy/internal/host/compat/kit"
	"github.com/mochyai/mochy/internal/host/compat/models"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	identityapp "github.com/mochyai/mochy/internal/identity/app"
	identitydata "github.com/mochyai/mochy/internal/identity/data"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	runapp "github.com/mochyai/mochy/internal/run/app"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
)

// drainingOf reads the stop signal from the process's readiness: a
// booting process is not ready yet but is not draining either.
func drainingOf(ready func() app.Readiness) func() bool {
	return func() bool {
		st := hostdomain.State(ready().State)
		return st == hostdomain.StateDraining || st == hostdomain.StateStopped
	}
}

// stopByKey is run's stop of an admitted key, shared by the native route and
// the compat cancel routes.
func (s *stack) stopByKey() *runapp.StopByKey {
	return runapp.NewStopByKey(s.Runs, inboxapp.NewWithdrawItem(s.inboxTx).Do, s.Exec)
}

// compatServices are the native services the old frontend's routes call;
// draining reports the process's stop signal.
func (s *stack) compatServices(draining func() bool) kit.Services {
	var space *filesapp.Space
	if !s.disableCloudSpace {
		space = s.Files.Space
	}
	return kit.Services{
		Admission: s.Admission,
		SendNow:   s.SendNow,
		Queries:   s.Queries,
		StopByKey: s.stopByKey(),
		Exec:      s.Exec,
		Inbox: kit.Inbox{
			Withdraw:    inboxapp.NewWithdrawItem(s.inboxTx),
			Queue:       inboxapp.NewListQueue(s.Inbox),
			Turns:       inboxapp.NewListTurns(s.Inbox),
			ItemAt:      inboxapp.NewItemAt(s.Inbox),
			SetDelivery: inboxapp.NewSetDelivery(s.inboxTx),
		},
		Questions:    s.Questions,
		Branches:     s.Conv,
		BranchAccess: s.branchAccess(),
		Runs:         s.Runs,
		Streams:      Streams{Exec: s.Exec},
		Models:       s.Model.Models,
		Draining:     draining,
		Clock:        s.Clock,

		Channels:       s.Model.ChannelOps,
		ModelSettings:  s.Model.Settings,
		Router:         s.Model.Router,
		Probe:          s.Model.Probe,
		OfficialModels: s.Model.OfficialModels,
		Balance:        s.Model.Ledger.Balance,
		Agents:         s.compatAgents(),
		Prefs:          s.compatPrefs(),
		Memory:         s.Memory,
		Experience:     kit.Experience{Upload: s.Capture.Upload, Recordings: s.Capture.Recordings},
		Activity:       s.compatActivity(),
		Sessions: kit.Sessions{Rows: s.Conv,
			Pin: convapp.NewSetPinned(s.convTx), Delete: s.deleteBranch,
			Machine: envapp.NewSessionMachine(s.Env, s.branchAccess(), s.Machine.Service, s.Clock)},
		Files:    s.Files.Keys,
		Space:    space,
		Imports:  s.Imports,
		Registry: s.Registry,

		Environments:    s.Environments,
		UploadLimit:     s.upload,
		TerminalOrigins: s.origins,
		Machines:        s.compatMachines(),
	}
}

// compatMachines are the device routes' use cases: with user machines all
// of them; on a server that is its own only machine, the lists; otherwise
// none.
func (s *stack) compatMachines() kit.Machines {
	switch {
	case s.Machine.Daemon != nil:
		return kit.Machines{Service: s.Machine.Service, DownloadURL: s.Machine.downloadURL()}
	case s.ownHost:
		return kit.Machines{Service: s.Machine.Service, HostOnly: true}
	}
	return kit.Machines{}
}

// compatAgents are the agent use cases the old /agents and /skills routes
// and the chat request config call, with the deployment's defaults.
func (s *stack) compatAgents() kit.Agents {
	a, opts := s.Agents, s.AgentCfg.opts
	models, groups := s.Model.Models, s.Tools
	out := kit.Agents{
		List:         agentapp.NewListAgents(a, opts...),
		Get:          agentapp.NewGetAgent(a, opts...),
		Create:       agentapp.NewCreatePreset(a, models, groups, s.AgentCfg.Global, s.AgentCfg.User),
		Update:       agentapp.NewUpdatePreset(a, models, groups, s.AgentCfg.Global, s.AgentCfg.User),
		Delete:       agentapp.NewDeletePreset(a),
		Reorder:      agentapp.NewReorderPresets(a),
		Skills:       agentapp.NewListSkills(s.AgentCfg.Global, s.AgentCfg.User),
		Defaults:     agentapp.NewDefaultConfig(opts...),
		Groups:       s.Tools.Groups(),
		ClientGroups: ClientGroups,
	}
	if s.AgentCfg.deploy != nil {
		out.DefaultModel = s.AgentCfg.deploy.DefaultModel
	}
	return out
}

// compatActivity are the list use cases the old activity routes call.
func (s *stack) compatActivity() kit.Activity {
	u := s.activityUseCases()
	return kit.Activity{List: u.GetList, Feed: s.Feed, Read: u.MarkRead, Unread: u.MarkUnread, Ack: u.AckRuns}
}

// Streams is the compat routes' stream head read: the live head
// execution/app shows its followers.
type Streams struct{ Exec *execapp.Service }

func (s Streams) Head(ctx context.Context, p kernel.Principal, id kernel.ExecID) (execdomain.StreamHead, error) {
	return s.Exec.Head(ctx, p, id)
}

// compatAPI is the old frontend's API host/httpapi serves under /api/,
// with the old usage summary over usage's site-wide summary in front of it.
func (s *stack) compatAPI(draining func() bool) http.Handler {
	mux := http.NewServeMux()
	models.RegisterUsage(mux, models.Usage{Stats: usageapp.NewSiteStats(s.Model.Usage),
		Names: identityapp.NewDirectory(identitydata.NewAccounts(s.DB)), Keys: s.Model.Models}, s.Clock, slog.Default())
	mux.Handle("/", compat.Handler(s.compatServices(draining)))
	return mux
}
