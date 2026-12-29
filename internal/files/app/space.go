package app

import (
	"context"
	"errors"
	"time"

	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/store"
)

// The cloud space as the user's pages and the agent's cloud tools use it,
// beside the entry use cases in entry.go and read.go.

// BrowseSpace is one directory of the space, or with a query the files
// below it whose name holds the query, ordered by domain.Browse.
type BrowseSpace struct {
	tx   txRepos
	cfg  Config
	list *ListSpace
}

func NewBrowseSpace(t store.Transactor, bind Binder, cfg Config) *BrowseSpace {
	return &BrowseSpace{tx: txRepos{t, bind}, cfg: cfg, list: NewListSpace(t, bind, cfg)}
}

func (u *BrowseSpace) Do(ctx context.Context, a domain.Actor, dir domain.Path, q string) (domain.Browsed, error) {
	if err := u.cfg.grants.CanRead(a, a.Owner, dir); err != nil {
		return domain.Browsed{}, err
	}
	if q != "" {
		var hits []domain.EntryView
		err := u.list.Walk(ctx, a, dir, func(e domain.EntryView) error {
			if e.Path != dir && domain.NameMatches(e.Path, q) {
				hits = append(hits, e)
			}
			return nil
		})
		return domain.Browse(nil, hits), err
	}
	var es []domain.EntryView
	var dirs []domain.Path
	err := u.tx.read(ctx, func(s Store) (err error) {
		es, dirs = nil, nil
		es, dirs, err = s.Level(a.Owner, dir)
		return err
	})
	if err != nil {
		return domain.Browsed{}, err
	}
	var b domain.Browsed
	for _, d := range dirs {
		if u.cfg.grants.CanRead(a, a.Owner, d) == nil {
			b.Dirs = append(b.Dirs, d)
		}
	}
	for _, e := range es {
		if u.cfg.grants.CanRead(a, a.Owner, e.Path) == nil {
			b.Entries = append(b.Entries, e)
		}
	}
	return domain.Browse(b.Dirs, b.Entries), nil
}

// Walk calls fn for every readable entry at p or below it, in path order,
// a page at a time; fn's error stops the walk and is returned.
func (u *ListSpace) Walk(ctx context.Context, a domain.Actor, p domain.Path, fn func(domain.EntryView) error) error {
	for cursor := ""; ; {
		l, err := u.Do(ctx, a, p, cursor, MaxListLimit)
		if err != nil {
			return err
		}
		for _, e := range l.Entries {
			if err := fn(e); err != nil {
				return err
			}
		}
		if cursor = l.Next; cursor == "" {
			return nil
		}
	}
}

// StatEntry reads an entry's view.
type StatEntry struct {
	tx  txRepos
	cfg Config
}

func NewStatEntry(t store.Transactor, bind Binder, cfg Config) *StatEntry {
	return &StatEntry{tx: txRepos{t, bind}, cfg: cfg}
}

func (u *StatEntry) Do(ctx context.Context, a domain.Actor, p domain.Path) (domain.EntryView, error) {
	e, err := readableEntry(ctx, u.tx, u.cfg, a, p)
	return e.View(), err
}

// MakeFolder records a folder the user made, which the space lists while
// it holds nothing.
type MakeFolder struct {
	tx  txRepos
	cfg Config
}

func NewMakeFolder(t store.Transactor, bind Binder, cfg Config) *MakeFolder {
	return &MakeFolder{tx: txRepos{t, bind}, cfg: cfg}
}

func (u *MakeFolder) Do(ctx context.Context, a domain.Actor, p domain.Path) error {
	if p.IsRoot() {
		return domain.ErrInvalidPath
	}
	if err := u.cfg.grants.CanWrite(a, a.Owner, p); err != nil {
		return err
	}
	gates := u.cfg.matchingGates(p)
	return u.tx.doTx(ctx, func(tx store.Tx, s Store) error {
		if len(gates) > 0 {
			if _, err := u.cfg.checkAndLockGates(ctx, tx, a.Owner, false, nil, gates); err != nil {
				return err
			}
		}
		if err := s.LockOwnerNamespace(a.Owner); err != nil {
			return err
		}
		if err := s.PutFolder(a.Owner, p); err != nil {
			return err
		}
		if err := s.MarkDefaultFoldersSeeded(a.Owner, domain.NewSpaceID(), time.Time{}); err != nil {
			return err
		}
		return u.cfg.afterMutateGates(ctx, tx, a.Owner, gates)
	})
}

// DeleteTree removes every entry below dir and the folders made there in a
// single metadata transaction under the owner namespace lock. An entry at dir
// itself is a file beside the folder and stays.
type DeleteTree struct {
	tx    txRepos
	clock Clock
	cfg   Config
}

func NewDeleteTree(t store.Transactor, bind Binder, c Clock, cfg Config) *DeleteTree {
	return &DeleteTree{tx: txRepos{t, bind}, clock: c, cfg: cfg}
}

func (u *DeleteTree) Do(ctx context.Context, a domain.Actor, dir domain.Path) error {
	if dir.IsRoot() {
		return domain.ErrInvalidPath
	}
	if err := u.cfg.grants.CanWrite(a, a.Owner, dir); err != nil {
		return err
	}
	now := u.clock.Now()
	gates := u.cfg.matchingGates(dir)
	return u.tx.doTx(ctx, func(tx store.Tx, s Store) error {
		if len(gates) > 0 {
			if _, err := u.cfg.checkAndLockGates(ctx, tx, a.Owner, false, nil, gates); err != nil {
				return err
			}
		}
		if err := s.LockOwnerNamespace(a.Owner); err != nil {
			return err
		}
		entries, err := s.EntriesBelow(a.Owner, dir)
		if err != nil {
			return err
		}
		if len(entries) > 0 {
			ew := make([]EntryWrite, 0, len(entries))
			fids := make([]domain.FileID, 0, len(entries))
			candidates := make([]domain.ObjectID, 0, len(entries))
			for _, v := range entries {
				if v.Path == dir {
					continue
				}
				if err := u.cfg.grants.CanWrite(a, a.Owner, v.Path); err != nil {
					return err
				}
				ew = append(ew, EntryWrite{Owner: a.Owner, Path: v.Path, Expected: v.Token, Delete: true})
				if v.FileID != "" {
					fids = append(fids, v.FileID)
				}
				candidates = append(candidates, v.ObjectID)
			}
			if len(ew) > 0 {
				if err := s.Apply(Changes{Entries: ew}); err != nil {
					return err
				}
				revokedObjIDs, err := s.RevokeReferencesByFiles(a.Owner, fids, now)
				if err != nil {
					return err
				}
				candidates = append(candidates, revokedObjIDs...)
				if len(fids) > 0 {
					owner := a.Owner
					tx.OnCommit(func() { u.cfg.invalidateOwnerURLs(owner) })
				}
				if err := u.cfg.releaseCandidates(tx, s, a.Owner, candidates, now); err != nil {
					return err
				}
			}
		}
		if err := s.DropFolders(a.Owner, dir); err != nil {
			return err
		}
		if err := s.DropSessionFolders(a.Owner, dir); err != nil {
			return err
		}
		return u.cfg.afterMutateGates(ctx, tx, a.Owner, gates)
	})
}

// overwriteTries bounds how often PutEntry rereads a path a concurrent
// writer moved.
const overwriteTries = 3

// PutEntry writes bytes to a path whatever it holds, as the old cloud
// space overwrote a key: it writes at the token it reads and, when a
// concurrent write moved the path, reads it again.
type PutEntry struct {
	write *WriteEntry
	stat  *StatEntry
}

func NewPutEntry(t store.Transactor, bind Binder, b Blobs, c Clock, cfg Config) *PutEntry {
	return &PutEntry{write: NewWriteEntry(t, bind, b, c, cfg), stat: NewStatEntry(t, bind, cfg)}
}

func (u *PutEntry) Do(ctx context.Context, r WriteRequest) (domain.EntryView, error) {
	if r.HasBoundEpoch {
		ep := r.BoundEpoch
		fence, _ := gateFenceFromContext(ctx)
		if fence.BoundEpoch == nil {
			fence.BoundEpoch = &ep
			ctx = WithGateFence(ctx, fence)
		}
	}
	var err error
	ctx, _, err = u.write.cfg.preBindGateFence(ctx, u.write.tx, r.Actor.Owner, r.Path)
	if err != nil {
		return domain.EntryView{}, err
	}
	for try := 1; ; try++ {
		cur, err := u.stat.Do(ctx, r.Actor, r.Path)
		switch {
		case errors.Is(err, domain.ErrNotFound):
			r.Expected = ""
		case err != nil:
			return domain.EntryView{}, err
		default:
			r.Expected = cur.Token
		}
		v, err := u.write.Do(ctx, r)
		if !errors.Is(err, domain.ErrVersionConflict) || try == overwriteTries {
			return v, err
		}
	}
}
