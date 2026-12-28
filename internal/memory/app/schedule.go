package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// Work kinds registered by memory/worker: v2 maintenance/post-run/cleanup/reset
// plus legacy drain kinds kept during Release 1 to hand off queued items.
const (
	KindMaintain   workdomain.KindName = "memory.maintain"
	KindPostRun    workdomain.KindName = "memory.post_run"
	KindRefresh    workdomain.KindName = "memory.refresh"
	KindCleanup    workdomain.KindName = "memory.cleanup"
	KindResetSweep workdomain.KindName = "memory.reset_sweep"
	KindReset      workdomain.KindName = "memory.reset"

	// Legacy v1 kinds drained cleanly into memory_cursors on upgrade.
	KindGenerate    workdomain.KindName = "memory.generate"
	KindStage1      workdomain.KindName = "memory.stage1"
	KindConsolidate workdomain.KindName = "memory.consolidate"
)

// Task is the JSON payload for memory work items.
type Task struct {
	Owner            kernel.OwnerID  `json:"owner"`
	ScopeID          string          `json:"scope_id,omitempty"`
	RootDir          string          `json:"root_dir,omitempty"`
	Epoch            int64           `json:"epoch"`
	Branch           kernel.BranchID `json:"branch,omitempty"`
	Run              kernel.RunID    `json:"run,omitempty"`
	Succeeded        bool            `json:"succeeded,omitempty"`
	RefreshScheduled bool            `json:"refresh_scheduled,omitempty"`
	FirstEnable      bool            `json:"first_enable,omitempty"`
}

// ParseTask decodes a memory work payload; a payload without an owner is invalid.
func ParseTask(b []byte) (Task, error) {
	var t Task
	if err := json.Unmarshal(b, &t); err != nil || t.Owner == "" {
		return Task{}, fmt.Errorf("memory: invalid task payload: %w", errors.Join(err, errors.New("no owner")))
	}
	t.ScopeID = domain.NormalizeScopeID(t.ScopeID)
	return t, nil
}

func maintainKey(o kernel.OwnerID, scopeID string) workdomain.DedupeKey {
	return workdomain.DedupeKey(fmt.Sprintf("%s/%s", o, domain.NormalizeScopeID(scopeID)))
}

func refreshKey(o kernel.OwnerID, scopeID string, epoch int64) workdomain.DedupeKey {
	return workdomain.DedupeKey(fmt.Sprintf("%s/%s/%d", o, domain.NormalizeScopeID(scopeID), epoch))
}

func encodeTask(t Task) ([]byte, error) { return json.Marshal(t) }

func (s *Service) enqueue(ctx context.Context, tx store.Tx, kind workdomain.KindName, key workdomain.DedupeKey, t Task, due time.Time) error {
	if s.d.Work == nil {
		return nil
	}
	payload, err := encodeTask(t)
	if err != nil {
		return err
	}
	_, _, err = s.d.Work.EnqueueTx(ctx, tx, workapp.EnqueueReq{Kind: kind, Key: key, Payload: payload, Due: due})
	return err
}

func (s *Service) scheduleKeyTx(ctx context.Context, tx store.Tx, kind workdomain.KindName, key workdomain.DedupeKey, t Task, due time.Time) error {
	return scheduleWorkKeyTx(ctx, tx, s.d.Work, kind, key, t, due)
}

func scheduleWorkKeyTx(ctx context.Context, tx store.Tx, q *workapp.Queue, kind workdomain.KindName, key workdomain.DedupeKey, t Task, due time.Time) error {
	if q == nil {
		return nil
	}
	payload, err := encodeTask(t)
	if err != nil {
		return err
	}
	itemID, created, err := q.EnqueueTx(ctx, tx, workapp.EnqueueReq{
		Kind:    kind,
		Key:     key,
		Payload: payload,
		Due:     due,
	})
	if err != nil || created {
		return err
	}
	err = q.RescheduleTx(ctx, tx, workapp.ItemRef{ID: itemID}, due)
	if errors.Is(err, workapp.ErrNotFound) || errors.Is(err, workdomain.ErrTerminal) {
		return nil
	}
	return err
}

// scheduleMaintainTx enqueues or reschedules the single per-(owner, scope_id)
// KindMaintain work item to due inside tx using EnqueueTx + RescheduleTx.
func (s *Service) scheduleMaintainTx(ctx context.Context, tx store.Tx, o kernel.OwnerID, scopeID string, epoch int64, due time.Time) error {
	sc := domain.NormalizeScopeID(scopeID)
	return s.scheduleKeyTx(ctx, tx, KindMaintain, maintainKey(o, sc), Task{Owner: o, ScopeID: sc, Epoch: epoch}, due)
}

// enqueueMaintainTx ensures the per-(owner, scope_id) KindMaintain work item is
// due no later than due without ever pushing an earlier existing item later.
func (s *Service) enqueueMaintainTx(ctx context.Context, tx store.Tx, o kernel.OwnerID, scopeID string, epoch int64, due time.Time) error {
	sc := domain.NormalizeScopeID(scopeID)
	return s.enqueue(ctx, tx, KindMaintain, maintainKey(o, sc), Task{Owner: o, ScopeID: sc, Epoch: epoch}, due)
}

func (s *Service) hasLiveWorkAt(ctx context.Context, sn store.Snapshot, kind workdomain.KindName, key workdomain.DedupeKey) (bool, error) {
	if s.d.Work == nil {
		return false, nil
	}
	items, err := s.d.Work.LiveAt(ctx, sn, kind, string(key))
	if err != nil {
		return false, err
	}
	for _, it := range items {
		if it.Key == key {
			return true, nil
		}
	}
	return false, nil
}

// scheduleRefreshTx enqueues or reschedules the single per-(owner, scope_id,
// epoch) KindRefresh work item inside tx so every card write (foreground or
// background) shares one durable, retryable summary refresh path.
func (s *Service) scheduleRefreshTx(ctx context.Context, tx store.Tx, o kernel.OwnerID, scopeID string, epoch int64, due time.Time) error {
	sc := domain.NormalizeScopeID(scopeID)
	return s.scheduleKeyTx(ctx, tx, KindRefresh, refreshKey(o, sc, epoch), Task{Owner: o, ScopeID: sc, Epoch: epoch}, due)
}

func earlierPtr(a, b *time.Time) *time.Time {
	switch {
	case a == nil && b == nil:
		return nil
	case a == nil:
		t := *b
		return &t
	case b == nil:
		t := *a
		return &t
	case b.Before(*a):
		t := *b
		return &t
	default:
		t := *a
		return &t
	}
}

// nextMaintainDueIn returns the earliest due time across open cursors and
// scheduled gardener work for (o, scopeID). Callers must hold LockScope.
func nextMaintainDueIn(v2 V2Repo, o kernel.OwnerID, scopeID string, resetEpoch int64) (*time.Time, error) {
	minDue, err := v2.MinDueAt(o, scopeID)
	if err != nil {
		return nil, err
	}
	gs, err := v2.GetGardenState(o, scopeID, resetEpoch)
	if err != nil {
		return nil, err
	}
	return earlierPtr(minDue, gs.NextDueAt), nil
}
