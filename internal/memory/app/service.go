package app

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	convapp "github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/execenv"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/memory/domain"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/toolrt"
	workapp "github.com/mochyai/mochy/internal/work/app"
)

// Deps are what the Memory v2 use cases run on. Cross-context dependencies are
// concrete exported app types (Red Line 5 & single_impl compliance).
type Deps struct {
	DB       store.DB
	Bind     Binder
	BindRead ReadBinder
	Work     *workapp.Queue
	Tree     FileTree
	// BindDirWorld constructs a per-run confined FS-only execenv.World for
	// desktop maintenance runs; nil on cloud/server deployments.
	BindDirWorld func(owner kernel.OwnerID, scopeID string, runID kernel.RunID, expectedEpoch int64, gardener bool) execenv.World
	// LocalInstall is the install id of the host the local memory
	// directory lives on (desktop); its worlds are the owner's local
	// machine's. Empty, only the unprefixed local world is that host.
	LocalInstall  machinedomain.InstallID
	Conv          *convapp.Service
	Models        *modelapp.Catalog
	ModelDefaults *modelapp.Defaults
	Admission     *runapp.Admission
	Runs          *runapp.Runs
	Sessions      *runapp.SessionReads
	Exec          *execapp.Service
	DeleteBranch  *runapp.DeleteBranch
	Clock         kernel.Clock
	Log           *slog.Logger
}

// Service is the Memory v2 service in one process. Every durable transition
// lives in the shared database, so any instance can serve any owner.
type Service struct {
	cfg         domain.Config
	d           Deps
	tx          txRepos
	batchSeq    atomic.Int64
	drainFreeze atomic.Bool
	boundRoots  sync.Map
}

// SetDrainFreeze enables or disables the pre-rollback drain-freeze mode: new
// ordinary librarian/gardener dispatches stop while active reset sweeps,
// in-flight run settlements, and pending summary-publish records continue to
// converge cleanly.
func (s *Service) SetDrainFreeze(on bool) {
	s.drainFreeze.Store(on)
}

func (s *Service) isDrainFrozen() bool {
	return s.drainFreeze.Load()
}

func (s *Service) sweepRootDir() string {
	if s.d.Tree == nil {
		return ""
	}
	return s.d.Tree.Root().SweepRootDir
}

// EnsureScopeRoot reconciles the desktop canonical root_dir recorded in
// memory_scope_roots for o's default scope. When switching --memories-dir under
// the same stateDir, it clears old-root slots, summary baselines, handed edits,
// and pending summary-publish records while preserving per-root_dir reset
// sweeps/victims, and cancels any previously active maintenance runs outside
// LockScope. Cloud deployments (empty SweepRootDir) are zero-SQL no-ops.
func (s *Service) EnsureScopeRoot(ctx context.Context, o kernel.OwnerID) error {
	curRoot := s.sweepRootDir()
	if curRoot == "" {
		return nil
	}
	if v, ok := s.boundRoots.Load(o); ok && v == curRoot {
		return nil
	}
	const scope = domain.DefaultScopeID
	if s.d.BindRead != nil {
		var (
			prev  string
			found bool
		)
		if err := s.d.DB.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			var rerr error
			prev, found, rerr = s.d.BindRead(sn).GetScopeRoot(o, scope)
			return rerr
		}); err != nil {
			return err
		}
		if found && prev == curRoot {
			s.boundRoots.Store(o, curRoot)
			return nil
		}
	}
	var (
		prevLib    kernel.RunID
		prevGarden kernel.RunID
	)
	if err := s.d.DB.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		prevLib, prevGarden = "", ""
		v2 := s.d.Bind(tx).V2
		if err := v2.LockScope(o, scope); err != nil {
			return err
		}
		prev, found, err := v2.GetScopeRoot(o, scope)
		if err != nil {
			return err
		}
		if found && prev != "" && prev != curRoot {
			prevLib, prevGarden, err = v2.ClearScopeRootState(o, scope, s.d.Clock.Now().UTC())
			if err != nil {
				return err
			}
		}
		if !found || prev != curRoot {
			if err := v2.SetScopeRoot(o, scope, curRoot); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	s.cancelRun(ctx, o, prevLib)
	s.cancelRun(ctx, o, prevGarden)
	s.boundRoots.Store(o, curRoot)
	return nil
}

// New constructs the Memory v2 service for cfg.
func New(cfg domain.Config, d Deps) *Service {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	s := &Service{cfg: cfg, d: d, tx: txRepos{d.DB, d.Bind}}
	if cfg.DrainFreeze {
		s.drainFreeze.Store(true)
	}
	return s
}

// Config is the deployment's memory configuration.
func (s *Service) Config() domain.Config { return s.cfg }

// DefaultModel returns the deployment-level default memory model
// (DefaultMemoryModel()) when configured and text-capable, or "" otherwise (in
// which case maintenance follows each conversation branch's last reply model,
// falling back to the deployment default agent model only when a branch has no
// usable text model).
func (s *Service) DefaultModel(ctx context.Context, o kernel.OwnerID) (string, error) {
	if m := s.cfg.DefaultMemoryModel(); m != "" {
		ok, err := s.isTextToolModel(ctx, o, m)
		if err != nil {
			return "", err
		}
		if ok {
			return m, nil
		}
	}
	return "", nil
}

func (s *Service) defaultAgentModel(ctx context.Context, o kernel.OwnerID) (string, error) {
	if s.d.ModelDefaults == nil {
		return "", nil
	}
	id, err := s.d.ModelDefaults.DefaultModel(ctx, o)
	if errors.Is(err, modelapp.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", nil
	}
	if s.d.Models == nil {
		return string(id), nil
	}
	caps, err := s.d.Models.Capabilities(ctx, o, id)
	if errors.Is(err, modelapp.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !capsFitMemory(caps) {
		return "", nil
	}
	if caps.Key != "" {
		return caps.Key, nil
	}
	return string(id), nil
}

// FitsMemory reports whether name can run memory maintenance for o: a model
// of o's catalog that writes text.
func (s *Service) FitsMemory(ctx context.Context, o kernel.OwnerID, name string) (bool, error) {
	return s.isTextToolModel(ctx, o, name)
}

// Wake ends o's failure backoff (including any failed gardener cooldown) and
// brings maintenance forward to the next due branch or gardener pass: the owner
// just changed what maintenance runs with.
func (s *Service) Wake(ctx context.Context, o kernel.OwnerID) error {
	const scope = domain.DefaultScopeID
	return s.d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		v2 := s.d.Bind(tx).V2
		if err := v2.LockScope(o, scope); err != nil {
			return err
		}
		st, _, err := v2.GetState(o, scope)
		if err != nil {
			return err
		}
		now := s.d.Clock.Now()
		if err := v2.RecordRunSuccess(o, scope, now); err != nil {
			return err
		}
		gs, err := v2.GetGardenState(o, scope, st.ResetEpoch)
		if err != nil {
			return err
		}
		if gs.Failed {
			tNow := now.UTC()
			gs.Failed = false
			gs.NextDueAt = &tNow
			if err := v2.SaveGardenState(o, scope, st.ResetEpoch, gs, now.UTC()); err != nil {
				return err
			}
		}
		minDue, err := v2.MinDueAt(o, scope)
		if err != nil {
			return err
		}
		next := earlierPtr(minDue, gs.NextDueAt)
		if next == nil {
			return nil
		}
		return s.scheduleMaintainTx(ctx, tx, o, scope, st.ResetEpoch, *next)
	})
}

// RetryAt is when maintenance next tries after o's librarian runs failed, or
// nil when it is not backing off.
func (s *Service) RetryAt(ctx context.Context, o kernel.OwnerID) (*time.Time, error) {
	var st domain.MemoryState
	if err := s.tx.do(ctx, func(r Repos) (err error) {
		st, _, err = r.V2.GetState(o, domain.DefaultScopeID)
		return err
	}); err != nil {
		return nil, err
	}
	if st.BackoffUntil == nil || !st.BackoffUntil.After(s.d.Clock.Now()) {
		return nil, nil
	}
	return st.BackoffUntil, nil
}

func (s *Service) displayRootForPrompt() string {
	rs := s.d.Tree.Root()
	if rs.Space == toolrt.PathSpaceWorld {
		return rs.DisplayRoot
	}
	return ""
}

// Readiness reports whether the owner has a valid summary (v2 global/summary.md
// or legacy memory_summary.md) and at least minimum learned sources/cards.
func (s *Service) Readiness(ctx context.Context, o kernel.OwnerID, minimum int) (domain.Readiness, error) {
	var out domain.Readiness
	summary, _, err := s.d.Tree.Read(ctx, o, domain.GlobalSummaryRelPath)
	if errors.Is(err, fs.ErrNotExist) {
		summary, _, err = s.d.Tree.Read(ctx, o, domain.SummaryFile)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return out, err
	}
	out.ValidSummary = domain.ValidV2Summary(string(summary))

	listed, err := s.d.Tree.List(ctx, o)
	if err != nil {
		return out, err
	}
	cardCount := 0
	for p := range listed {
		if domain.IsCardRelPath(p) {
			cardCount++
		}
	}
	var legacyMax int
	if err := s.tx.do(ctx, func(r Repos) error {
		legacyMax = 0
		st, _, err := r.V2.GetState(o, domain.DefaultScopeID)
		if err != nil {
			return err
		}
		if st.ResetEpoch > 0 {
			// After any reset, ignore legacy consolidation counts so rolling
			// back from a release that stops clearing legacy tables cannot
			// resurrect pre-reset readiness counts.
			return nil
		}
		legacyMax, err = r.State.MaxThreadCount(o)
		return err
	}); err != nil {
		return out, err
	}
	out.MaxThreadCount = max(cardCount, legacyMax)
	out.Ready = out.ValidSummary && out.MaxThreadCount >= minimum
	return out, nil
}

// writeFenced publishes bytes to relPath fenced by memory_state.reset_epoch ==
// expectedEpoch. On cloud deployments PrepareWrite + ApplyIn verifies the epoch
// inside the same metadata commit transaction so a concurrent Reset blocks even
// empty-Expected creates.
// inEpoch runs fn in a Tx holding o's scope lock, only while the reset epoch
// is still epoch: what a reset overtook is dropped, not written into the
// emptied scope.
func (s *Service) inEpoch(ctx context.Context, o kernel.OwnerID, scopeID string, epoch int64, fn func(context.Context, store.Tx, Repos, domain.MemoryState) error) error {
	return s.d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		r := s.d.Bind(tx)
		if err := r.V2.LockScope(o, scopeID); err != nil {
			return err
		}
		st, _, err := r.V2.GetState(o, scopeID)
		if err != nil || st.ResetEpoch != epoch {
			return err
		}
		return fn(ctx, tx, r, st)
	})
}

// inActiveScope runs fn inside a LockScope transaction after verifying that
// reset_epoch still matches expectedEpoch and no KindReset item is live.
// A different epoch returns ErrEpochMismatch; a live Reset at the same epoch
// returns retryable ErrBusy.
func (s *Service) inActiveScope(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64, fn func(context.Context, store.Tx, Repos, domain.MemoryState) error) error {
	return s.d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		repos := s.d.Bind(tx)
		if err := repos.V2.LockScope(o, scopeID); err != nil {
			return err
		}
		st, _, err := repos.V2.GetState(o, scopeID)
		if err != nil {
			return err
		}
		if st.ResetEpoch != expectedEpoch {
			return domain.ErrEpochMismatch
		}
		if busy, err := s.resetBusy(ctx, tx, o); err != nil {
			return err
		} else if busy {
			return ErrBusy
		}
		return fn(ctx, tx, repos, st)
	})
}

func (s *Service) writeFenced(ctx context.Context, o kernel.OwnerID, scopeID, relPath string, data []byte, expected string, expectedEpoch int64) error {
	_, err := s.d.Tree.Write(ctx, o, relPath, data, expected, WriteFence{
		ScopeID:       scopeID,
		ExpectedEpoch: expectedEpoch,
	})
	return err
}

func capsFitMemory(caps modelapp.Capabilities) bool {
	return caps.SupportsTools && (len(caps.Out) == 0 || slices.Contains(caps.Out, modeldomain.ModalityText))
}

// isTextToolModel reports whether modelName is in o's catalog, writes text,
// and supports tool calling.
func (s *Service) isTextToolModel(ctx context.Context, o kernel.OwnerID, modelName string) (bool, error) {
	if modelName == "" {
		return false, nil
	}
	if s.d.Models == nil {
		return true, nil
	}
	id, err := s.resolveModelID(ctx, o, modelName)
	if err != nil {
		return false, err
	}
	caps, err := s.d.Models.Capabilities(ctx, o, id)
	if errors.Is(err, modelapp.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return capsFitMemory(caps), nil
}

func (s *Service) resolveModelID(ctx context.Context, o kernel.OwnerID, name string) (modeldomain.ModelID, error) {
	if s.d.Models == nil || name == "" {
		return modeldomain.ModelID(name), nil
	}
	entries, err := s.d.Models.List(ctx, o)
	if err != nil {
		return "", err
	}
	if e := modelapp.FindModel(entries, name); e != nil {
		return e.ID, nil
	}
	return modeldomain.ModelID(name), nil
}
