package wire

import (
	"log/slog"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	monitorapp "github.com/mochyai/mochy/internal/monitor/app"
	monitordata "github.com/mochyai/mochy/internal/monitor/data"
	monitorworker "github.com/mochyai/mochy/internal/monitor/worker"
	runapp "github.com/mochyai/mochy/internal/run/app"
)

// buildMonitor builds the monitor use cases on the stack's stores: notices
// go through run's stores tx, the user's conversation is found by run's
// Runs, a check's world is reopened by world, the user's time zone is read
// from their profile, and a release kept for an offline machine goes to
// the execenv registry; a stream asks the inbox whether its last notice
// was claimed. It registers the monitor kinds' Terminal hooks on s.Work. The
// tools need it, so it is built before them.
func (s *stack) buildMonitor(tx runapp.Stores, world *envapp.ResolveWorld) {
	s.Monitor = monitorapp.New(monitorapp.Deps{
		DB:           s.DB,
		Bind:         monitordata.Bind,
		ReadBind:     monitordata.ReadBind,
		Work:         s.Queue,
		Conv:         s.Conv,
		Inbox:        s.InboxSvc,
		Activity:     s.Activity.Bind,
		Notify:       tx,
		Roots:        s.Runs,
		Targets:      world,
		Zones:        s.Profiles,
		Deferrer:     s.Worlds,
		WorldHolds:   s.Lifecycle.Bind,
		EnvBranches:  s.Env.Branches,
		ListUnpinned: monitordata.ListUnpinnedSandbox,
		BackfillRow:  monitordata.BackfillWorldID,
		Clock:        s.Clock,
		Log:          slog.Default(),
	})
	for kind, h := range monitorworker.Terminal(s.Monitor) {
		s.Work.RegisterTerminal(kind, h)
	}
}
