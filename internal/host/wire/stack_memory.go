package wire

import (
	"github.com/mochyai/mochy/internal/execenv"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	memoryapp "github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	memorydomain "github.com/mochyai/mochy/internal/memory/domain"
	memoryworker "github.com/mochyai/mochy/internal/memory/worker"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// buildMemory builds Memory v2 over the stack's stores when cfg turns it on,
// and adds its terminal hooks to terminal; off, the stack has none. When
// localDir is non-empty (the plan admits it only for the local identity),
// memory files live directly in localDir and maintenance runs bind a
// confined os.Root world fenced by reset_epoch; install names the host that
// directory is on.
func (s *stack) buildMemory(cfg memorydomain.Config, localDir, install string, terminal map[workdomain.KindName]workapp.TerminalHook) error {
	if !cfg.Enabled {
		return nil
	}
	var (
		memRoot    memoryapp.Cloud
		localWorld execenv.World
	)
	if localDir != "" {
		local, err := memorydata.NewLocal(localDir)
		if err != nil {
			return err
		}
		mw, err := execenv.NewRootWorld(localDir)
		if err != nil {
			return err
		}
		memRoot, localWorld = local, mw
	} else {
		memRoot = s.memoryCloud()
	}
	sessionReads := s.sessionReads()
	s.Memory = memoryapp.New(cfg, memoryapp.Deps{
		DB:            s.DB,
		Bind:          memorydata.Binder(s.DB),
		BindRead:      memorydata.ReadBinder(s.DB),
		Work:          s.Queue,
		Cloud:         memRoot,
		LocalWorld:    localWorld,
		LocalInstall:  machinedomain.InstallID(install),
		Conv:          s.Conv,
		Models:        s.Model.Models,
		ModelDefaults: s.Model.Defaults,
		Admission:     s.Admission,
		Runs:          s.Runs,
		Sessions:      &sessionReads,
		Exec:          s.Exec,
		DeleteBranch:  &s.deleteBranch,
		Clock:         s.Clock,
	})
	for kind, h := range memoryworker.Terminal(s.Memory) {
		terminal[kind] = h
	}
	return nil
}

// memoryCloud is the memory root in the owners' cloud space.
func (s *stack) memoryCloud() memorydata.Cloud {
	f := s.Files
	return memorydata.Cloud{Lister: filesapp.NewListSpace(f.DB, f.Bind, f.Config),
		Reader:  filesapp.NewReadEntry(f.DB, f.Bind, f.Blob.Store, f.Config),
		Writer:  filesapp.NewWriteEntry(f.DB, f.Bind, f.Blob.Store, f.Clock, f.Config),
		Deleter: filesapp.NewDeleteEntry(f.DB, f.Bind, f.Clock, f.Config)}
}
