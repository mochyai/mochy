package app

import (
	"context"

	"errors"

	"maps"
	"slices"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/redact"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
)

type SessionReads struct {
	DB           store.DB
	Activity     actapp.GetSessions
	Exec         *execapp.Service
	Inbox        *inboxapp.Service
	Conversation *convapp.Service
	EnvBranches  envapp.BranchEnvRepo
}

type SessionSummary struct {
	ID         kernel.BranchID `json:"id"`
	Title      string          `json:"title"`
	Status     string          `json:"status"`
	UpdatedAt  time.Time       `json:"updatedAt"`
	Preview    string          `json:"preview"`
	Tree       kernel.TreeID   `json:"tree_id"`
	Parent     kernel.BranchID `json:"parent_session_id,omitempty"`
	Run        kernel.RunID    `json:"run_id,omitempty"`
	Pending    int             `json:"pending_input_count"`
	Background bool            `json:"background_work_pending"`
	Pinned     bool            `json:"pinned"`
	PinIndex   int             `json:"pinnedIndex,omitempty"`
}

func summary(e actapp.SessionEntry, w execapp.SessionWork) SessionSummary {
	s := SessionSummary{ID: e.Branch, Tree: e.Tree, Parent: e.Parent, Title: redact.TruncatedPreview(e.Title), Preview: redact.TruncatedPreview(e.Preview), UpdatedAt: e.LastActivityAt, Pinned: e.Pinned, Pending: e.Pending, Run: e.LatestRun, Status: "idle", Background: w.Background}
	if w.Run != "" {
		s.Run = w.Run
		s.Status = "running"
		if e.Waiting {
			s.Status = "waiting_for_user"
		}
	}
	return s
}

type seqRangeCursor struct {
	FrozenHead     kernel.Seq `json:"frozen_head"`
	FromSeq        kernel.Seq `json:"from_seq"`
	ToSeq          kernel.Seq `json:"to_seq"`
	MaxChars       int        `json:"max_chars"`
	IncludeOutputs bool       `json:"include_outputs,omitempty"`
	IncludeContext bool       `json:"include_context,omitempty"`
	Seq            kernel.Seq `json:"seq"`
}

type sessionCursor struct {
	Owner   kernel.OwnerID  `json:"owner"`
	Session kernel.BranchID `json:"session,omitempty"`
	Time    time.Time       `json:"at,omitzero"`
	ID      kernel.BranchID `json:"id,omitempty"`
	Ref     wire.NodeRef    `json:"ref,omitzero"`
	Range   *seqRangeCursor `json:"range,omitempty"`
}

func decodeCursor(raw string, owner kernel.OwnerID, b kernel.BranchID) (sessionCursor, error) {
	var c sessionCursor
	if raw == "" {
		return c, nil
	}
	if err := kernel.DecodeStrictPageCursor(raw, &c); err != nil {
		return c, convapp.ErrBadCursor
	}
	if c.Owner != owner || c.Session != b {
		return c, convapp.ErrBadCursor
	}
	if b == "" {
		if c.Range != nil || c.Ref != (wire.NodeRef{}) || c.ID == "" || c.Time.IsZero() {
			return c, convapp.ErrBadCursor
		}
		return c, nil
	}
	if c.Range != nil {
		if c.ID != "" || !c.Time.IsZero() || c.Ref != (wire.NodeRef{}) || !validSeqRangeCursor(*c.Range) {
			return c, convapp.ErrBadCursor
		}
		return c, nil
	}
	if c.ID != "" || !c.Time.IsZero() || c.Ref.Branch == "" || c.Ref.Seq <= 0 {
		return c, convapp.ErrBadCursor
	}
	return c, nil
}

func validSeqRangeCursor(r seqRangeCursor) bool {
	if r.FrozenHead < 1 || r.FromSeq < 2 || r.ToSeq > r.FrozenHead || r.ToSeq < r.FromSeq {
		return false
	}
	if r.MaxChars < 0 || r.MaxChars > 20000 {
		return false
	}
	return r.Seq >= r.FromSeq && r.Seq <= r.ToSeq
}

// DecodeSeqRangeCursor decodes a ReadSession sequence-range continuation
// cursor for (owner, session), returning the range's initial FromSeq, the
// page's actual resume start Seq, and the range's target ToSeq.
func DecodeSeqRangeCursor(raw string, owner kernel.OwnerID, session kernel.BranchID) (fromSeq, pageStartSeq, toSeq kernel.Seq, ok bool) {
	if raw == "" || session == "" {
		return 0, 0, 0, false
	}
	c, err := decodeCursor(raw, owner, session)
	if err != nil || c.Range == nil {
		return 0, 0, 0, false
	}
	return c.Range.FromSeq, c.Range.Seq, c.Range.ToSeq, true
}

type ListSessionOptions struct {
	Caller kernel.BranchID `json:"-"`
	Mode   string
	Limit  *int
	Cursor string
}

func (s SessionReads) List(ctx context.Context, o kernel.OwnerID, a ListSessionOptions) (map[string]any, error) {
	limit := 10
	if a.Limit != nil {
		limit = *a.Limit
	}
	history := a.Mode == "history"
	if limit < 1 || limit > 50 || (!history && (a.Cursor != "" || a.Mode != "" && a.Mode != "recent")) {
		return nil, errors.New("expected recent or history, limit 1–50, and a cursor only for history")
	}
	c, err := decodeCursor(a.Cursor, o, "")
	if err != nil {
		return nil, err
	}
	var (
		filterBoundary bool
		callerB        envdomain.Boundary
	)
	if a.Caller != "" && s.EnvBranches != nil {
		callerB, err = branchBoundary(ctx, s.EnvBranches, a.Caller)
		if err != nil {
			return nil, err
		}
		filterBoundary = true
	}
	out := map[string]any{}
	var (
		pins  []SessionSummary
		items []SessionSummary
	)
	if history && filterBoundary {
		matched, nextCur, err := s.listFilteredHistory(ctx, o, c, limit, callerB)
		if err != nil {
			return nil, err
		}
		if matched == nil {
			matched = []SessionSummary{}
		}
		out["sessions"] = matched
		if nextCur != "" {
			out["nextCursor"] = nextCur
		} else {
			out["nextCursor"] = nil
		}
		return out, nil
	}
	err = s.DB.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
		work, err := s.sessionWork(sn, o)
		if err != nil {
			return err
		}
		var rows []actapp.SessionEntry
		if history {
			rows, err = s.Activity.History(sn, o, c.Time, c.ID, limit+1)
			if err != nil {
				return err
			}
			out["nextCursor"] = nil
			if len(rows) > limit {
				rows = rows[:limit]
				last := rows[limit-1]
				out["nextCursor"], err = kernel.EncodePageCursor(sessionCursor{Owner: o, Time: last.LastActivityAt, ID: last.Branch})
				if err != nil {
					return err
				}
			}
		} else {
			fetchLimit := limit
			if filterBoundary {
				fetchLimit = max(limit*4, 200)
			}
			var rawPins []actapp.SessionEntry
			rawPins, rows, err = s.Activity.Recent(sn, o, slices.Collect(maps.Keys(work)), fetchLimit)
			if err != nil {
				return err
			}
			pins = make([]SessionSummary, len(rawPins))
			for i, e := range rawPins {
				pins[i] = summary(e, work[e.Branch])
				pins[i].PinIndex = i + 1
			}
		}
		items = make([]SessionSummary, len(rows))
		for i, e := range rows {
			items[i] = summary(e, work[e.Branch])
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if filterBoundary {
		items, err = s.filterByBoundary(ctx, items, callerB)
		if err != nil {
			return nil, err
		}
		if len(items) > limit {
			items = items[:limit]
		}
		if !history {
			pins, err = s.filterByBoundary(ctx, pins, callerB)
			if err != nil {
				return nil, err
			}
			for i := range pins {
				pins[i].PinIndex = i + 1
			}
		}
	}
	if !history {
		if pins == nil {
			pins = []SessionSummary{}
		}
		out["pinnedSessions"] = pins
	}
	if items == nil {
		items = []SessionSummary{}
	}
	out["sessions"] = items
	return out, nil
}

// listFilteredHistory paginates activity history while filtering by callerB
// BEFORE applying limit, so nextCursor only ever encodes a matching same-boundary
// branch and never leaks foreign or personal session IDs.
func (s SessionReads) listFilteredHistory(ctx context.Context, o kernel.OwnerID, c sessionCursor, limit int, callerB envdomain.Boundary) ([]SessionSummary, string, error) {
	batchSize := max(limit*2, 50)
	curTime, curID := c.Time, c.ID
	var (
		matched     []SessionSummary
		matchedRows []actapp.SessionEntry
	)
	for len(matched) <= limit {
		var (
			work map[kernel.BranchID]execapp.SessionWork
			rows []actapp.SessionEntry
		)
		if err := s.DB.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			var err error
			work, err = s.sessionWork(sn, o)
			if err != nil {
				return err
			}
			rows, err = s.Activity.History(sn, o, curTime, curID, batchSize)
			return err
		}); err != nil {
			return nil, "", err
		}
		if len(rows) == 0 {
			break
		}
		for _, r := range rows {
			b, err := branchBoundary(ctx, s.EnvBranches, r.Branch)
			if err != nil {
				return nil, "", err
			}
			if !b.Equal(callerB) {
				continue
			}
			matched = append(matched, summary(r, work[r.Branch]))
			matchedRows = append(matchedRows, r)
			if len(matched) > limit {
				break
			}
		}
		if len(rows) < batchSize {
			break
		}
		last := rows[len(rows)-1]
		curTime, curID = last.LastActivityAt, last.Branch
	}
	var nextCur string
	if len(matched) > limit {
		matched = matched[:limit]
		lastMatch := matchedRows[limit-1]
		var err error
		nextCur, err = kernel.EncodePageCursor(sessionCursor{Owner: o, Time: lastMatch.LastActivityAt, ID: lastMatch.Branch})
		if err != nil {
			return nil, "", err
		}
	}
	return matched, nextCur, nil
}

func (s SessionReads) filterByBoundary(ctx context.Context, in []SessionSummary, want envdomain.Boundary) ([]SessionSummary, error) {
	out := make([]SessionSummary, 0, len(in))
	for _, item := range in {
		b, err := branchBoundary(ctx, s.EnvBranches, item.ID)
		if err != nil {
			return nil, err
		}
		if want.Equal(b) {
			out = append(out, item)
		}
	}
	return out, nil
}

// RecentVisibleSessionsIn returns up to limit non-hidden, non-deleted,
// non-delegated visible sessions of o with last activity at or after since
// within the caller's read snapshot, ordered most-recent first.
func (s SessionReads) RecentVisibleSessionsIn(sn store.Snapshot, o kernel.OwnerID, since time.Time, limit int) ([]actapp.SessionEntry, error) {
	if limit <= 0 {
		return nil, nil
	}
	return s.Activity.RecentNonDelegated(sn, o, since, limit)
}

// RecentVisibleBranches returns up to limit non-hidden, non-deleted,
// non-delegated visible branches of o with last activity at or after from,
// ordered most-recent first.
func (s SessionReads) RecentVisibleBranches(ctx context.Context, o kernel.OwnerID, from time.Time, limit int) ([]kernel.BranchID, error) {
	if limit <= 0 {
		return nil, nil
	}
	var out []kernel.BranchID
	err := s.DB.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
		var err error
		out, err = s.Activity.RecentVisibleBranchIDs(sn, o, from, limit)
		return err
	})
	return out, err
}

// RecentVisibleModels returns distinct non-empty LastModel values from up to
// limit most-recently-active visible non-delegated branches of o, ordered
// most-recent first.
func (s SessionReads) RecentVisibleModels(ctx context.Context, o kernel.OwnerID, limit int) ([]string, error) {
	if limit <= 0 {
		return nil, nil
	}
	var out []string
	err := s.DB.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
		out = nil
		rows, err := s.Activity.NonDelegatedHistory(sn, o, time.Time{}, "", min(limit, 100))
		if err != nil {
			return err
		}
		seen := make(map[string]bool, len(rows))
		for _, e := range rows {
			if e.LastModel != "" && !seen[e.LastModel] {
				seen[e.LastModel] = true
				out = append(out, e.LastModel)
			}
		}
		return nil
	})
	return out, err
}

func (s SessionReads) sessionWork(sn store.Snapshot, owner kernel.OwnerID) (map[kernel.BranchID]execapp.SessionWork, error) {
	wakes, err := s.pendingSessionWork(sn, owner, nil)
	if err != nil {
		return nil, err
	}
	return s.Exec.SessionWorkAt(sn, owner, wakes)
}

func (s SessionReads) pendingSessionWork(sn store.Snapshot, owner kernel.OwnerID, branches []kernel.BranchID) ([]kernel.BranchID, error) {
	ns, err := s.Inbox.NoticeStatesAt(sn, owner, branches, nil)
	if err != nil || len(ns) == 0 {
		return nil, err
	}
	var pending []kernel.BranchID
	for _, n := range ns {
		if n.Pending {
			pending = append(pending, n.Branch)
		}
	}
	rows, err := s.Exec.LatestRunsAt(sn, pending)
	if err != nil {
		return nil, err
	}
	var failed []kernel.RunID
	for _, row := range rows {
		r := recordOf(row)
		if r.Kind == domain.KindWake && domain.IsFailure(r.Outcome) {
			failed = append(failed, r.ID)
		}
	}
	if len(failed) > 0 {
		claimed, err := s.Inbox.NoticeStatesAt(sn, owner, nil, failed)
		if err != nil {
			return nil, err
		}
		ns = append(ns, claimed...)
	}
	return wakeBranches(rows, ns, nil), nil
}
