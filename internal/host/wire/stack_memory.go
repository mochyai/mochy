package wire

import (
	"github.com/mochyai/mochy/internal/environment/app/dirworld"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	memoryapp "github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	memorydomain "github.com/mochyai/mochy/internal/memory/domain"
	memoryworker "github.com/mochyai/mochy/internal/memory/worker"
)

// buildMemory wires Memory v2 in a single pass after Admission, backed by
// either the local confined directory root (LocalTree + dirworld) or the
// owner's cloud space (SpaceTree), and registers memory's terminal work hooks.
func (s *stack) buildMemory(cfg memorydomain.Config, opt Options, install string) {
	if !cfg.Enabled {
		return
	}
	bind := memorydata.Binder(s.DB)
	readBind := memorydata.ReadBinder(s.DB)
	deps := memoryapp.Deps{
		DB:            s.DB,
		Bind:          bind,
		BindRead:      readBind,
		Work:          s.Queue,
		Conv:          s.Conv,
		Models:        s.Model.Models,
		ModelDefaults: s.Model.Defaults,
		Admission:     s.Admission,
		Runs:          s.Runs,
		Exec:          s.Exec,
		DeleteBranch:  &s.deleteBranch,
		Clock:         s.Clock,
	}
	sessionReads := s.sessionReads()
	deps.Sessions = &sessionReads
	switch {
	case s.memRoot != nil:
		deps.Tree = &memorydata.LocalTree{
			DB:    s.DB,
			Bind:  bind,
			ReadB: readBind,
			RootH: s.memRoot,
		}
		deps.BindDirWorld = dirworld.NewBinder(s.memRoot).Bind
		deps.LocalInstall = machinedomain.InstallID(install)
	case !opt.DisableCloudSpace && s.Files != nil && s.Files.Space != nil:
		deps.Tree = &memorydata.SpaceTree{
			DB:      s.DB,
			Bind:    bind,
			ReadB:   readBind,
			Space:   s.Files.Space,
			Lister:  filesapp.NewListSpace(s.DB, s.Files.Bind, s.Files.Config),
			Reader:  filesapp.NewReadEntry(s.DB, s.Files.Bind, s.Files.Blob.Store, s.Files.Config),
			Writer:  filesapp.NewWriteEntry(s.DB, s.Files.Bind, s.Files.Blob.Store, s.Clock, s.Files.Config),
			Deleter: filesapp.NewDeleteEntry(s.DB, s.Files.Bind, s.Clock, s.Files.Config),
		}
	default:
		return
	}
	s.Memory = memoryapp.New(cfg, deps)
	for kind, h := range memoryworker.Terminal(s.Memory) {
		s.Work.RegisterTerminal(kind, h)
	}
}
