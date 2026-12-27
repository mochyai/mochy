package wire

import (
	"context"
	"fmt"
	memoryapp "github.com/mochyai/mochy/internal/memory/app"
	memoryworker "github.com/mochyai/mochy/internal/memory/worker"
	monitorworker "github.com/mochyai/mochy/internal/monitor/worker"
	pushapp "github.com/mochyai/mochy/internal/push/app"
	pushworker "github.com/mochyai/mochy/internal/push/worker"
	titlesapp "github.com/mochyai/mochy/internal/titles/app"
	titlesworker "github.com/mochyai/mochy/internal/titles/worker"
	"log/slog"
	"slices"
	"strings"

	captureworker "github.com/mochyai/mochy/internal/capture/worker"
	envworker "github.com/mochyai/mochy/internal/environment/worker"
	"github.com/mochyai/mochy/internal/execution/job"
	execworker "github.com/mochyai/mochy/internal/execution/worker"
	filesworker "github.com/mochyai/mochy/internal/files/worker"
	inboxworker "github.com/mochyai/mochy/internal/inbox/worker"
	"github.com/mochyai/mochy/internal/kernel"
	runworker "github.com/mochyai/mochy/internal/run/worker"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workworker "github.com/mochyai/mochy/internal/work/worker"
)

// Jobs are the use cases the job kinds run; each is a context's own
// use case, satisfied by its app or worker type.
type Jobs struct {
	Attempts  runworker.Attempts
	Wakes     runworker.Wakes
	Await     runworker.Awaits
	Questions inboxworker.TimeOuts
	// InboxPurge purges terminal inbox items and expired presence rows past their retention.
	InboxPurge *inboxworker.Jobs
	// Purger runs one execution.purge link.
	Purger job.Purger
	// Items is the work store work.purge clears.
	Items workapp.Items
	// Reclaim runs one files.reclaim item.
	Reclaim filesworker.Reclaims
	// Sweep deletes the expired recordings.
	Sweep captureworker.Sweeps
	// Purge purges the deleted branches past their retention.
	Purge runworker.Purges
	// Clock dates the rerun of a call whose world is offline and the purges.
	Clock kernel.Clock
	// Memory runs the memory kinds; nil registers none.
	Memory *memoryapp.Service
	// Monitor runs monitor.fire, one tick of a clock monitor,
	// monitor.stream, one attempt following a stream monitor, and
	// monitor.purge.
	Monitor monitorworker.Monitors
	// Push runs push.deliver; nil registers none.
	Push *pushapp.Service
	// Titles runs titles.summarize; nil registers none.
	Titles *titlesapp.Service
	// Machine is machine.sweep, when user machines are on.
	Machine []workapp.KindReg
	// EnvSweep runs env.sweep for world holds, fences, idle sleep, reclaim, and preview purge.
	EnvSweep envworker.Sweeper
	// EnvPreSweep optionally runs startup sandbox reconciliation before each
	// env.sweep pass until it succeeds.
	EnvPreSweep func(context.Context) error
}

// kinds collects every context's registration; reg is the registry
// work.purge reads the retained kinds from.
func (j Jobs) kinds(reg *workapp.Registry) []workapp.KindReg {
	var memory []workapp.KindReg
	if j.Memory != nil {
		memory = memoryworker.Kinds(j.Memory)
	}
	var titles []workapp.KindReg
	if j.Titles != nil {
		titles = titlesworker.Kinds(j.Titles)
	}
	var push []workapp.KindReg
	if j.Push != nil {
		push = pushworker.Kinds(j.Push)
	}
	var envSweep []workapp.KindReg
	if j.EnvSweep != nil {
		envSweep = envworker.Kinds(j.EnvSweep, j.Clock, j.EnvPreSweep)
	}
	return slices.Concat(memory, titles, push, j.Machine, envSweep,
		runworker.Kinds(j.Attempts, j.Wakes, j.Await, j.Clock),
		runworker.PurgeKinds(j.Purge, j.Clock),
		inboxworker.Kinds(j.Questions),
		inboxworker.PurgeKinds(j.InboxPurge, j.Clock),
		execworker.Kinds(j.Purger, j.Clock),
		workworker.Kinds(j.Items, reg, j.Clock),
		filesworker.Kinds(j.Reclaim),
		captureworker.Kinds(j.Sweep, j.Clock),
		monitorworker.Kinds(j.Monitor, j.Clock),
	)
}

// RegisterKinds registers every job kind of j in reg, except the kinds
// exclude names; a name ending in ".*" excludes that prefix.
func RegisterKinds(reg *workapp.Registry, j Jobs, exclude []string) error {
	for _, k := range j.kinds(reg) {
		if excluded(string(k.Name), exclude) {
			continue
		}
		if err := reg.Register(k); err != nil {
			return fmt.Errorf("wire: %w", err)
		}
	}
	return nil
}

func excluded(name string, exclude []string) bool {
	for _, e := range exclude {
		if p, ok := strings.CutSuffix(e, "*"); ok && strings.HasPrefix(name, p) || e == name {
			return true
		}
	}
	return false
}

// JoinPurges queues work.purge, the current minute's execution.purge link,
// capture.sweep, conversation.purge, inbox.purge and monitor.purge, keeping
// the ones already queued (old execution_repo.go:53-58). A failure is only
// logged, as before: cleanup waits for the next boot.
func (s *stack) JoinPurges(ctx context.Context) {
	err := s.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		if err := workworker.JoinPurge(ctx, tx, s.Queue); err != nil {
			return err
		}
		if err := captureworker.JoinSweep(ctx, tx, s.Queue); err != nil {
			return err
		}
		if err := runworker.JoinPurge(ctx, tx, s.Queue); err != nil {
			return err
		}
		if err := inboxworker.JoinPurge(ctx, tx, s.Queue); err != nil {
			return err
		}
		if err := monitorworker.JoinPurge(ctx, tx, s.Queue); err != nil {
			return err
		}
		if err := s.Machine.joinSweep(ctx, tx, s.Queue); err != nil {
			return err
		}
		if s.Lifecycle != nil {
			if err := envworker.JoinSweep(ctx, tx, s.Queue); err != nil {
				return err
			}
		}
		return execworker.JoinPurge(ctx, tx, s.Queue, s.Clock.Now())
	})
	if err != nil {
		slog.WarnContext(ctx, "wire: schedule the purges", "err", err)
	}
}
