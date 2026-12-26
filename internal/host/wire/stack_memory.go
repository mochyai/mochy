package wire

import (
	"context"
	"log/slog"

	"github.com/mochyai/mochy/internal/kernel"
	memoryapp "github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	memorydomain "github.com/mochyai/mochy/internal/memory/domain"
	memoryworker "github.com/mochyai/mochy/internal/memory/worker"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// buildMemoryCards is Stage 1 of memory wiring (before buildTools): it builds
// the database-backed CardService, its read-only one-time upgrade SeedSource,
// and the optional desktop DirMirror without any dependency on run Admission.
func (s *stack) buildMemoryCards(cfg memorydomain.Config, mirrorDir, install string, disableCloudSpace bool) {
	if !cfg.Enabled {
		return
	}
	var seed memoryapp.SeedSource
	if mirrorDir != "" {
		seed = memorydata.LocalSeedSource{Dir: mirrorDir, InstallID: install}
	} else if !disableCloudSpace && s.Files != nil && s.Files.Space != nil {
		seed = memorydata.SpaceSeedSource{Space: s.Files.Space}
	}
	readBind := memorydata.ReadBinder(s.DB)
	s.memoryMirror = memorydata.NewDirMirror(s.DB, readBind, mirrorDir, install, s.Clock, slog.Default())
	s.MemoryCards = memoryapp.NewCardService(memoryapp.CardServiceDeps{
		DB:            s.DB,
		Bind:          memorydata.Binder(s.DB),
		BindRead:      readBind,
		Work:          s.Queue,
		Seed:          seed,
		MirrorEnabled: s.memoryMirror != nil,
		Clock:         s.Clock,
	})
}

// buildMemory is Stage 2 of memory wiring (after Admission): it builds the
// background maintenance orchestration service over Stage-1 CardService +
// Admission and registers memory's terminal work hooks.
func (s *stack) buildMemory(cfg memorydomain.Config, terminal map[workdomain.KindName]workapp.TerminalHook) {
	if !cfg.Enabled || s.MemoryCards == nil {
		return
	}
	var mirrorSync func(context.Context, kernel.OwnerID, string) error
	if s.memoryMirror != nil {
		mirrorSync = s.memoryMirror.Sync
	}
	sessionReads := s.sessionReads()
	s.Memory = memoryapp.New(cfg, memoryapp.Deps{
		DB:            s.DB,
		Bind:          memorydata.Binder(s.DB),
		BindRead:      memorydata.ReadBinder(s.DB),
		Work:          s.Queue,
		Cards:         s.MemoryCards,
		MirrorSync:    mirrorSync,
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
}
