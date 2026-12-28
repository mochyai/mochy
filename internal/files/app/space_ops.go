package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// MoveOptions configures CAS guards and overwrite behavior for MoveEntryWithOptions.
type MoveOptions struct {
	Expected       domain.EntryToken
	ExpectedFileID domain.FileID
	Overwrite      bool
	ExpectedDst    domain.EntryToken
}

// StatByFileID looks up an owner's cloud-space entry by its stable logical FileID.
func (s *Space) StatByFileID(ctx context.Context, owner kernel.OwnerID, id domain.FileID) (domain.EntryView, error) {
	if !domain.IsFileID(string(id)) {
		return domain.EntryView{}, domain.ErrNotFound
	}
	a := userOf(owner)
	var out domain.EntryView
	err := s.tx.read(ctx, func(st Store) error {
		out = domain.EntryView{}
		got, err := st.EntryByFileID(owner, id)
		if err != nil {
			return err
		}
		if err := got.Readable(a, s.cfg.grants); err != nil {
			return err
		}
		out = got.View()
		return nil
	})
	if err != nil {
		return domain.EntryView{}, err
	}
	return out, nil
}

// MoveEntry moves or renames a single space file in O(1) metadata under the
// owner namespace lock, preserving file_id and incrementing version. When
// expected is non-empty, the move fails with domain.ErrVersionConflict on CAS
// mismatch. When check is non-nil, it runs before LockOwnerNamespace.
func (s *Space) MoveEntry(ctx context.Context, owner kernel.OwnerID, src, dst domain.Path, expected domain.EntryToken,
	check func(context.Context, store.Tx) error) (domain.EntryView, error) {
	return s.MoveEntryWithOptions(ctx, owner, src, dst, MoveOptions{Expected: expected}, check)
}

// MoveEntryWithOptions atomically moves or renames a single space file in one
// transaction under LockOwnerNamespace. When opts.ExpectedFileID is set, the
// source path is resolved from FileID inside the locked transaction and the
// SQL UPDATE predicate includes file_id. When opts.Overwrite is true, an
// existing destination is reference-checked (force=false) and replaced inside
// the same transaction so any source CAS or move failure leaves the destination
// untouched.
func (s *Space) MoveEntryWithOptions(ctx context.Context, owner kernel.OwnerID, src, dst domain.Path, opts MoveOptions,
	check func(context.Context, store.Tx) error) (domain.EntryView, error) {
	a := userOf(owner)
	if dst.IsRoot() {
		return domain.EntryView{}, domain.ErrInvalidPath
	}
	if err := s.cfg.grants.CanWrite(a, owner, dst); err != nil {
		return domain.EntryView{}, err
	}
	if opts.ExpectedFileID == "" {
		if src.IsRoot() {
			return domain.EntryView{}, domain.ErrInvalidPath
		}
		if err := s.cfg.grants.CanWrite(a, owner, src); err != nil {
			return domain.EntryView{}, err
		}
		if src == dst {
			return s.Stat(ctx, owner, src)
		}
	} else if !domain.IsFileID(string(opts.ExpectedFileID)) {
		return domain.EntryView{}, domain.ErrNotFound
	}
	now := s.clock.Now()
	var (
		out      domain.EntryView
		gates    []NamespaceGate
		preEpoch *int64
		preBusy  bool
	)
	if opts.ExpectedFileID != "" && len(s.cfg.gates) > 0 {
		prePath, ep0, busy0, rerr := s.cfg.preReadFileIDAndGates(ctx, s.tx, owner, opts.ExpectedFileID)
		if rerr != nil {
			return domain.EntryView{}, rerr
		}
		preEpoch, preBusy = &ep0, busy0
		gates = s.cfg.matchingGates(prePath, dst)
	} else {
		gates = s.cfg.matchingGates(src, dst)
	}
	runMove := func(lockGates []NamespaceGate, bound *int64) error {
		if len(lockGates) > 0 && preBusy && opts.ExpectedFileID != "" {
			return fmt.Errorf("%w: reset in progress", domain.ErrVersionConflict)
		}
		return s.tx.t.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			if check != nil {
				if err := check(ctx, tx); err != nil {
					return err
				}
			}
			var gateEpochs map[domain.Path]int64
			if len(lockGates) > 0 {
				var gerr error
				gateEpochs, gerr = s.cfg.checkAndLockGates(ctx, tx, owner, bound != nil, bound, lockGates)
				if gerr != nil {
					return gerr
				}
			}
			st := s.tx.b.Bind(ctx, tx)
			if err := st.LockOwnerNamespace(owner); err != nil {
				return err
			}
			var cur domain.SpaceEntry
			var err error
			if opts.ExpectedFileID != "" {
				cur, err = st.EntryByFileID(owner, opts.ExpectedFileID)
			} else {
				cur, err = st.Entry(owner, src)
			}
			if err != nil {
				return err
			}
			srcPath := cur.View().Path
			if len(lockGates) == 0 && len(s.cfg.matchingGates(srcPath, dst)) > 0 {
				return errGateRetry
			}
			if err := s.cfg.grants.CanWrite(a, owner, srcPath); err != nil {
				return err
			}
			if opts.Expected != "" && !domain.TokenMatches(opts.Expected, &cur) {
				return fmt.Errorf("%w: entry %s is at %q, expected %q", domain.ErrVersionConflict, srcPath, cur.Token(), opts.Expected)
			}
			if srcPath == dst {
				view := cur.View()
				tx.OnCommit(func() {
					out = view
				})
				return nil
			}
			var replacedObj domain.ObjectID
			if curDst, derr := st.Entry(owner, dst); derr == nil {
				if !opts.Overwrite {
					return fmt.Errorf("%w: entry %s exists", domain.ErrVersionConflict, dst)
				}
				if opts.ExpectedDst != "" && !domain.TokenMatches(opts.ExpectedDst, &curDst) {
					return fmt.Errorf("%w: destination %s is at %q, expected %q", domain.ErrVersionConflict, dst, curDst.Token(), opts.ExpectedDst)
				}
				dv := curDst.View()
				imp, _, err := computeDeleteImpactInTx(st, owner, dst, false, []domain.EntryView{dv}, firstGateEpoch(lockGates, gateEpochs))
				if err != nil {
					return err
				}
				if imp.TotalRefs > 0 {
					return &domain.DeleteConflictError{Impact: imp}
				}
				if err := st.Apply(Changes{Entries: []EntryWrite{{
					Owner:          owner,
					Path:           dst,
					Expected:       curDst.Token(),
					ExpectedFileID: dv.FileID,
					Delete:         true,
				}}}); err != nil {
					return err
				}
				if dv.FileID != "" {
					if err := st.RevokeReferencesByFiles(owner, []domain.FileID{dv.FileID}, now); err != nil {
						return err
					}
					tx.OnCommit(func() { s.cfg.invalidateOwnerURLs(owner) })
				}
				replacedObj = dv.ObjectID
			} else if !errors.Is(derr, domain.ErrNotFound) {
				return derr
			}
			newVer := cur.Version() + 1
			if newVer <= 1 {
				newVer = 2
			}
			if err := st.MoveEntryRow(owner, srcPath, dst, cur.Token(), opts.ExpectedFileID, newVer, now); err != nil {
				return err
			}
			cnt, err := st.CountEntriesByObject(owner, cur.Object())
			if err != nil {
				return err
			}
			if cnt == 1 {
				if err := st.UpdateObjectTarget(owner, cur.Object(), dst); err != nil {
					return err
				}
			}
			if replacedObj != "" {
				if err := s.cfg.releaseCandidates(tx, st, owner, []domain.ObjectID{replacedObj}, now); err != nil {
					return err
				}
			}
			moved, err := st.Entry(owner, dst)
			if err != nil {
				return err
			}
			if err := s.cfg.afterMutateGates(ctx, tx, owner, s.cfg.matchingGates(srcPath, dst)); err != nil {
				return err
			}
			view := moved.View()
			tx.OnCommit(func() {
				out = view
			})
			return nil
		})
	}
	return out, s.cfg.runWithGateRetry(gates, preEpoch, runMove)
}

// MoveTree moves a directory and all its descendant entries, empty folders,
// and session folder bindings in O(N) metadata under the owner namespace lock.
func (s *Space) MoveTree(ctx context.Context, owner kernel.OwnerID, srcDir, dstDir domain.Path,
	check func(context.Context, store.Tx) error) (int, error) {
	a := userOf(owner)
	if srcDir.IsRoot() || dstDir.IsRoot() {
		return 0, domain.ErrInvalidPath
	}
	if dstDir.Within(srcDir) {
		return 0, fmt.Errorf("%w: cannot move directory into itself", domain.ErrInvalidPath)
	}
	if err := s.cfg.grants.CanWrite(a, owner, srcDir); err != nil {
		return 0, err
	}
	if err := s.cfg.grants.CanWrite(a, owner, dstDir); err != nil {
		return 0, err
	}
	if srcDir == dstDir {
		return 0, nil
	}
	now := s.clock.Now()
	gates := s.cfg.matchingGates(srcDir, dstDir)
	var movedCount int
	err := s.tx.t.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		count := 0
		if check != nil {
			if err := check(ctx, tx); err != nil {
				return err
			}
		}
		if len(gates) > 0 {
			if _, err := s.cfg.checkAndLockGates(ctx, tx, owner, false, nil, gates); err != nil {
				return err
			}
		}
		st := s.tx.b.Bind(ctx, tx)
		if err := st.LockOwnerNamespace(owner); err != nil {
			return err
		}
		entries, err := st.EntriesBelow(owner, srcDir)
		if err != nil {
			return err
		}
		folders, err := st.Folders(owner, srcDir)
		if err != nil {
			return err
		}
		// Check whether srcDir itself exists as an empty folder or has descendants.
		hasFolder := len(folders) > 0
		if !hasFolder {
			parentFolders, err := st.Folders(owner, domain.Path{})
			if err != nil {
				return err
			}
			for _, f := range parentFolders {
				if f == srcDir {
					hasFolder = true
					break
				}
			}
		}
		if len(entries) == 0 && !hasFolder {
			return domain.ErrNotFound
		}
		// Reject if any destination entry already exists.
		dstExisting, err := st.EntriesBelow(owner, dstDir)
		if err != nil {
			return err
		}
		if len(dstExisting) > 0 {
			return fmt.Errorf("%w: destination %s is not empty", domain.ErrVersionConflict, dstDir)
		}
		if _, err := st.Entry(owner, dstDir); err == nil {
			return fmt.Errorf("%w: destination %s is an existing file", domain.ErrVersionConflict, dstDir)
		} else if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		prefix := srcDir.String()
		for _, e := range entries {
			if err := s.cfg.grants.CanWrite(a, owner, e.Path); err != nil {
				return err
			}
			newPathStr := dstDir.String() + strings.TrimPrefix(e.Path.String(), prefix)
			dstPath, err := domain.ParsePath(newPathStr)
			if err != nil {
				return err
			}
			if err := s.cfg.grants.CanWrite(a, owner, dstPath); err != nil {
				return err
			}
			newVer := e.Version + 1
			if newVer <= 1 {
				newVer = 2
			}
			if err := st.MoveEntryRow(owner, e.Path, dstPath, e.Token, e.FileID, newVer, now); err != nil {
				return err
			}
			cnt, err := st.CountEntriesByObject(owner, e.ObjectID)
			if err != nil {
				return err
			}
			if cnt == 1 {
				if err := st.UpdateObjectTarget(owner, e.ObjectID, dstPath); err != nil {
					return err
				}
			}
			count++
		}
		if err := st.MoveFolders(owner, srcDir, dstDir); err != nil {
			return err
		}
		if err := st.PutFolder(owner, dstDir); err != nil {
			return err
		}
		movedSessions, err := st.MoveSessionFolders(owner, srcDir, dstDir)
		if err != nil {
			return err
		}
		if movedSessions > 0 && len(s.cfg.matchingGates(dstDir)) > 0 {
			return fmt.Errorf("%w: cannot move bound session upload folder into protected prefix %s", domain.ErrInvalidPath, dstDir)
		}
		if err := s.cfg.afterMutateGates(ctx, tx, owner, gates); err != nil {
			return err
		}
		tx.OnCommit(func() {
			movedCount = count
		})
		return nil
	})
	return movedCount, err
}

// CopyEntry creates an independent copy of src at dst in O(1) metadata,
// minting a new FileID while sharing the immutable ObjectID (zero blob copy).
func (s *Space) CopyEntry(ctx context.Context, owner kernel.OwnerID, src, dst domain.Path,
	check func(context.Context, store.Tx) error) (domain.EntryView, error) {
	a := userOf(owner)
	if src.IsRoot() || dst.IsRoot() {
		return domain.EntryView{}, domain.ErrInvalidPath
	}
	if err := s.cfg.grants.CanRead(a, owner, src); err != nil {
		return domain.EntryView{}, err
	}
	if err := s.cfg.grants.CanWrite(a, owner, dst); err != nil {
		return domain.EntryView{}, err
	}
	now := s.clock.Now()
	lockGates := s.cfg.matchingGates(src, dst)
	mutGates := s.cfg.matchingGates(dst)
	var out domain.EntryView
	err := s.tx.t.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		if check != nil {
			if err := check(ctx, tx); err != nil {
				return err
			}
		}
		if len(lockGates) > 0 {
			if _, err := s.cfg.checkAndLockGates(ctx, tx, owner, false, nil, lockGates); err != nil {
				return err
			}
		}
		st := s.tx.b.Bind(ctx, tx)
		if err := st.LockOwnerNamespace(owner); err != nil {
			return err
		}
		curSrc, err := st.Entry(owner, src)
		if err != nil {
			return err
		}
		sv := curSrc.View()
		var expected domain.EntryToken
		var candidates []domain.ObjectID
		var nextVer int64 = 1
		fid := domain.NewFileID()
		createdAt := now
		if curDst, derr := st.Entry(owner, dst); derr == nil {
			expected = curDst.Token()
			if curDst.FileID() != "" {
				fid = curDst.FileID()
			}
			nextVer = curDst.Version() + 1
			if !curDst.CreatedAt().IsZero() {
				createdAt = curDst.CreatedAt()
			}
			if curDst.Object() != sv.ObjectID {
				candidates = []domain.ObjectID{curDst.Object()}
			}
		} else if !errors.Is(derr, domain.ErrNotFound) {
			return derr
		}
		ev := domain.EntryView{
			Owner:     owner,
			Path:      dst,
			FileID:    fid,
			ObjectID:  sv.ObjectID,
			Version:   nextVer,
			Token:     domain.FormatEntryToken(sv.ObjectID, nextVer),
			Size:      sv.Size,
			Hash:      sv.Hash,
			MD5:       sv.MD5,
			MediaType: sv.MediaType,
			CreatedAt: createdAt,
			Modified:  now,
		}
		if err := st.Apply(Changes{Entries: []EntryWrite{{Owner: owner, Path: dst, Entry: ev, Expected: expected}}}); err != nil {
			return err
		}
		if err := s.cfg.releaseCandidates(tx, st, owner, candidates, now); err != nil {
			return err
		}
		if err := s.cfg.afterMutateGates(ctx, tx, owner, mutGates); err != nil {
			return err
		}
		tx.OnCommit(func() {
			out = ev
		})
		return nil
	})
	return out, err
}

// CopyAttachment saves an authorized live attachment key into space:/dst.
// If the attachment already stores bytes at ObjectKey(owner, id), it binds a
// new independent FileID in O(1) metadata sharing ObjectID; pre-0005 legacy
// attachments stored under legacy keys copy bytes once into a new UseEntry.
func (s *Space) CopyAttachment(ctx context.Context, owner kernel.OwnerID, key string, dst domain.Path,
	check func(context.Context, store.Tx) error) (domain.EntryView, error) {
	a := userOf(owner)
	if dst.IsRoot() {
		return domain.EntryView{}, domain.ErrInvalidPath
	}
	if err := s.cfg.grants.CanWrite(a, owner, dst); err != nil {
		return domain.EntryView{}, err
	}
	if !domain.OwnsKey(owner, key) {
		return domain.EntryView{}, domain.ErrForbiddenKey
	}
	var (
		obj      domain.Object
		found    bool
		snapEp   int64
		snapBusy bool
	)
	gates := s.cfg.matchingGates(dst)
	err := s.tx.readSnapshot(ctx, func(rCtx context.Context, sn store.Snapshot, st Store) error {
		obj, found = domain.Object{}, false
		if len(gates) > 0 {
			ep, b, gerr := snapshotGateEpoch(rCtx, sn, owner, gates)
			if gerr != nil {
				return gerr
			}
			snapEp, snapBusy = ep, b
		}
		o, ok, err := lookupObjectByKey(st, owner, key)
		if err != nil {
			return err
		}
		obj, found = o, ok
		return nil
	})
	if err != nil {
		return domain.EntryView{}, err
	}
	if len(gates) > 0 {
		if snapBusy {
			return domain.EntryView{}, fmt.Errorf("%w: reset in progress", domain.ErrVersionConflict)
		}
		fence, _ := gateFenceFromContext(ctx)
		if fence.BoundEpoch == nil && fence.SweepEpoch == nil {
			fence.BoundEpoch = &snapEp
			ctx = WithGateFence(ctx, fence)
		}
	}
	if found && !obj.Live() {
		return domain.EntryView{}, domain.ErrObjectDeleted
	}
	if found && obj.Key() == domain.ObjectKey(owner, obj.ID()) {
		return s.bindSharedObject(ctx, owner, obj, dst, check)
	}
	// Pre-0005 legacy attachment: copy bytes once into a new ObjectKey-backed entry.
	rc, info, err := openInfo(ctx, s.blobs, key, 0, blob.Whole.Length, s.cfg.policy.ReadDeadline)
	if err != nil {
		return domain.EntryView{}, err
	}
	defer rc.Close()
	limit := s.cfg.limits.MaxSize(domain.UseEntry)
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return domain.EntryView{}, err
	}
	if int64(len(data)) > limit {
		return domain.EntryView{}, fmt.Errorf("%w: %d > %d", domain.ErrTooLarge, len(data), limit)
	}
	mt := info.ContentType
	if found && obj.Declared().MediaType != "" {
		mt = obj.Declared().MediaType
	}
	if mt == "" {
		mt = "application/octet-stream"
	}
	return s.Put(ctx, owner, dst, data, mt, check)
}

func (s *Space) bindSharedObject(ctx context.Context, owner kernel.OwnerID, obj domain.Object, dst domain.Path,
	check func(context.Context, store.Tx) error) (domain.EntryView, error) {
	now := s.clock.Now()
	d := obj.Declared()
	gates := s.cfg.matchingGates(dst)
	var out domain.EntryView
	err := s.tx.t.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		if check != nil {
			if err := check(ctx, tx); err != nil {
				return err
			}
		}
		if len(gates) > 0 {
			if _, err := s.cfg.checkAndLockGates(ctx, tx, owner, true, nil, gates); err != nil {
				return err
			}
		}
		st := s.tx.b.Bind(ctx, tx)
		if err := st.LockOwnerNamespace(owner); err != nil {
			return err
		}
		curObj, _, err := st.Object(owner, obj.ID())
		if err != nil {
			return err
		}
		if !curObj.Live() {
			return domain.ErrObjectDeleted
		}
		var expected domain.EntryToken
		var candidates []domain.ObjectID
		var nextVer int64 = 1
		fid := domain.NewFileID()
		createdAt := now
		if curDst, derr := st.Entry(owner, dst); derr == nil {
			expected = curDst.Token()
			if curDst.FileID() != "" {
				fid = curDst.FileID()
			}
			nextVer = curDst.Version() + 1
			if !curDst.CreatedAt().IsZero() {
				createdAt = curDst.CreatedAt()
			}
			if curDst.Object() != obj.ID() {
				candidates = []domain.ObjectID{curDst.Object()}
			}
		} else if !errors.Is(derr, domain.ErrNotFound) {
			return derr
		}
		ev := domain.EntryView{
			Owner:     owner,
			Path:      dst,
			FileID:    fid,
			ObjectID:  obj.ID(),
			Version:   nextVer,
			Token:     domain.FormatEntryToken(obj.ID(), nextVer),
			Size:      d.Size,
			Hash:      d.Hash,
			MD5:       d.MD5,
			MediaType: d.MediaType,
			CreatedAt: createdAt,
			Modified:  now,
		}
		if err := st.Apply(Changes{Entries: []EntryWrite{{Owner: owner, Path: dst, Entry: ev, Expected: expected}}}); err != nil {
			return err
		}
		if err := s.cfg.releaseCandidates(tx, st, owner, candidates, now); err != nil {
			return err
		}
		if err := s.cfg.afterMutateGates(ctx, tx, owner, gates); err != nil {
			return err
		}
		tx.OnCommit(func() {
			out = ev
		})
		return nil
	})
	return out, err
}

// DeleteImpact computes the blast radius and impact_token for deleting a file
// or folder under the owner namespace lock.
func (s *Space) DeleteImpact(ctx context.Context, owner kernel.OwnerID, p domain.Path, isDir bool) (domain.DeleteImpact, error) {
	a := userOf(owner)
	if p.IsRoot() {
		return domain.DeleteImpact{}, domain.ErrInvalidPath
	}
	if err := s.cfg.grants.CanRead(a, owner, p); err != nil {
		return domain.DeleteImpact{}, err
	}
	gates := s.cfg.matchingGates(p)
	var impact domain.DeleteImpact
	err := s.tx.t.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		var epochs map[domain.Path]int64
		if len(gates) > 0 {
			var gerr error
			epochs, gerr = s.cfg.checkAndLockGates(ctx, tx, owner, false, nil, gates)
			if gerr != nil {
				return gerr
			}
		}
		st := s.tx.b.Bind(ctx, tx)
		if err := st.LockOwnerNamespace(owner); err != nil {
			return err
		}
		entries, err := loadDeleteTargetEntries(st, owner, p, isDir)
		if err != nil {
			return err
		}
		imp, _, err := computeDeleteImpactInTx(st, owner, p, isDir, entries, firstGateEpoch(gates, epochs))
		if err != nil {
			return err
		}
		tx.OnCommit(func() {
			impact = imp
		})
		return nil
	})
	return impact, err
}

// DeleteImpactByFileID resolves id under LockOwnerNamespace and computes the
// delete blast radius and impact_token in the same transaction.
func (s *Space) DeleteImpactByFileID(ctx context.Context, owner kernel.OwnerID, id domain.FileID) (domain.DeleteImpact, error) {
	if !domain.IsFileID(string(id)) {
		return domain.DeleteImpact{}, domain.ErrNotFound
	}
	a := userOf(owner)
	var (
		impact   domain.DeleteImpact
		gates    []NamespaceGate
		preEpoch *int64
		preBusy  bool
	)
	if len(s.cfg.gates) > 0 {
		prePath, ep0, busy0, rerr := s.cfg.preReadFileIDAndGates(ctx, s.tx, owner, id)
		if rerr != nil {
			return domain.DeleteImpact{}, rerr
		}
		preEpoch, preBusy = &ep0, busy0
		gates = s.cfg.matchingGates(prePath)
	}
	runImpact := func(lockGates []NamespaceGate, bound *int64) error {
		if len(lockGates) > 0 && preBusy {
			return fmt.Errorf("%w: reset in progress", domain.ErrVersionConflict)
		}
		return s.tx.t.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			var epochs map[domain.Path]int64
			if len(lockGates) > 0 {
				var gerr error
				epochs, gerr = s.cfg.checkAndLockGates(ctx, tx, owner, bound != nil, bound, lockGates)
				if gerr != nil {
					return gerr
				}
			}
			st := s.tx.b.Bind(ctx, tx)
			if err := st.LockOwnerNamespace(owner); err != nil {
				return err
			}
			cur, err := st.EntryByFileID(owner, id)
			if err != nil {
				return err
			}
			v := cur.View()
			if len(lockGates) == 0 && len(s.cfg.matchingGates(v.Path)) > 0 {
				return errGateRetry
			}
			if err := s.cfg.grants.CanRead(a, owner, v.Path); err != nil {
				return err
			}
			imp, _, err := computeDeleteImpactInTx(st, owner, v.Path, false, []domain.EntryView{v}, firstGateEpoch(lockGates, epochs))
			if err != nil {
				return err
			}
			tx.OnCommit(func() {
				impact = imp
			})
			return nil
		})
	}
	return impact, s.cfg.runWithGateRetry(gates, preEpoch, runImpact)
}

// DeleteEntryWithImpact deletes a single space entry in one transaction under
// the owner namespace lock. Returns *domain.DeleteConflictError if active
// references exist and !force, or if force is set with a stale impactToken.
func (s *Space) DeleteEntryWithImpact(ctx context.Context, owner kernel.OwnerID, p domain.Path, expected domain.EntryToken,
	force bool, impactToken string, check func(context.Context, store.Tx) error) error {
	return s.deleteEntryWithImpact(ctx, owner, p, "", expected, force, impactToken, check)
}

// DeleteEntryByFileIDWithImpact resolves id under LockOwnerNamespace and deletes
// only the entry matching file_id in the SQL CAS predicate, so a moved or
// replaced path can never delete a different file occupying the old path.
func (s *Space) DeleteEntryByFileIDWithImpact(ctx context.Context, owner kernel.OwnerID, id domain.FileID, expected domain.EntryToken,
	force bool, impactToken string, check func(context.Context, store.Tx) error) error {
	if !domain.IsFileID(string(id)) {
		return domain.ErrNotFound
	}
	return s.deleteEntryWithImpact(ctx, owner, domain.Path{}, id, expected, force, impactToken, check)
}

func (s *Space) deleteEntryWithImpact(ctx context.Context, owner kernel.OwnerID, p domain.Path, expectedFileID domain.FileID,
	expected domain.EntryToken, force bool, impactToken string, check func(context.Context, store.Tx) error) error {
	a := userOf(owner)
	if expectedFileID == "" {
		if p.IsRoot() {
			return domain.ErrInvalidPath
		}
		if err := s.cfg.grants.CanWrite(a, owner, p); err != nil {
			return err
		}
	}
	now := s.clock.Now()
	fence, _ := gateFenceFromContext(ctx)
	var (
		gates    []NamespaceGate
		preEpoch *int64
		preBusy  bool
	)
	if fence.SweepEpoch != nil && len(s.cfg.gates) > 0 {
		gates = s.cfg.gates
		preEpoch = fence.SweepEpoch
	} else if expectedFileID != "" && len(s.cfg.gates) > 0 {
		prePath, ep0, busy0, rerr := s.cfg.preReadFileIDAndGates(ctx, s.tx, owner, expectedFileID)
		if rerr != nil {
			return rerr
		}
		preEpoch, preBusy = &ep0, busy0
		gates = s.cfg.matchingGates(prePath)
	} else {
		gates = s.cfg.matchingGates(p)
	}
	runDelete := func(lockGates []NamespaceGate, bound *int64) error {
		innerToken := impactToken
		effectiveBound := bound
		if len(lockGates) > 0 && fence.SweepEpoch == nil {
			parsedEp, unwrapped, perr := checkImpactTokenEpoch(lockGates, force, impactToken)
			if perr != nil {
				return perr
			}
			innerToken = unwrapped
			if parsedEp != nil {
				effectiveBound = parsedEp
			} else if preBusy && expectedFileID != "" {
				return fmt.Errorf("%w: reset in progress", domain.ErrVersionConflict)
			}
		}
		return s.tx.t.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			if check != nil {
				if err := check(ctx, tx); err != nil {
					return err
				}
			}
			var gateEpochs map[domain.Path]int64
			if len(lockGates) > 0 {
				requireBound := fence.SweepEpoch == nil && (impactToken != "" || effectiveBound != nil)
				var gerr error
				gateEpochs, gerr = s.cfg.checkAndLockGates(ctx, tx, owner, requireBound, effectiveBound, lockGates)
				if gerr != nil {
					return gerr
				}
			}
			st := s.tx.b.Bind(ctx, tx)
			if err := st.LockOwnerNamespace(owner); err != nil {
				return err
			}
			var cur domain.SpaceEntry
			var err error
			if expectedFileID != "" {
				cur, err = st.EntryByFileID(owner, expectedFileID)
			} else {
				cur, err = st.Entry(owner, p)
			}
			if err != nil {
				return err
			}
			v := cur.View()
			if len(lockGates) == 0 && len(s.cfg.matchingGates(v.Path)) > 0 {
				return errGateRetry
			}
			if err := s.cfg.grants.CanWrite(a, owner, v.Path); err != nil {
				return err
			}
			if expected != "" && !domain.TokenMatches(expected, &cur) {
				return fmt.Errorf("%w: entry %s is at %q, expected %q", domain.ErrVersionConflict, v.Path, cur.Token(), expected)
			}
			imp, rawToken, err := computeDeleteImpactInTx(st, owner, v.Path, false, []domain.EntryView{v}, firstGateEpoch(lockGates, gateEpochs))
			if err != nil {
				return err
			}
			if imp.TotalRefs > 0 && !force {
				return &domain.DeleteConflictError{Impact: imp}
			}
			if force && impactToken != "" && innerToken != rawToken {
				return &domain.DeleteConflictError{Impact: imp, Drifted: true}
			}
			if force && imp.TotalRefs > 0 && impactToken == "" {
				return &domain.DeleteConflictError{Impact: imp, Drifted: true}
			}
			if err := st.Apply(Changes{Entries: []EntryWrite{{
				Owner:          owner,
				Path:           v.Path,
				Expected:       cur.Token(),
				ExpectedFileID: expectedFileID,
				Delete:         true,
			}}}); err != nil {
				return err
			}
			if v.FileID != "" {
				if err := st.RevokeReferencesByFiles(owner, []domain.FileID{v.FileID}, now); err != nil {
					return err
				}
				tx.OnCommit(func() { s.cfg.invalidateOwnerURLs(owner) })
			}
			if err := s.cfg.releaseCandidates(tx, st, owner, []domain.ObjectID{v.ObjectID}, now); err != nil {
				return err
			}
			return s.cfg.afterMutateGates(ctx, tx, owner, s.cfg.matchingGates(v.Path))
		})
	}
	return s.cfg.runWithGateRetry(gates, preEpoch, runDelete)
}

// DeleteTreeWithImpact deletes every entry below dir and all folders under dir
// in one single metadata transaction under the owner namespace lock.
func (s *Space) DeleteTreeWithImpact(ctx context.Context, owner kernel.OwnerID, dir domain.Path,
	force bool, impactToken string, check func(context.Context, store.Tx) error) (int, error) {
	a := userOf(owner)
	if dir.IsRoot() {
		return 0, domain.ErrInvalidPath
	}
	if err := s.cfg.grants.CanWrite(a, owner, dir); err != nil {
		return 0, err
	}
	gates := s.cfg.matchingGates(dir)
	parsedEp, innerToken, perr := checkImpactTokenEpoch(gates, force, impactToken)
	if perr != nil {
		return 0, perr
	}
	now := s.clock.Now()
	var deletedCount int
	err := s.tx.t.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		count := 0
		if check != nil {
			if err := check(ctx, tx); err != nil {
				return err
			}
		}
		var gateEpochs map[domain.Path]int64
		if len(gates) > 0 {
			var gerr error
			gateEpochs, gerr = s.cfg.checkAndLockGates(ctx, tx, owner, parsedEp != nil, parsedEp, gates)
			if gerr != nil {
				return gerr
			}
		}
		st := s.tx.b.Bind(ctx, tx)
		if err := st.LockOwnerNamespace(owner); err != nil {
			return err
		}
		entries, err := st.EntriesBelow(owner, dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := s.cfg.grants.CanWrite(a, owner, e.Path); err != nil {
				return err
			}
		}
		imp, rawToken, err := computeDeleteImpactInTx(st, owner, dir, true, entries, firstGateEpoch(gates, gateEpochs))
		if err != nil {
			return err
		}
		if imp.TotalRefs > 0 && !force {
			return &domain.DeleteConflictError{Impact: imp}
		}
		if force && impactToken != "" && innerToken != rawToken {
			return &domain.DeleteConflictError{Impact: imp, Drifted: true}
		}
		if force && imp.TotalRefs > 0 && impactToken == "" {
			return &domain.DeleteConflictError{Impact: imp, Drifted: true}
		}
		if len(entries) > 0 {
			ew := make([]EntryWrite, 0, len(entries))
			fids := make([]domain.FileID, 0, len(entries))
			candidates := make([]domain.ObjectID, 0, len(entries))
			for _, e := range entries {
				ew = append(ew, EntryWrite{Owner: owner, Path: e.Path, Expected: e.Token, ExpectedFileID: e.FileID, Delete: true})
				if e.FileID != "" {
					fids = append(fids, e.FileID)
				}
				candidates = append(candidates, e.ObjectID)
			}
			if err := st.Apply(Changes{Entries: ew}); err != nil {
				return err
			}
			if err := st.RevokeReferencesByFiles(owner, fids, now); err != nil {
				return err
			}
			if len(fids) > 0 {
				tx.OnCommit(func() { s.cfg.invalidateOwnerURLs(owner) })
			}
			if err := s.cfg.releaseCandidates(tx, st, owner, candidates, now); err != nil {
				return err
			}
			count = len(entries)
		}
		if err := st.DropFolders(owner, dir); err != nil {
			return err
		}
		if err := st.DropSessionFolders(owner, dir); err != nil {
			return err
		}
		if err := s.cfg.afterMutateGates(ctx, tx, owner, gates); err != nil {
			return err
		}
		tx.OnCommit(func() {
			deletedCount = count
		})
		return nil
	})
	return deletedCount, err
}

func loadDeleteTargetEntries(st Store, owner kernel.OwnerID, p domain.Path, isDir bool) ([]domain.EntryView, error) {
	if !isDir {
		e, err := st.Entry(owner, p)
		if err != nil {
			return nil, err
		}
		return []domain.EntryView{e.View()}, nil
	}
	return st.EntriesBelow(owner, p)
}

func firstGateEpoch(gates []NamespaceGate, epochs map[domain.Path]int64) *int64 {
	if len(gates) == 0 {
		return nil
	}
	ep, ok := epochs[gates[0].Prefix()]
	if !ok {
		return nil
	}
	return &ep
}

func computeDeleteImpactInTx(st Store, owner kernel.OwnerID, target domain.Path, isDir bool, entries []domain.EntryView, gateEpoch *int64) (domain.DeleteImpact, string, error) {
	canonical := target.String()
	if isDir {
		canonical += "/"
	}
	fileIDs := make([]domain.FileID, 0, len(entries))
	objCountsInTarget := make(map[domain.ObjectID]int, len(entries))
	objIDs := make([]domain.ObjectID, 0, len(entries))
	impEntries := make([]domain.ImpactEntry, 0, len(entries))
	for _, e := range entries {
		if e.FileID != "" {
			fileIDs = append(fileIDs, e.FileID)
		}
		if objCountsInTarget[e.ObjectID] == 0 {
			objIDs = append(objIDs, e.ObjectID)
		}
		objCountsInTarget[e.ObjectID]++
		impEntries = append(impEntries, domain.ImpactEntry{
			FileID:   e.FileID,
			ObjectID: e.ObjectID,
			Version:  e.Version,
			Path:     e.Path.String(),
		})
	}
	refs, err := st.ListReferencesByFiles(owner, fileIDs)
	if err != nil {
		return domain.DeleteImpact{}, "", err
	}
	sessions := make(map[string]bool)
	impRefs := make([]domain.ImpactRef, 0, len(refs))
	for _, r := range refs {
		if r.RefScope != "" {
			sessions[r.RefScope] = true
		}
		impRefs = append(impRefs, domain.ImpactRef{FileID: r.FileID, RefID: r.RefID})
	}
	totalRefs := len(refs)
	sessionCount := len(sessions)
	// Never treat an actively running incomplete legacy backfill as 0 refs.
	if totalRefs == 0 {
		cursor, completed, berr := st.BackfillState(domain.BackfillNameConvRefs)
		if berr != nil {
			return domain.DeleteImpact{}, "", berr
		}
		if !completed && cursor != "" {
			totalRefs = 1
			sessionCount = 1
			impRefs = append(impRefs, domain.ImpactRef{RefID: "backfill_incomplete:" + cursor})
		}
	}
	allObjCounts, err := st.CountEntriesByObjects(owner, objIDs)
	if err != nil {
		return domain.DeleteImpact{}, "", err
	}
	siblings := 0
	for objID, total := range allObjCounts {
		if extra := total - objCountsInTarget[objID]; extra > 0 {
			siblings += extra
		}
	}
	rawToken := domain.ComputeImpactToken(canonical, impEntries, impRefs)
	token := rawToken
	if gateEpoch != nil {
		token = domain.WrapImpactTokenEpoch(*gateEpoch, rawToken)
	}
	return domain.DeleteImpact{
		AffectedFiles: len(entries),
		SessionCount:  sessionCount,
		TotalRefs:     totalRefs,
		SiblingCopies: siblings,
		ImpactToken:   token,
	}, rawToken, nil
}

// ListEntryReferences returns active conversation references for the space
// entry at p.
func (s *Space) ListEntryReferences(ctx context.Context, owner kernel.OwnerID, p domain.Path) ([]domain.FileReference, error) {
	a := userOf(owner)
	if err := s.cfg.grants.CanRead(a, owner, p); err != nil {
		return nil, err
	}
	var out []domain.FileReference
	err := s.tx.t.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		st := s.tx.b.Bind(ctx, tx)
		e, err := st.Entry(owner, p)
		if err != nil {
			return err
		}
		if e.FileID() == "" {
			return nil
		}
		refs, err := st.ListReferencesByFiles(owner, []domain.FileID{e.FileID()})
		if err != nil {
			return err
		}
		tx.OnCommit(func() {
			out = refs
		})
		return nil
	})
	return out, err
}

// Refs returns a RefService sharing Space's database, binder, clock, and config.
func (s *Space) Refs() *RefService {
	return NewRefService(s.tx.t, s.tx.b, s.clock, s.cfg)
}
