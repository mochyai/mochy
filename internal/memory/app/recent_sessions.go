package app

import (
	"context"
	"slices"
	"time"

	convapp "github.com/mochyai/mochy/internal/conversation/app"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
)

const (
	recentSessionWindow    = 7 * 24 * time.Hour
	recentSessionScanLimit = 32
	toolReadSessionName    = "ReadSession"
)

type branchAncestry struct {
	parent    kernel.BranchID
	forkAt    kernel.Seq
	delegate  bool
	ancestors []kernel.BranchID
	gone      bool
}

// physicalAncestors returns b and every physical conv_branches.parent ancestor
// in its tree (caching TreeMap per tree). Walking physical parents rather than
// the message timeline ensures a branch forked from an inherited message still
// sees any intermediate closed parent branch.
func physicalAncestors(ctx context.Context, br convapp.BranchRepo, tree kernel.TreeID, b kernel.BranchID, cache map[kernel.TreeID]convdomain.TreeMap) ([]kernel.BranchID, error) {
	if tree == "" || b == "" {
		return nil, nil
	}
	var (
		tm convdomain.TreeMap
		ok bool
	)
	if cache != nil {
		tm, ok = cache[tree]
	}
	if !ok {
		var err error
		tm, _, err = br.Map(ctx, tree)
		if err != nil {
			return nil, err
		}
		if cache != nil {
			cache[tree] = tm
		}
	}
	out := make([]kernel.BranchID, 0, 4)
	seen := map[kernel.BranchID]bool{}
	for cur := b; cur != "" && !seen[cur]; {
		seen[cur] = true
		out = append(out, cur)
		row, exists := tm.Rows[cur]
		if !exists {
			break
		}
		cur = row.Parent
	}
	return out, nil
}

// collectBranchAncestry reads b's view, fork parent, delegate flag, and the
// union of its physical ancestors and message-path branches. Shared by cursor
// initialization and read-only recent-session eligibility checks.
func collectBranchAncestry(ctx context.Context, br convapp.BranchRepo, b kernel.BranchID, treeCache map[kernel.TreeID]convdomain.TreeMap) (branchAncestry, error) {
	out := branchAncestry{ancestors: []kernel.BranchID{b}}
	if br == nil {
		return out, nil
	}
	v, err := br.ReadView(ctx, b)
	if isGone(err) {
		out.gone = true
		return out, nil
	}
	if err != nil {
		return branchAncestry{}, err
	}
	out.delegate = v.Kind == wire.BranchDelegate
	if len(v.Path) >= 2 {
		out.parent, out.forkAt = v.Path[len(v.Path)-2].Branch, v.Path[len(v.Path)-2].UpTo
	}
	phys, err := physicalAncestors(ctx, br, v.Tree, b, treeCache)
	if err != nil {
		return branchAncestry{}, err
	}
	for _, anc := range phys {
		if !slices.Contains(out.ancestors, anc) {
			out.ancestors = append(out.ancestors, anc)
		}
	}
	for _, seg := range v.Path {
		if !slices.Contains(out.ancestors, seg.Branch) {
			out.ancestors = append(out.ancestors, seg.Branch)
		}
	}
	return out, nil
}

// recentUncoveredSessions returns recent visible sessions of o that either
// have not been processed by memory yet or have new readable messages since
// their last committed cursor. Runs in one read-only DB snapshot and never
// creates or mutates cursors.
func (s *Service) recentUncoveredSessions(ctx context.Context, o kernel.OwnerID, currentBranch kernel.BranchID) (domain.RecentSessions, error) {
	if s.d.DB == nil || s.d.BindRead == nil || s.d.Sessions == nil {
		return domain.RecentSessions{}, nil
	}
	since := s.d.Clock.Now().Add(-recentSessionWindow)
	var out domain.RecentSessions
	if err := s.d.DB.Read(ctx, func(ctx context.Context, sn store.Snapshot) error {
		out = domain.RecentSessions{}
		v2 := s.d.BindRead(sn)
		st, _, err := v2.GetState(o, domain.DefaultScopeID)
		if err != nil {
			return err
		}
		entries, err := s.d.Sessions.RecentVisibleSessionsIn(sn, o, since, recentSessionScanLimit)
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			return nil
		}
		branches := make([]kernel.BranchID, 0, len(entries))
		for _, e := range entries {
			if e.Branch != "" && e.Branch != currentBranch && e.HeadSeq >= 2 {
				branches = append(branches, e.Branch)
			}
		}
		if len(branches) == 0 {
			return nil
		}
		cursors, err := v2.GetCursors(o, domain.DefaultScopeID, branches)
		if err != nil {
			return err
		}
		treeCache := map[kernel.TreeID]convdomain.TreeMap{}
		for _, e := range entries {
			if e.Branch == "" || e.Branch == currentBranch || e.HeadSeq < 2 {
				continue
			}
			cur, hasCursor := cursors[e.Branch]
			if hasCursor {
				if cur.Closed {
					continue
				}
				// Reset retains legacy tainted cursors with progress zeroed and
				// due_at cleared; do not resurface them until new foreground
				// activity schedules them again.
				if st.ResetEpoch > 0 && cur.BranchUpToSeq == 0 && cur.DueAt == nil {
					continue
				}
			} else {
				// Respect generate_memories=false and post-reset clean slate:
				// after a reset, pre-reset cursorless sessions do not reappear.
				if !s.cfg.GenerateMemories || st.ResetEpoch > 0 {
					continue
				}
			}
			fromSeq := max(cur.BranchUpToSeq+1, 2)
			if e.HeadSeq < fromSeq {
				continue
			}
			if !hasCursor {
				ok, err := s.branchEligibleRead(ctx, sn, v2, o, e.Branch, treeCache)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
			}
			probe, err := s.d.Sessions.ProbeRangeIn(ctx, sn, o, e.Branch, fromSeq, 0)
			if isGone(err) {
				continue
			}
			if err != nil {
				return err
			}
			if !probe.HasItems {
				continue
			}
			if len(out.Items) >= domain.RecentSessionsMaxItems {
				out.More = true
				break
			}
			out.Items = append(out.Items, domain.RecentSession{
				SessionID: string(e.Branch),
				Title:     e.Title,
				UpdatedAt: e.LastActivityAt,
				FromSeq:   int64(probe.FromSeq),
				ToSeq:     int64(probe.ToSeq),
				Updated:   hasCursor && cur.BranchUpToSeq > 0,
			})
		}
		return nil
	}); err != nil {
		return domain.RecentSessions{}, err
	}
	return out, nil
}

// branchEligibleRead checks in a read-only snapshot whether a cursorless
// branch is eligible for memory learning (not delegated and neither the branch
// nor any physical/message-path ancestor has a closed cursor).
func (s *Service) branchEligibleRead(ctx context.Context, sn store.Snapshot, v2 V2ReadRepo, o kernel.OwnerID, b kernel.BranchID, treeCache map[kernel.TreeID]convdomain.TreeMap) (bool, error) {
	var br convapp.BranchRepo
	if s.d.Conv != nil {
		br = s.d.Conv.ReadBind(sn).Branches()
	}
	anc, err := collectBranchAncestry(ctx, br, b, treeCache)
	if err != nil {
		return false, err
	}
	if anc.gone || anc.delegate {
		return false, nil
	}
	cursors, err := v2.GetCursors(o, domain.DefaultScopeID, anc.ancestors)
	if err != nil {
		return false, err
	}
	for _, cur := range cursors {
		if cur.Closed {
			return false, nil
		}
	}
	return true, nil
}
