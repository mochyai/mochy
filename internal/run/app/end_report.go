package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/run/domain"
	ldomain "github.com/mochyai/mochy/internal/run/domain/loop"
)

// errBoundaryUnverified marks an isolation boundary lookup failure during
// subagent report generation: cross-boundary permission is unverified, so
// fallback handling must not expose child failure text or deliver a notice.
var errBoundaryUnverified = errors.New("run: isolation boundary check failed")

// subagentReport is what parentBranch reads once r ended with o, in the
// foreground and as a background notice alike (old formatSubagentResult):
// how it ended, its branch, tree and environment, the environment
// parentBranch works in, and its last non-blank answer.
func (s Stores) subagentReport(ctx context.Context, l *actapp.Listing, r domain.Record, parentBranch kernel.BranchID, o execdomain.Outcome) (string, error) {
	if s.Env != nil && parentBranch != "" {
		repo := s.Env(l.Tx()).Branches
		childB, err := branchBoundary(ctx, repo, r.Branch)
		if err != nil {
			return "", fmt.Errorf("%w: %w", errBoundaryUnverified, err)
		}
		parentB, err := branchBoundary(ctx, repo, parentBranch)
		if err != nil {
			return "", fmt.Errorf("%w: %w", errBoundaryUnverified, err)
		}
		if !childB.Equal(parentB) {
			return "", envdomain.ErrIsolatedBoundaryRefused
		}
	}
	v, err := convapp.NewFoldBranch(s.conv(l).Branches()).Do(ctx, r.Branch)
	if err != nil {
		return "", err
	}
	res := ldomain.SubagentResult{Status: ldomain.SubagentStatus(string(o.Status), o.FailureKind),
		Run: r.ID, Branch: r.Branch, Tree: r.Tree, Error: o.Reason}
	for i := len(v.Entries) - 1; i >= 0 && res.Text == ""; i-- {
		if n, ok := v.Entries[i].Entry.(wire.Node); ok && n.Origin.Run == r.ID {
			res.Text = answerText(n)
		}
	}
	if res.Env, err = s.focusOf(ctx, l.Tx(), r.Branch); err != nil {
		return "", err
	}
	if res.Env != "" && parentBranch != "" {
		if res.ParentEnv, err = s.focusOf(ctx, l.Tx(), parentBranch); err != nil {
			return "", err
		}
	}
	if res.BackgroundWorkPending, err = s.subagentPending(ctx, l, r, o); err != nil {
		return "", err
	}
	return res.String(), nil
}

// answerText joins the text parts of an assistant node.
func answerText(n wire.Node) string {
	if n.Role != wire.RoleAssistant || n.Superseded {
		return ""
	}
	var texts []string
	for _, p := range n.Parts {
		if t, ok := p.(wire.Text); ok && strings.TrimSpace(t.Text) != "" {
			texts = append(texts, t.Text)
		}
	}
	return strings.Join(texts, "\n\n")
}
