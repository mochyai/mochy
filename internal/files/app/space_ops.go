package app

import (
	"bytes"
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

// ResolveEntry verifies owner's read access to p and returns an authorized
// handle for streaming without repeating database lookups.
func (s *Space) ResolveEntry(ctx context.Context, owner kernel.OwnerID, p domain.Path) (ResolvedEntry, error) {
	e, err := readableEntry(ctx, s.tx, s.cfg, userOf(owner), p)
	if err != nil {
		return ResolvedEntry{}, err
	}
	return ResolvedEntry{EntryView: e.View(), blobKey: domain.ObjectKey(owner, e.Object())}, nil
}

// ResolveEntryByFileID verifies owner's read access to id and returns an
// authorized handle for streaming without repeating database lookups.
func (s *Space) ResolveEntryByFileID(ctx context.Context, owner kernel.OwnerID, id domain.FileID) (ResolvedEntry, error) {
	e, err := readableEntryByFileID(ctx, s.tx, s.cfg, userOf(owner), id)
	if err != nil {
		return ResolvedEntry{}, err
	}
	return ResolvedEntry{EntryView: e.View(), blobKey: domain.ObjectKey(owner, e.Object())}, nil
}

// OpenEntry opens a span of an entry already authorized by ResolveEntry or
// ResolveEntryByFileID without repeating the database lookup.
func (s *Space) OpenEntry(ctx context.Context, r ResolvedEntry, offset, length int64) (io.ReadCloser, error) {
	return s.read.OpenObject(ctx, r, offset, length)
}

// URLWithAttachment signs a GET URL for p with the requested attachment
// disposition.
func (s *Space) URLWithAttachment(ctx context.Context, owner kernel.OwnerID, p domain.Path, attachment bool) (Signed, domain.EntryView, error) {
	return s.url.DoWithAttachment(ctx, userOf(owner), p, attachment)
}

// URLByFileIDWithAttachment resolves id directly and signs a GET URL with the
// requested attachment disposition.
func (s *Space) URLByFileIDWithAttachment(ctx context.Context, owner kernel.OwnerID, id domain.FileID, attachment bool) (Signed, domain.EntryView, error) {
	return s.url.DoByFileIDWithAttachment(ctx, userOf(owner), id, attachment)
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
			var replacedObjs []domain.ObjectID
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
					revokedObjIDs, err := st.RevokeReferencesByFiles(owner, []domain.FileID{dv.FileID}, now)
					if err != nil {
						return err
					}
					replacedObjs = append(replacedObjs, revokedObjIDs...)
					tx.OnCommit(func() { s.cfg.invalidateOwnerURLs(owner) })
				}
				replacedObjs = append(replacedObjs, dv.ObjectID)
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
			if len(replacedObjs) > 0 {
				if err := s.cfg.releaseCandidates(tx, st, owner, replacedObjs, now); err != nil {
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
		moves := make([]EntryMove, 0, len(entries))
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
			moves = append(moves, EntryMove{
				Src:            e.Path,
				Dst:            dstPath,
				Expected:       e.Token,
				ExpectedFileID: e.FileID,
				NewVersion:     newVer,
			})
		}
		if err := st.MoveSubtree(owner, srcDir, dstDir, moves, now); err != nil {
			return err
		}
		for i, e := range entries {
			cnt, err := st.CountEntriesByObject(owner, e.ObjectID)
			if err != nil {
				return err
			}
			if cnt == 1 {
				if err := st.UpdateObjectTarget(owner, e.ObjectID, moves[i].Dst); err != nil {
					return err
				}
			}
		}
		count = len(entries)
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
		if err := s.cfg.releaseReplacedCandidates(tx, st, owner, candidates, now); err != nil {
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
	return s.copyAttachment(ctx, owner, key, dst, false, check)
}

// CopyAttachmentUnique saves an authorized live attachment key into dst's
// directory under dst's filename without overwriting any existing entry: for
// ObjectKey-backed objects it binds a fresh FileID at the first unoccupied
// path under LockOwnerNamespace; for legacy keys it copies bytes once via
// PutStreamUnique.
func (s *Space) CopyAttachmentUnique(ctx context.Context, owner kernel.OwnerID, key string, dst domain.Path,
	check func(context.Context, store.Tx) error) (domain.EntryView, error) {
	return s.copyAttachment(ctx, owner, key, dst, true, check)
}

func (s *Space) copyAttachment(ctx context.Context, owner kernel.OwnerID, key string, dst domain.Path, unique bool,
	check func(context.Context, store.Tx) error) (domain.EntryView, error) {
	if dst.IsRoot() {
		return domain.EntryView{}, domain.ErrInvalidPath
	}
	target := dst
	if unique {
		candName, err := domain.SpaceFilenameInDir(dst.Dir(), dst.Base(), "")
		if err != nil {
			return domain.EntryView{}, err
		}
		target, err = joinDirFilename(dst.Dir(), candName)
		if err != nil {
			return domain.EntryView{}, err
		}
	}
	a := userOf(owner)
	if err := s.cfg.grants.CanWrite(a, owner, target); err != nil {
		return domain.EntryView{}, err
	}
	if !domain.OwnsKey(owner, key) {
		return domain.EntryView{}, domain.ErrForbiddenKey
	}
	ctx, obj, found, err := s.prepareCopyAttachment(ctx, owner, key, target)
	if err != nil {
		return domain.EntryView{}, err
	}
	if found && obj.Key() == domain.ObjectKey(owner, obj.ID()) {
		return s.bindSharedObject(ctx, owner, obj, dst, target, unique, check)
	}
	data, mt, err := s.readLegacyAttachmentBytes(ctx, key, obj, found)
	if err != nil {
		return domain.EntryView{}, err
	}
	if unique {
		return s.PutStreamUnique(ctx, owner, dst.Dir(), dst.Base(), bytes.NewReader(data), mt, check)
	}
	return s.Put(ctx, owner, dst, data, mt, check)
}

func (s *Space) prepareCopyAttachment(ctx context.Context, owner kernel.OwnerID, key string, target domain.Path) (context.Context, domain.Object, bool, error) {
	var (
		obj      domain.Object
		found    bool
		snapEp   int64
		snapBusy bool
	)
	gates := s.cfg.matchingGates(target)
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
		return ctx, domain.Object{}, false, err
	}
	if len(gates) > 0 {
		if snapBusy {
			return ctx, domain.Object{}, false, fmt.Errorf("%w: reset in progress", domain.ErrVersionConflict)
		}
		fence, _ := gateFenceFromContext(ctx)
		if fence.BoundEpoch == nil && fence.SweepEpoch == nil {
			fence.BoundEpoch = &snapEp
			ctx = WithGateFence(ctx, fence)
		}
	}
	if found && !obj.Live() {
		return ctx, domain.Object{}, false, domain.ErrObjectDeleted
	}
	return ctx, obj, found, nil
}

func (s *Space) readLegacyAttachmentBytes(ctx context.Context, key string, obj domain.Object, found bool) ([]byte, string, error) {
	rc, info, err := openInfo(ctx, s.blobs, key, 0, blob.Whole.Length, s.cfg.policy.ReadDeadline)
	if err != nil {
		return nil, "", err
	}
	defer rc.Close()
	limit := s.cfg.limits.MaxSize(domain.UseEntry)
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > limit {
		return nil, "", fmt.Errorf("%w: %d > %d", domain.ErrTooLarge, len(data), limit)
	}
	mt := info.ContentType
	if found && obj.Declared().MediaType != "" {
		mt = obj.Declared().MediaType
	}
	if mt == "" {
		mt = "application/octet-stream"
	}
	return data, mt, nil
}

func (s *Space) bindSharedObject(ctx context.Context, owner kernel.OwnerID, obj domain.Object, dst, gateTarget domain.Path, unique bool,
	check func(context.Context, store.Tx) error) (domain.EntryView, error) {
	a := userOf(owner)
	now := s.clock.Now()
	d := obj.Declared()
	gates := s.cfg.matchingGates(gateTarget)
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
		targetPath := dst
		var expected domain.EntryToken
		var candidates []domain.ObjectID
		var nextVer int64 = 1
		fid := domain.NewFileID()
		createdAt := now
		if unique {
			targetPath, err = pickUniquePath(st, owner, dst.Dir(), dst.Base(), 1)
			if err != nil {
				return err
			}
			if err := s.cfg.grants.CanWrite(a, owner, targetPath); err != nil {
				return err
			}
		} else if curDst, derr := st.Entry(owner, dst); derr == nil {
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
			Path:      targetPath,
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
		if err := st.Apply(Changes{Entries: []EntryWrite{{Owner: owner, Path: targetPath, Entry: ev, Expected: expected}}}); err != nil {
			return err
		}
		if len(candidates) > 0 {
			if err := s.cfg.releaseReplacedCandidates(tx, st, owner, candidates, now); err != nil {
				return err
			}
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

// ListEntryReferencesByFileID resolves id directly and returns active
// conversation references for that entry in a single read snapshot.
func (s *Space) ListEntryReferencesByFileID(ctx context.Context, owner kernel.OwnerID, id domain.FileID) ([]domain.FileReference, error) {
	if !domain.IsFileID(string(id)) {
		return nil, domain.ErrNotFound
	}
	a := userOf(owner)
	var out []domain.FileReference
	err := s.tx.read(ctx, func(st Store) error {
		out = nil
		e, err := st.EntryByFileID(owner, id)
		if err != nil {
			return err
		}
		if err := e.Readable(a, s.cfg.grants); err != nil {
			return err
		}
		refs, err := st.ListReferencesByFiles(owner, []domain.FileID{e.FileID()})
		if err != nil {
			return err
		}
		out = refs
		return nil
	})
	return out, err
}

// Refs returns a RefService sharing Space's database, binder, clock, and config.
func (s *Space) Refs() *RefService {
	return NewRefService(s.tx.t, s.tx.b, s.clock, s.cfg)
}
