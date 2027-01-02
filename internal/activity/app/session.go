package app

import (
	"context"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// SessionPage selects actual branches, including the ones folded into a sidebar line.
type SessionPage struct {
	Owner            kernel.OwnerID
	Branch           kernel.BranchID
	Tree             kernel.TreeID
	Pins, Recent     bool
	OnlyLive         bool
	Live             []kernel.BranchID
	Before           time.Time
	Since            time.Time
	AfterID          kernel.BranchID
	Limit            int
	ExcludeDelegated bool
	IDsOnly          bool
}

// SessionEntry is the activity summary of one addressable branch.
type SessionEntry struct {
	Branch, Parent  kernel.BranchID
	Tree            kernel.TreeID
	Title, Preview  string
	LastActivityAt  time.Time
	LatestRun       kernel.RunID
	LastModel       string
	HeadSeq         kernel.Seq
	Pending         int
	Waiting, Pinned bool
}

// GetSessions reads a session's activity from the same snapshot as its run state.
type GetSessions struct {
	page func(store.Snapshot, SessionPage) ([]SessionEntry, error)
}

func NewGetSessions(read func(store.Snapshot, SessionPage) ([]SessionEntry, error)) GetSessions {
	return GetSessions{page: read}
}

func (u GetSessions) Branch(sn store.Snapshot, owner kernel.OwnerID, b kernel.BranchID) (*SessionEntry, error) {
	rows, err := u.page(sn, SessionPage{Owner: owner, Branch: b})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

func (u GetSessions) History(sn store.Snapshot, owner kernel.OwnerID, before time.Time, id kernel.BranchID, limit int) ([]SessionEntry, error) {
	return u.page(sn, SessionPage{Owner: owner, Before: before, AfterID: id, Limit: limit})
}

// NonDelegatedHistory pages visible branches excluding sub-agent delegated
// branches before applying Limit.
func (u GetSessions) NonDelegatedHistory(sn store.Snapshot, owner kernel.OwnerID, before time.Time, id kernel.BranchID, limit int) ([]SessionEntry, error) {
	return u.page(sn, SessionPage{Owner: owner, Before: before, AfterID: id, Limit: limit, ExcludeDelegated: true})
}

// RecentNonDelegated returns up to limit visible non-delegated branches of
// owner with last activity at or after since (when non-zero), ordered
// most-recent first.
func (u GetSessions) RecentNonDelegated(sn store.Snapshot, owner kernel.OwnerID, since time.Time, limit int) ([]SessionEntry, error) {
	return u.page(sn, SessionPage{Owner: owner, Since: since, Limit: limit, ExcludeDelegated: true})
}

// RecentVisibleBranchIDs returns up to limit visible non-delegated branch IDs
// of owner with last activity at or after from (when non-zero), ordered
// most-recent first, in a single narrow query projecting only branch IDs.
func (u GetSessions) RecentVisibleBranchIDs(sn store.Snapshot, owner kernel.OwnerID, from time.Time, limit int) ([]kernel.BranchID, error) {
	rows, err := u.page(sn, SessionPage{Owner: owner, Since: from, Limit: limit, ExcludeDelegated: true, IDsOnly: true})
	if err != nil {
		return nil, err
	}
	out := make([]kernel.BranchID, len(rows))
	for i, e := range rows {
		out[i] = e.Branch
	}
	return out, nil
}

// Recent returns all pinned branches and a page of unpinned ones. Only the latter consume the limit.
func (u GetSessions) Recent(sn store.Snapshot, owner kernel.OwnerID, live []kernel.BranchID, limit int) (pinned, rows []SessionEntry, err error) {
	pinned, err = u.page(sn, SessionPage{Owner: owner, Pins: true})
	if err != nil {
		return nil, nil, err
	}
	page := SessionPage{Owner: owner, Recent: true, Live: live, Limit: limit}
	if len(live) > 0 {
		page.OnlyLive = true
		rows, err = u.page(sn, page)
		if err != nil {
			return nil, nil, err
		}
		page.Limit -= len(rows)
		page.OnlyLive = false
	}
	if page.Limit > 0 {
		more, err := u.page(sn, page)
		if err != nil {
			return nil, nil, err
		}
		rows = append(rows, more...)
	}
	return pinned, rows, nil
}

// BranchAccess checks whether a branch exists and belongs to an owner on its
// own read snapshot, so HTTP entries do not hold store.DB directly.
type BranchAccess struct {
	db       store.DB
	sessions GetSessions
	existing func(store.Snapshot, kernel.OwnerID, []kernel.BranchID) (map[kernel.BranchID]bool, error)
}

// NewBranchAccess builds a BranchAccess backed by db and sessions.
func NewBranchAccess(db store.DB, sessions GetSessions) *BranchAccess {
	return &BranchAccess{db: db, sessions: sessions}
}

// WithExisting attaches a dedicated batched branch-existence query so
// FilterExisting skips JSON projection, timestamp parsing, and sorting.
func (a *BranchAccess) WithExisting(fn func(store.Snapshot, kernel.OwnerID, []kernel.BranchID) (map[kernel.BranchID]bool, error)) *BranchAccess {
	if a == nil {
		return nil
	}
	cp := *a
	cp.existing = fn
	return &cp
}

// Exists reports whether branch b exists and belongs to owner.
func (a *BranchAccess) Exists(ctx context.Context, owner kernel.OwnerID, b kernel.BranchID) (bool, error) {
	var found bool
	err := a.db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
		found = false
		e, err := a.sessions.Branch(sn, owner, b)
		found = e != nil
		return err
	})
	return found, err
}

// FilterExisting returns the subset of ids that exist and belong to owner in a
// single read snapshot.
func (a *BranchAccess) FilterExisting(ctx context.Context, owner kernel.OwnerID, ids []kernel.BranchID) (map[kernel.BranchID]bool, error) {
	out := make(map[kernel.BranchID]bool)
	if a == nil || len(ids) == 0 {
		return out, nil
	}
	err := a.db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
		if a.existing != nil {
			res, err := a.existing(sn, owner, ids)
			if err != nil {
				return err
			}
			out = res
			return nil
		}
		seen := make(map[kernel.BranchID]struct{}, len(ids))
		found := make(map[kernel.BranchID]bool, len(ids))
		for _, id := range ids {
			if id == "" {
				continue
			}
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			e, err := a.sessions.Branch(sn, owner, id)
			if err != nil {
				return err
			}
			if e != nil {
				found[id] = true
			}
		}
		out = found
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// TreeExists reports whether tree t has at least one visible session entry
// owned by owner.
func (a *BranchAccess) TreeExists(ctx context.Context, owner kernel.OwnerID, t kernel.TreeID) (bool, error) {
	var found bool
	err := a.db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
		found = false
		rows, err := a.sessions.page(sn, SessionPage{Owner: owner, Tree: t, Limit: 1})
		found = len(rows) > 0
		return err
	})
	return found, err
}

// BranchTitle returns the visible session title for branch b owned by owner, or
// "" when the branch has no visible session entry or no title yet.
func (a *BranchAccess) BranchTitle(ctx context.Context, owner kernel.OwnerID, b kernel.BranchID) (string, error) {
	if a == nil || b == "" {
		return "", nil
	}
	var title string
	err := a.db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
		title = ""
		e, err := a.sessions.Branch(sn, owner, b)
		if err != nil || e == nil {
			return err
		}
		title = e.Title
		return nil
	})
	return title, err
}
