package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	convapp "github.com/mochyai/mochy/internal/conversation/app"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
)

// Deps are what the Memory orchestration service runs on. Cross-context
// dependencies are concrete exported app types (Red Line 5 & single_impl
// compliance).
type Deps struct {
	DB            store.DB
	Bind          Binder
	BindRead      ReadBinder
	Work          *workapp.Queue
	Cards         *CardService
	MirrorSync    func(ctx context.Context, o kernel.OwnerID, scopeID string) error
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

// Service is the Memory orchestration service in one process. Every durable
// transition lives in the shared database, so desktop, single-node, and cloud
// instances run the exact same code path.
type Service struct {
	cfg      domain.Config
	d        Deps
	tx       txRepos
	batchSeq atomic.Int64
}

// New constructs the Memory orchestration service for cfg.
func New(cfg domain.Config, d Deps) *Service {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	if d.Cards == nil && d.DB != nil && d.Bind != nil {
		d.Cards = NewCardService(CardServiceDeps{
			DB:            d.DB,
			Bind:          d.Bind,
			BindRead:      d.BindRead,
			Work:          d.Work,
			MirrorEnabled: d.MirrorSync != nil,
			Clock:         d.Clock,
			Log:           d.Log,
		})
	}
	return &Service{cfg: cfg, d: d, tx: txRepos{d.DB, d.Bind}}
}

// Config is the deployment's memory configuration.
func (s *Service) Config() domain.Config { return s.cfg }

// Cards returns the Stage-1 card service backing this orchestration service.
func (s *Service) Cards() *CardService { return s.d.Cards }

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
	if !capsWriteText(caps) {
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
		gs, err := v2.GetGardenState(o, scope)
		if err != nil {
			return err
		}
		if gs.Failed {
			tNow := now.UTC()
			gs.Failed = false
			gs.NextDueAt = &tNow
			if err := v2.SaveGardenState(o, scope, gs); err != nil {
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

// Sections lists every non-global memory section with its derived summary.
func (s *Service) Sections(ctx context.Context, o kernel.OwnerID) ([]domain.SectionInfo, error) {
	if s.d.Cards == nil {
		return nil, nil
	}
	return s.d.Cards.Sections(ctx, o)
}

// Readiness reports whether the owner has a valid summary derived from
// authoritative DB cards and at least minimum cards.
func (s *Service) Readiness(ctx context.Context, o kernel.OwnerID, minimum int) (domain.Readiness, error) {
	if s.d.Cards == nil {
		return domain.Readiness{}, nil
	}
	return s.d.Cards.Readiness(ctx, o, minimum)
}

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

func capsWriteText(caps modelapp.Capabilities) bool {
	return len(caps.Out) == 0 || slices.Contains(caps.Out, modeldomain.ModalityText)
}

// isTextToolModel reports whether modelName is in o's catalog and writes text.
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
	return capsWriteText(caps), nil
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
