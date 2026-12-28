package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

const SendMessageTool = "SendMessage"

type MessageIntent struct {
	To      kernel.BranchID `json:"to"`
	Message string          `json:"message"`
	Call    string          `json:"call,omitempty"`
}

func (in MessageIntent) Check(source kernel.BranchID) error {
	switch {
	case source == "":
		return fmt.Errorf("%w: SendMessage requires a source session", ErrBadIntent)
	case strings.TrimSpace(string(in.To)) == "":
		return fmt.Errorf("%w: to is required", ErrBadIntent)
	case in.To == source:
		return fmt.Errorf("%w: choose another session", ErrBadIntent)
	case strings.TrimSpace(in.Message) == "":
		return fmt.Errorf("%w: message is required", ErrBadIntent)
	}
	return nil
}

func (u *Attempts) messagePlan(ctx context.Context, parent domain.Record, call DelegationCall) (AdmissionPlan, error) {
	var in MessageIntent
	if err := json.Unmarshal(call.Deferred.Intent, &in); err != nil {
		return AdmissionPlan{}, fmt.Errorf("%w: %v", ErrBadIntent, err)
	}
	if err := in.Check(parent.Branch); err != nil {
		return AdmissionPlan{}, err
	}
	st, err := branchStatus(ctx, u.branches, parent.Owner, in.To)
	if err != nil {
		return AdmissionPlan{}, err
	}
	if st.Deleted {
		return AdmissionPlan{}, convdomain.ErrBranchDeleted
	}
	if u.access != nil {
		ok, err := u.access.Exists(ctx, parent.Owner, in.To)
		if err != nil {
			return AdmissionPlan{}, err
		}
		if !ok {
			return AdmissionPlan{}, convdomain.ErrBranchNotFound
		}
	}
	parentB, err := branchBoundary(ctx, u.stores.EnvBranches, parent.Branch)
	if err != nil {
		return AdmissionPlan{}, err
	}
	targetB, err := branchBoundary(ctx, u.stores.EnvBranches, in.To)
	if err != nil {
		return AdmissionPlan{}, err
	}
	if !parentB.Equal(targetB) {
		return AdmissionPlan{}, envdomain.ErrIsolatedBoundaryRefused
	}
	last, err := u.runs.Last(ctx, in.To)
	if err != nil {
		return AdmissionPlan{}, err
	}
	var cfg domain.ConfigSnapshot
	if last != nil {
		cfg, err = u.config.ResolveWithLast(ctx, parent.Owner, in.To, last)
	} else {
		cfg, err = u.config.Resolve(ctx, parent.Owner, in.To, &AgentSelection{PresetID: agentdomain.BuiltinPrefix + string(agentdomain.ModeChat)})
	}
	if err != nil {
		return AdmissionPlan{}, err
	}
	return AdmissionPlan{Owner: parent.Owner, Tree: st.Tree, Branch: in.To, Target: domain.ExistingBranch(in.To), Key: domain.AdmitKey("session-message:" + string(call.Deferred.Exec)), Config: cfg, RequestHash: hashBytes(call.Deferred.Intent), Message: &msg.Message{Role: "user", Content: in.Message}, Peer: &inboxdomain.PeerSource{Session: parent.Branch, Run: parent.ID}}, nil
}

func (u *Attempts) lockMessageBranches(ctx context.Context, l *actapp.Listing, parent domain.Record, steps []childStep) error {
	var ids []kernel.BranchID
	hasMessage := false
	for _, st := range steps {
		if st.plan.Target.Kind == domain.TargetExisting {
			ids = append(ids, st.plan.Branch)
		}
		hasMessage = hasMessage || st.plan.Peer != nil
	}
	if !hasMessage {
		return nil
	}
	ids = append(ids, parent.Branch)
	slices.Sort(ids)
	for _, id := range slices.Compact(ids) {
		if err := u.stores.conv(l).Branches().LockBranch(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (u *Attempts) commitStep(ctx context.Context, l *actapp.Listing, p AdmissionPlan) (AdmitCommitted, error) {
	if p.Peer != nil {
		v, err := u.stores.conv(l).Branches().WriteView(ctx, p.Branch)
		if err != nil {
			return AdmitCommitted{}, err
		}
		if err = v.Authorize(p.Owner); err != nil {
			return AdmitCommitted{}, err
		}
		if v.Deleted {
			return AdmitCommitted{}, convdomain.ErrBranchDeleted
		}
		visible, err := l.BranchVisible(ctx, p.Owner, p.Branch)
		if err != nil {
			return AdmitCommitted{}, err
		}
		if !visible {
			return AdmitCommitted{}, convdomain.ErrBranchNotFound
		}
	}
	// Re-verify caller/target boundary inside the commit Tx for cross-session
	// SendMessage and Agent(session_id) follow-ups.
	if u.stores.Env != nil && p.Target.Kind == domain.TargetExisting {
		var caller kernel.BranchID
		switch {
		case p.Peer != nil:
			caller = p.Peer.Session
		case p.Delegate != nil:
			caller = p.Delegate.ParentBranch
		}
		if caller != "" {
			// Fence BOTH caller and target branches via LockShared (FOR SHARE on PG)
			// in deterministic ascending branch_id order (Step 2 of global lock order)
			// so concurrent SetEnvLocked toggles serialize cleanly against cross-
			// session messages and follow-ups.
			repo := u.stores.Env(l.Tx()).Branches
			first, second := caller, p.Branch
			if second < first {
				first, second = second, first
			}
			firstB, err := lockBranchBoundaryShared(ctx, repo, first)
			if err != nil {
				return AdmitCommitted{}, err
			}
			secondB := firstB
			if second != first {
				secondB, err = lockBranchBoundaryShared(ctx, repo, second)
				if err != nil {
					return AdmitCommitted{}, err
				}
			}
			if !firstB.Equal(secondB) {
				return AdmitCommitted{}, envdomain.ErrIsolatedBoundaryRefused
			}
		}
	}
	return u.stores.admitIn(ctx, l, p)
}

func lockBranchBoundaryShared(ctx context.Context, repo envapp.BranchEnvRepo, b kernel.BranchID) (envdomain.Boundary, error) {
	if repo == nil || b == "" {
		return envdomain.PersonalBoundary(), nil
	}
	e, err := repo.LockShared(ctx, b)
	if errors.Is(err, store.ErrNotFound) {
		return envdomain.PersonalBoundary(), nil
	}
	if err != nil {
		return envdomain.Boundary{}, err
	}
	return e.Boundary(), nil
}

func (c DelegationCall) label() (string, string) {
	var in struct{ Call string }
	if err := json.Unmarshal(c.Deferred.Intent, &in); err != nil {
		in.Call = ""
	}
	if c.Deferred.Kind == tool.DeferSessionMessage {
		return SendMessageTool, in.Call
	}
	return AgentTool, in.Call
}

func messageReceipt(branch kernel.BranchID, item string) []byte {
	b, _ := json.Marshal(map[string]any{"success": true, "message": "Message queued for delivery in the current or next run.", "session_id": branch, "item_id": item}) // fixed primitives; always marshals
	return b
}

func (c DelegationCall) failure(err error) []byte {
	if c.Deferred.Kind == tool.DeferSessionMessage {
		return []byte(toolrt.MessageFailure(err))
	}
	return []byte(toolrt.ErrorText(fmt.Errorf("start sub-agent: %w", err)))
}
