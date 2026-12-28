package app

import (
	"context"
	"errors"
	"fmt"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/run/domain"
)

type WakeKind string

// WakeBranch: inbox items may wait on an idle branch. A parked run is
// woken by the Tx that settles what it waits for, on its own work item,
// not by a run.wake.
const WakeBranch WakeKind = "branch"

// WakeJob is the payload of a run.wake item: the branch it admits on.
type WakeJob struct {
	Kind   WakeKind
	Owner  kernel.OwnerID
	Branch kernel.BranchID
}

// DedupeKey merges wake jobs per branch.
func (j WakeJob) DedupeKey() string { return "wake:branch:" + string(j.Branch) }

// Wakes holds the run.wake job handlers.
type Wakes struct {
	admission *Admission
	inbox     *inboxapp.Service
}

// NewWakes admits through a and wakes on a's stores.
func NewWakes(a *Admission, inbox *inboxapp.Service) *Wakes {
	return &Wakes{admission: a, inbox: inbox}
}

var (
	// errWakeNothingClaimed aborts a wake admission Tx when all pending items
	// were withdrawn or claimed before the Tx ran, preventing an empty run.
	errWakeNothingClaimed = errors.New("run: wake claimed no pending items")
	// errWakeHeadChanged aborts a wake admission Tx when the queue head or
	// effective turn config changed since planning, so WakeOnFacts replans.
	errWakeHeadChanged = errors.New("run: wake queue head changed before claim")
)

const wakePlanRetries = 4

type wakePlan struct {
	newest   inboxdomain.Seq
	wokenFor inboxdomain.Seq
	config   []byte
	headID   inboxdomain.ItemID
	headSeq  inboxdomain.Seq
	isolated bool
}

// WakeOnFacts admits a wake run when the branch is idle and inbox items
// wait, as domain.DecideWake decides; its admission moves them into
// history. The run starts with the config of the earliest pending
// Turn that carries one, else resolves the branch's effective selection
// (falling back to last.Config on legacy snapshots or unavailable presets).
// A branch with neither is left alone and its items stay pending. item is
// the run.wake item's ID, stable across retries, so a retried admission
// replays instead of opening a second run. A writer key the last run still
// holds is ErrBranchHeld, which the run.wake item retries after its backoff.
func (u *Wakes) WakeOnFacts(ctx context.Context, j WakeJob, item string) error {
	// Nothing pending decides WakeNone whatever the runs are, so they are
	// not read.
	items, err := u.inbox.Pending(ctx, j.Branch)
	if err != nil || len(items) == 0 {
		return err
	}
	a := u.admission
	for range wakePlanRetries {
		active, err := a.runs.Active(ctx, j.Branch)
		if err != nil {
			return err
		}
		if active != nil {
			return nil
		}
		last, err := a.runs.Last(ctx, j.Branch)
		if err != nil {
			return err
		}
		// Re-read pending items after runs: a run that claimed the items in
		// between then leaves nothing to wake for.
		items, err = u.inbox.Pending(ctx, j.Branch)
		if err != nil || len(items) == 0 {
			return err
		}
		plan, ok := planWakeBatch(items)
		if !ok {
			return nil
		}
		s := domain.WakeState{Active: active, Last: last, Newest: int64(plan.newest), HasConfig: plan.config != nil}
		if last != nil && last.Kind == domain.KindWake {
			claimed, err := u.inbox.ClaimedMax(ctx, last.ID)
			if err != nil {
				return err
			}
			s.LastClaimed = int64(claimed)
		}
		if domain.DecideWake(s) != domain.WakeAdmit {
			return nil
		}
		var (
			cfg       domain.ConfigSnapshot
			sendMount *envapp.SendMount
		)
		if plan.config != nil {
			cfg, sendMount, err = wakeConfig(j.Owner, plan.config)
			if err != nil {
				return err
			}
		} else {
			// Read branch selection / re-resolve preset only after DecideWake
			// commits to waking and no pending Turn carries its own config, so
			// idle wakes and turn-config wakes add zero DB queries.
			cfg, err = a.config.ResolveWithLast(ctx, j.Owner, j.Branch, last)
			if err != nil {
				return err
			}
			if pureImage(cfg) {
				// Never wake a pure-image model for TaskNotices alone; if a
				// pending Turn waits behind them, wake that Turn alone with
				// its own config (if any).
				tp, hasTurn := planFirstTurn(items, plan.newest)
				if !hasTurn {
					return nil
				}
				plan = tp
				if plan.config != nil {
					cfg, sendMount, err = wakeConfig(j.Owner, plan.config)
					if err != nil {
						return err
					}
				}
			}
		}
		_, err = a.admit(ctx, admission{
			owner:      j.Owner,
			target:     domain.ExistingBranch(j.Branch),
			kind:       domain.KindWake,
			key:        domain.AdmitKey(fmt.Sprintf("wake:%s:%d", item, plan.headSeq)),
			config:     &cfg,
			wokenFor:   int64(plan.wokenFor),
			wakeHead:   plan.headID,
			wakeSeq:    plan.headSeq,
			wakeConfig: plan.config,
			isolated:   plan.isolated,
			sendMount:  sendMount,
		})
		if errors.Is(err, errWakeHeadChanged) {
			continue
		}
		// A run admitted meanwhile absorbs the items; a deleted branch has no
		// one left to wake; withdrawn items leave nothing to claim.
		if errors.Is(err, domain.ErrSlotBusy) || errors.Is(err, wire.ErrBranchDeleted) || errors.Is(err, errWakeNothingClaimed) {
			return nil
		}
		return err
	}
	return errWakeHeadChanged
}

// planWakeBatch inspects pending items in Seq order using inbox/domain's
// admission selector and returns the tail Seq (newest), the highest Seq this
// wake run will claim (wokenFor), the expected head item, and the frozen turn
// config for this wake batch. An isolated pure-image turn wakes alone
// (wokenFor = its own Seq) so subsequent queued items still wake via
// DecideWake even if the first item fails. Pure-image notice guarding happens
// in WakeOnFacts once the effective config is resolved.
func planWakeBatch(items []inboxdomain.Item) (wakePlan, bool) {
	if len(items) == 0 {
		return wakePlan{}, false
	}
	var newest inboxdomain.Seq
	for _, it := range items {
		newest = max(newest, it.Seq())
	}
	if it := items[0]; it.Content().Isolated {
		return wakePlan{
			newest:   newest,
			wokenFor: it.Seq(),
			config:   it.Config(),
			headID:   it.ID(),
			headSeq:  it.Seq(),
			isolated: true,
		}, true
	}
	idxs := inboxdomain.SelectClaimableAdmission(items, 0, true)
	if len(idxs) == 0 {
		return wakePlan{}, false
	}
	batch := make([]inboxdomain.Item, 0, len(idxs))
	for _, idx := range idxs {
		batch = append(batch, items[idx])
	}
	var config []byte
	for i := range batch {
		if batch[i].Kind() == inboxdomain.Turn && len(batch[i].Config()) > 0 {
			config = batch[i].Config()
			break
		}
	}
	return wakePlan{
		newest:   newest,
		wokenFor: batch[len(batch)-1].Seq(),
		config:   config,
		headID:   batch[0].ID(),
		headSeq:  batch[0].Seq(),
	}, true
}

// planFirstTurn picks the earliest pending Turn item so a pure-image branch
// never wakes on TaskNotices alone while still letting a queued Turn wake
// isolated (so admission claims that specific Turn rather than mismatching
// a preceding TaskNotice head).
func planFirstTurn(items []inboxdomain.Item, newest inboxdomain.Seq) (wakePlan, bool) {
	for _, it := range items {
		if it.Kind() == inboxdomain.Turn {
			return wakePlan{
				newest:   newest,
				wokenFor: it.Seq(),
				config:   it.Config(),
				headID:   it.ID(),
				headSeq:  it.Seq(),
				isolated: true,
			}, true
		}
	}
	return wakePlan{}, false
}

// wakeConfig decodes a pending Turn's frozen config and prepared mount intent.
func wakeConfig(owner kernel.OwnerID, config []byte) (domain.ConfigSnapshot, *envapp.SendMount, error) {
	cfg, mount, err := domain.DecodeTurnConfig(config)
	if err != nil || mount == nil {
		return cfg, nil, err
	}
	if *mount == "" {
		return cfg, &envapp.SendMount{Detach: true}, nil
	}
	return cfg, &envapp.SendMount{Info: envdomain.MachineInfo{Machine: *mount, Owner: owner}}, nil
}
