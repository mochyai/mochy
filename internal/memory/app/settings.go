package app

import (
	"context"
	"errors"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
)

// setRetries bounds re-reads after a lost settings CAS: a concurrent writer
// of the same row changed it in between.
const setRetries = 3

// SettingsService is the user's memory_enabled switch and memory model.
type SettingsService struct{ tx txRepos }

func NewSettingsService(db store.DB, b Binder) *SettingsService {
	return &SettingsService{tx: txRepos{db, b}}
}

// Get reads the stored switch; a missing row is off.
func (s *SettingsService) Get(ctx context.Context, p kernel.Principal) (domain.MemorySettings, error) {
	var st domain.MemorySettings
	err := s.tx.do(ctx, func(r Repos) (err error) {
		st, _, err = r.Settings.Get(ctx, p.Owner)
		return err
	})
	return st, err
}

// Set stores whichever of the switch and the memory model are given, in one
// Tx serialized on memory_state (LockScope): both land or neither. A model
// name is trimmed and "" clears it; an unchanged value writes nothing.
func (s *SettingsService) Set(ctx context.Context, p kernel.Principal, enabled *bool, model *string) (domain.MemorySettings, error) {
	return setSettings(ctx, s.tx, p, enabled, model)
}

// ErrUnfitModel is a memory model the owner's catalog does not have or that
// writes no text.
var ErrUnfitModel = errors.New("memory: the model is not in the catalog or writes no text")

// SetSettings is a client's change of the switch and the memory model: a
// model must be one the owner's catalog has that writes text, and once the
// change is saved with memory on, maintenance stops waiting out an earlier
// backoff. Disabling memory serializes under LockScope so concurrent card
// mutations and maintenance admissions observe the new state atomically.
func (s *Service) SetSettings(ctx context.Context, p kernel.Principal, enabled *bool, model *string) (domain.MemorySettings, error) {
	if model != nil && *model != "" {
		fits, err := s.FitsMemory(ctx, p.Owner, *model)
		if err != nil {
			return domain.MemorySettings{}, err
		}
		if !fits {
			return domain.MemorySettings{}, ErrUnfitModel
		}
	}
	st, err := setSettings(ctx, s.tx, p, enabled, model)
	if err != nil || !st.Enabled() {
		return st, err
	}
	if err := s.Wake(ctx, p.Owner); err != nil {
		s.d.Log.WarnContext(ctx, "memory: wake maintenance after settings", "owner", p.Owner, "err", err)
	}
	return st, nil
}

func setSettings(ctx context.Context, tx txRepos, p kernel.Principal, enabled *bool, model *string) (domain.MemorySettings, error) {
	return retrySet(ctx, tx, func(r Repos) (domain.MemorySettings, error) {
		if r.V2 != nil {
			if err := r.V2.LockScope(p.Owner, domain.DefaultScopeID); err != nil {
				return domain.MemorySettings{}, err
			}
		}
		return change(ctx, r, p.Owner, func(st domain.MemorySettings) (domain.MemorySettings, bool) {
			var a, b bool
			if enabled != nil {
				st, a = st.SetEnabled(*enabled)
			}
			if model != nil {
				st, b = st.SetModel(*model)
			}
			return st, a || b
		})
	})
}

func retrySet(ctx context.Context, tx txRepos, fn func(Repos) (domain.MemorySettings, error)) (domain.MemorySettings, error) {
	var cur domain.MemorySettings
	err := kernel.RetryConflict(setRetries, ErrVersionConflict, func() error {
		return tx.do(ctx, func(r Repos) (err error) {
			cur, err = fn(r)
			return err
		})
	})
	return cur, err
}

// change saves f's result at the read version only when f reports a change.
func change(ctx context.Context, r Repos, o kernel.OwnerID, f func(domain.MemorySettings) (domain.MemorySettings, bool)) (domain.MemorySettings, error) {
	st, v, err := r.Settings.Get(ctx, o)
	if err != nil {
		return st, err
	}
	next, changed := f(st)
	if !changed {
		return next, nil
	}
	return next, r.Settings.Save(ctx, next, v)
}
