package app

import (
	"context"
	"errors"
	"fmt"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
)

// SendNow posts a message that takes over the conversation: foreground
// delegations move to the background and the questions the run waits for
// are superseded, which wakes it. On an idle branch it is Send.
type SendNow struct{ admission *Admission }

// NewSendNow commits on a's stores.
func NewSendNow(a *Admission) *SendNow { return &SendNow{admission: a} }

func (u *SendNow) Do(ctx context.Context, p kernel.Principal, in SendInput) (AdmitOutput, error) {
	out, err := u.once(ctx, p, in)
	if errors.Is(err, store.ErrVersionConflict) {
		out, err = u.once(ctx, p, in)
	}
	return out, err
}

func (u *SendNow) once(ctx context.Context, p kernel.Principal, in SendInput) (AdmitOutput, error) {
	if in.EnvPolicy != agentdomain.EnvPolicyDefault && in.EnvPolicy != agentdomain.EnvPolicyIsolated {
		return AdmitOutput{}, fmt.Errorf("%w: invalid env_policy %q", domain.ErrInvalidRun, in.EnvPolicy)
	}
	active, err := u.active(ctx, p, in.Branch)
	if err != nil {
		return AdmitOutput{}, err
	}
	if active == nil {
		return u.admission.Send(ctx, p, in)
	}
	// A pure-image run has no round boundary to deliver at, and a pure-image
	// turn runs alone under its own config: either way the message is queued
	// for a run end, as Send queues it.
	pure, err := u.pureImage(ctx, p, in, active)
	if err != nil {
		return AdmitOutput{}, err
	}
	if pure {
		queued := in
		queued.Queue = true
		return u.admission.Send(ctx, p, queued)
	}
	// The message joins the active run, reusing its config: its model, mode,
	// file-attachment support, isolation boundary, and early-stop claim are
	// validated with the same rules as admit_tx.go.
	joined, err := u.admission.resolveQuotes(ctx, p.Owner, domain.ExistingBranch(in.Branch), in.Message)
	if err != nil {
		return AdmitOutput{}, err
	}
	ic, err := u.admission.checkImages(ctx, p.Owner, joined, in.ShareTargets)
	if err != nil {
		return AdmitOutput{}, err
	}
	if ic.count > 0 || ic.fileCount > 0 {
		run, err := u.admission.validateRun(ctx, p.Owner, active.Config, ic.count, true)
		if err != nil {
			return AdmitOutput{}, err
		}
		if ic.fileCount > 0 && len(active.Config.Body) > 0 && (run.pure || run.cfg.Mode != agentdomain.ModeAgent) {
			return AdmitOutput{}, fmt.Errorf("%w: file attachments require agent mode", ErrUnsupportedContent)
		}
		if ic.oversizedPixels != nil {
			if !u.admission.canPullAttachments(run.cfg) {
				return AdmitOutput{}, ic.oversizedPixels
			}
			// >64M-pixel turns relying on cloud_pull run isolated under their
			// own config, matching admit.go.
			queued := in
			queued.Queue = true
			return u.admission.Send(ctx, p, queued)
		}
	}
	admIn := sendAdmission(p, in)
	mount, err := u.admission.prepareMount(ctx, admIn)
	if err != nil {
		return AdmitOutput{}, err
	}
	var presetEnvPolicy string
	if len(active.Config.Body) > 0 {
		if cfg, decErr := agentapp.DecodeRunConfig(active.Config.Body); decErr == nil {
			presetEnvPolicy = cfg.EnvPolicy
		}
	}
	requireIsolated := in.EnvPolicy == agentdomain.EnvPolicyIsolated || presetEnvPolicy == agentdomain.EnvPolicyIsolated
	hash, sentHash, err := requestHashes(admIn)
	if err != nil {
		return AdmitOutput{}, err
	}
	var stopRef StopRef
	if in.Key != "" {
		stopRef = StopRef{Owner: p.Owner, Exec: domain.UserRootExec(p.Owner, in.Key)}
	}
	rp := ReleasePlan{Run: *active, Branch: in.Branch, Message: joined, Key: in.Key, RequestHash: hash, SentHash: sentHash}
	s := u.admission.stores
	err = s.inTx(ctx, func(ctx context.Context, tx store.Tx, l *actapp.Listing) error {
		fresh, err := s.stoppedEarly(ctx, tx, stopRef)
		if err != nil {
			return err
		}
		var replayed bool
		if !fresh {
			r, err := s.BindRuns(tx).ByAdmitKey(ctx, p.Owner, in.Key)
			if err != nil {
				return err
			}
			if r != nil {
				return fmt.Errorf("%w: %s", ErrAdmitKeyTaken, in.Key)
			}
			if in.Key != "" {
				if _, _, ierr := s.inbox(l).Items.Get(ctx, inboxdomain.ItemIDFor(p.Owner, inboxdomain.IdempotencyKey(in.Key))); ierr == nil {
					replayed = true
				} else if !errors.Is(ierr, inboxapp.ErrNotFound) {
					return ierr
				}
			}
		}
		if err := s.checkExistingBranch(ctx, l, s.conv(l), p.Owner, in.Branch, false, requireIsolated, mount); err != nil {
			return err
		}
		if err := s.releaseIn(ctx, l, rp); err != nil {
			return err
		}
		if !replayed && len(in.ShareTargets) > 0 {
			if err := u.admission.shareFileIDsInTx(ctx, tx, p.Owner, in.ShareTargets); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return AdmitOutput{}, err
	}
	return AdmitOutput{Run: active.ID, Exec: active.Exec(), Tree: active.Tree, Branch: in.Branch, Queued: true}, nil
}

// pureImage reports whether in, sent while active runs, is queued instead
// of joining: active's model or the model in switches to makes images only.
// Only a switch to another model reads the catalog; one it cannot show
// makes no images, and the message joins as the selection is otherwise
// ignored when joining.
func (u *SendNow) pureImage(ctx context.Context, p kernel.Principal, in SendInput, active *domain.Record) (bool, error) {
	if pureImage(active.Config) {
		return true, nil
	}
	if in.Agent == nil || in.Agent.Model == "" {
		return false, nil
	}
	if cfg, err := agentapp.DecodeRunConfig(active.Config.Body); err == nil && string(cfg.Model) == in.Agent.Model {
		return false, nil
	}
	f, err := factsNow(ctx, u.admission.models, p.Owner, modeldomain.ModelID(in.Agent.Model))
	return f.Capabilities().IsPureImage(), err
}

// TakeOver is send-now for a turn already queued on b and set to deliver
// now: the active run's foreground delegations move to the background and
// its questions are superseded, so the turn reaches the model at the next
// boundary. An idle branch has nothing to take over; its
// wake delivers the turn.
func (u *SendNow) TakeOver(ctx context.Context, p kernel.Principal, b kernel.BranchID) error {
	err := u.takeOver(ctx, p, b)
	if errors.Is(err, store.ErrVersionConflict) {
		err = u.takeOver(ctx, p, b)
	}
	return err
}

func (u *SendNow) takeOver(ctx context.Context, p kernel.Principal, b kernel.BranchID) error {
	active, err := u.active(ctx, p, b)
	if err != nil || active == nil {
		return err
	}
	// A pure-image run has no boundary for the turn to take over at.
	if pureImage(active.Config) {
		return nil
	}
	return u.admission.stores.release(ctx, ReleasePlan{Run: *active, Branch: b})
}

// active is the run writing b, nil when b is idle. An active run of
// another owner writes another owner's branch (domain.CheckOwner), refused
// before anything of the run is read.
func (u *SendNow) active(ctx context.Context, p kernel.Principal, b kernel.BranchID) (*domain.Record, error) {
	r, err := u.admission.runs.Active(ctx, b)
	if err != nil || r == nil {
		return nil, err
	}
	if err := domain.CheckOwner(p.Owner, r.Owner); err != nil {
		return nil, fmt.Errorf("%w: branch %s", err, b)
	}
	if RecordProps(ctx, nil, *r).Hidden {
		return nil, convdomain.ErrBranchNotFound
	}
	return r, nil
}
