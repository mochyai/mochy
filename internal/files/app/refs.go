package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// UploadBindItem describes one attachment part inside a conversation node
// being appended in-tx.
type UploadBindItem struct {
	ObjectID  domain.ObjectID
	Key       string
	FileID    domain.FileID
	Name      string
	MediaType string
	Size      int64
	RefID     string
	NodeID    kernel.NodeID
	PartIndex int
	Internal  bool
}

// BindUploadsRequest is the input to RefService.BindConversationUploadsInTx.
type BindUploadsRequest struct {
	Owner             kernel.OwnerID
	TreeID            kernel.TreeID
	BranchID          kernel.BranchID
	DisableCloudSpace bool
	Items             []UploadBindItem
}

// BoundUpload is the bound space file and reference metadata for one item.
type BoundUpload struct {
	PartIndex int
	ObjectID  domain.ObjectID
	FileID    domain.FileID
	Path      domain.Path
	Size      int64
}

// NodeRefTarget identifies one purged conversation node whose file references
// should be deleted inside the purge transaction.
type NodeRefTarget struct {
	Owner    kernel.OwnerID
	BranchID kernel.BranchID
	NodeID   kernel.NodeID
}

// RefService manages conversation attachment references, lazy Uploads/<uuid>/
// binding, purge cleanup, revocation checks, and legacy backfill state.
type RefService struct {
	tx    txRepos
	clock Clock
	cfg   Config
}

// NewRefService builds a RefService over t and bind.
func NewRefService(t store.Transactor, bind Binder, c Clock, cfg Config) *RefService {
	return &RefService{tx: txRepos{t, bind}, clock: c, cfg: cfg}
}

// CheckRefLive verifies that an attachment reference has not been revoked by a
// confirmed delete and that its underlying recorded object is still live.
// It runs before any storage key extraction, signing, or cache lookup.
func (r *RefService) CheckRefLive(ctx context.Context, owner kernel.OwnerID, refID string, fileID domain.FileID, key string) error {
	if r == nil {
		return nil
	}
	var checkErr error
	err := r.tx.read(ctx, func(s Store) error {
		var err error
		checkErr, err = checkRefLiveInStore(s, owner, refID, fileID, key)
		return err
	})
	if err != nil {
		return err
	}
	return checkErr
}

// CheckRefLiveInSnapshot verifies attachment reference and object liveness
// inside a caller's already-open read snapshot without opening a nested Tx.
func (r *RefService) CheckRefLiveInSnapshot(sn store.Snapshot, owner kernel.OwnerID, refID string, fileID domain.FileID, key string) error {
	if r == nil || sn == nil {
		return nil
	}
	checkErr, err := checkRefLiveInStore(r.tx.b.Rows(sn), owner, refID, fileID, key)
	if err != nil {
		return err
	}
	return checkErr
}

func checkRefLiveInStore(s Store, owner kernel.OwnerID, refID string, fileID domain.FileID, key string) (checkErr error, err error) {
	if refID != "" || fileID != "" {
		_, revoked, err := s.CheckRefState(owner, refID, fileID)
		if err != nil {
			return nil, err
		}
		if revoked {
			return domain.ErrObjectDeleted, nil
		}
	}
	if key == "" {
		return nil, nil
	}
	o, found, err := lookupObjectByKey(s, owner, key)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, nil
	}
	if !o.Live() {
		return domain.ErrObjectDeleted, nil
	}
	// If the caller did not supply a specific ref_id or file_id, reject
	// unscoped access when any reference to this object was revoked.
	if refID == "" && fileID == "" {
		revoked, err := s.HasRevokedRefForObject(owner, o.ID())
		if err != nil {
			return nil, err
		}
		if revoked {
			return domain.ErrObjectDeleted, nil
		}
	}
	return nil, nil
}

// lookupObjectByKey finds a recorded object by blob_key, immutable object key,
// or legacy attachment key.
func lookupObjectByKey(s Store, owner kernel.OwnerID, key string) (domain.Object, bool, error) {
	o, _, err := s.ObjectByKey(owner, key)
	if err == nil {
		return o, true, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return domain.Object{}, false, err
	}
	id, perr := domain.ParseObjectKey(owner, key)
	if perr != nil {
		id, perr = domain.ParseAttachmentKey(owner, key)
	}
	if perr != nil {
		return domain.Object{}, false, nil
	}
	o, _, err = s.Object(owner, id)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Object{}, false, nil
	}
	if err != nil {
		return domain.Object{}, false, err
	}
	if o.Key() != key {
		return domain.Object{}, false, nil
	}
	return o, true, nil
}

// BindConversationUploadsInTx binds conversation message attachments inside
// conversation/app/append.go:appendTo's transaction. Skipped when Items is
// empty (+0 hot-turn SQL). Acquires LockOwnerNamespace (Step 3, after Step 1
// conversation branch lock).
func (r *RefService) BindConversationUploadsInTx(ctx context.Context, tx store.Tx, req BindUploadsRequest) ([]BoundUpload, error) {
	if r == nil || len(req.Items) == 0 {
		return nil, nil
	}
	s := r.tx.b.Bind(ctx, tx)
	if err := s.LockOwnerNamespace(req.Owner); err != nil {
		return nil, err
	}
	now := r.clock.Now()
	var sessionFolder domain.Path
	var folderReady bool
	ensureFolder := func() (domain.Path, error) {
		if folderReady {
			return sessionFolder, nil
		}
		p, err := r.ensureSessionFolderInTx(s, req.Owner, req.TreeID, now)
		if err != nil {
			return domain.Path{}, err
		}
		sessionFolder = p
		folderReady = true
		return p, nil
	}

	out := make([]BoundUpload, 0, len(req.Items))
	refs := make([]domain.FileReference, 0, len(req.Items))
	for _, it := range req.Items {
		o, found, err := resolveBindObject(s, req.Owner, it)
		if err != nil {
			return nil, err
		}
		if !found || !o.Live() {
			continue
		}
		fid := it.FileID
		var boundPath domain.Path
		if fid != "" {
			_, revoked, err := s.CheckRefState(req.Owner, "", fid)
			if err != nil {
				return nil, err
			}
			if revoked {
				fid = ""
				boundPath = domain.Path{}
			} else {
				existing, err := s.EntryByFileID(req.Owner, fid)
				if err != nil && !errors.Is(err, domain.ErrNotFound) {
					return nil, err
				}
				entryFound := err == nil
				if it.Key != "" || it.ObjectID != "" {
					valid := entryFound && existing.Object() == o.ID()
					if !valid {
						hasRef, herr := s.HasActiveRefForFileObject(req.Owner, fid, o.ID())
						if herr != nil {
							return nil, herr
						}
						valid = hasRef
					}
					if !valid && entryFound && o.Use() == domain.UseEntry && o.Target() == existing.Path() && o.AttachmentShared(o.Key()) && !o.ExpiresAt().IsZero() && now.Before(o.ExpiresAt()) {
						valid = true
					}
					if !valid {
						fid = ""
						boundPath = domain.Path{}
					} else if entryFound {
						boundPath = existing.Path()
					}
				} else if entryFound {
					boundPath = existing.Path()
				}
			}
		}
		// Only bind a new Uploads/<session>/ space entry when Cloud Space is
		// enabled, the part was not explicitly file_id-referenced, and the
		// object uses the unified ObjectKey physical layout.
		if !req.DisableCloudSpace && !it.Internal && it.FileID == "" && o.Key() == domain.ObjectKey(req.Owner, o.ID()) {
			dir, err := ensureFolder()
			if err != nil {
				return nil, err
			}
			name := it.Name
			if name == "" {
				name = o.Declared().Name
			}
			if name == "" {
				name = defaultUploadName(o.Declared().MediaType, it.PartIndex)
			}
			targetPath, err := pickUniquePath(s, req.Owner, dir, name, 2)
			if err != nil {
				return nil, err
			}
			fid = domain.NewFileID()
			d := o.Declared()
			ev := domain.EntryView{
				Owner:     req.Owner,
				Path:      targetPath,
				FileID:    fid,
				ObjectID:  o.ID(),
				Version:   1,
				Token:     domain.FormatEntryToken(o.ID(), 1),
				Size:      d.Size,
				Hash:      d.Hash,
				MD5:       d.MD5,
				MediaType: d.MediaType,
				CreatedAt: now,
				Modified:  now,
			}
			if err := s.Apply(Changes{Entries: []EntryWrite{{Owner: req.Owner, Path: targetPath, Entry: ev}}}); err != nil {
				return nil, err
			}
			boundPath = targetPath
		}
		refID := it.RefID
		if refID == "" {
			refID = domain.FormatConvRefID(req.BranchID, it.NodeID, it.PartIndex)
		}
		refs = append(refs, domain.FileReference{
			Owner:     req.Owner,
			ObjectID:  o.ID(),
			FileID:    fid,
			RefKind:   domain.RefKindConvNode,
			RefScope:  string(req.TreeID),
			BranchID:  req.BranchID,
			NodeID:    it.NodeID,
			RefID:     refID,
			CreatedAt: now,
		})
		out = append(out, BoundUpload{
			PartIndex: it.PartIndex,
			ObjectID:  o.ID(),
			FileID:    fid,
			Path:      boundPath,
			Size:      o.Declared().Size,
		})
	}
	if len(refs) > 0 {
		if err := s.InsertReferences(refs); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func resolveBindObject(s Store, owner kernel.OwnerID, it UploadBindItem) (domain.Object, bool, error) {
	if it.ObjectID != "" {
		o, _, err := s.Object(owner, it.ObjectID)
		if errors.Is(err, domain.ErrNotFound) {
			return domain.Object{}, false, nil
		}
		return o, err == nil, err
	}
	if it.Key != "" {
		return lookupObjectByKey(s, owner, it.Key)
	}
	if it.FileID != "" {
		entry, err := s.EntryByFileID(owner, it.FileID)
		if errors.Is(err, domain.ErrNotFound) {
			return domain.Object{}, false, nil
		}
		if err != nil {
			return domain.Object{}, false, err
		}
		o, _, err := s.Object(owner, entry.Object())
		if errors.Is(err, domain.ErrNotFound) {
			return domain.Object{}, false, nil
		}
		return o, err == nil, err
	}
	return domain.Object{}, false, nil
}

const minSessionFolderFilenameBudget = 48

func (r *RefService) ensureSessionFolderInTx(s Store, owner kernel.OwnerID, treeID kernel.TreeID, now time.Time) (domain.Path, error) {
	if sf, ok, err := s.SessionFolder(owner, treeID); err != nil {
		return domain.Path{}, err
	} else if ok && len(r.cfg.matchingGates(sf.FolderPath)) == 0 &&
		domain.MaxPathLen-len(sf.FolderPath.String())-1 >= minSessionFolderFilenameBudget {
		// Re-ensure folder marker in case the user deleted it earlier; never
		// auto-rename on title edits or override a user-moved folder path.
		// If a historical binding overlaps a gated prefix or leaves too little
		// path budget for uploaded filenames, fall back below to a fresh
		// Uploads/<uuid> folder so conversation appends never fail.
		if err := s.PutFolder(owner, sf.FolderPath); err != nil {
			return domain.Path{}, err
		}
		return sf.FolderPath, nil
	}
	// The owner namespace lock serializes first uploads across branches. The
	// title is presentation data and must never enter a path used by tools.
	cand, err := domain.ParsePath("Uploads/" + kernel.NewUUID())
	if err != nil {
		return domain.Path{}, err
	}
	if err := s.UpsertSessionFolder(domain.SessionFolder{
		Owner:      owner,
		TreeID:     treeID,
		FolderPath: cand,
		UserMoved:  false,
		CreatedAt:  now,
	}); err != nil {
		return domain.Path{}, err
	}
	if err := s.PutFolder(owner, cand); err != nil {
		return domain.Path{}, err
	}
	return cand, nil
}

func defaultUploadName(mediaType string, partIdx int) string {
	mt, _ := domain.ImageMediaType(mediaType)
	switch mt {
	case "image/png":
		return fmt.Sprintf("image-%d.png", partIdx+1)
	case "image/jpeg":
		return fmt.Sprintf("image-%d.jpg", partIdx+1)
	case "image/webp":
		return fmt.Sprintf("image-%d.webp", partIdx+1)
	case "image/gif":
		return fmt.Sprintf("image-%d.gif", partIdx+1)
	default:
		return fmt.Sprintf("attachment-%d.bin", partIdx+1)
	}
}

// RemoveNodeRefsInTx removes references for purged conversation nodes inside
// the purge transaction, acquiring LockOwnerNamespace in sorted ascending owner
// order (Step 3, after Step 1 conversation purge) and releasing any newly
// unreferenced objects.
func (r *RefService) RemoveNodeRefsInTx(ctx context.Context, tx store.Tx, targets []NodeRefTarget) error {
	if r == nil || len(targets) == 0 {
		return nil
	}
	byOwner := make(map[kernel.OwnerID][]NodeRefTarget)
	for _, t := range targets {
		if t.Owner == "" || t.BranchID == "" || t.NodeID == "" {
			continue
		}
		byOwner[t.Owner] = append(byOwner[t.Owner], t)
	}
	owners := make([]kernel.OwnerID, 0, len(byOwner))
	for o := range byOwner {
		owners = append(owners, o)
	}
	slices.Sort(owners)
	s := r.tx.b.Bind(ctx, tx)
	now := r.clock.Now()
	for _, owner := range owners {
		if err := s.LockOwnerNamespace(owner); err != nil {
			return err
		}
		var candidates []domain.ObjectID
		for _, t := range byOwner[owner] {
			ids, err := s.DeleteNodeRefs(owner, t.BranchID, t.NodeID)
			if err != nil {
				return err
			}
			candidates = append(candidates, ids...)
		}
		if err := r.cfg.releaseCandidates(tx, s, owner, candidates, now); err != nil {
			return err
		}
	}
	return nil
}

// RemoveBranchRefsInTx removes all references for dropped branches inside the
// purge transaction in sorted ascending owner order.
func (r *RefService) RemoveBranchRefsInTx(ctx context.Context, tx store.Tx, byOwner map[kernel.OwnerID][]kernel.BranchID) error {
	if r == nil || len(byOwner) == 0 {
		return nil
	}
	owners := make([]kernel.OwnerID, 0, len(byOwner))
	for o := range byOwner {
		owners = append(owners, o)
	}
	slices.Sort(owners)
	s := r.tx.b.Bind(ctx, tx)
	now := r.clock.Now()
	for _, owner := range owners {
		if err := s.LockOwnerNamespace(owner); err != nil {
			return err
		}
		ids, err := s.DeleteBranchRefs(owner, byOwner[owner])
		if err != nil {
			return err
		}
		if err := r.cfg.releaseCandidates(tx, s, owner, ids, now); err != nil {
			return err
		}
	}
	return nil
}

// RemoveTreeSessionFoldersInTx deletes files_session_folders bindings for
// permanently purged conversation trees inside the purge transaction in sorted
// ascending owner order.
func (r *RefService) RemoveTreeSessionFoldersInTx(ctx context.Context, tx store.Tx, byOwner map[kernel.OwnerID][]kernel.TreeID) error {
	if r == nil || len(byOwner) == 0 {
		return nil
	}
	owners := make([]kernel.OwnerID, 0, len(byOwner))
	for o := range byOwner {
		owners = append(owners, o)
	}
	slices.Sort(owners)
	s := r.tx.b.Bind(ctx, tx)
	for _, owner := range owners {
		if len(byOwner[owner]) == 0 {
			continue
		}
		if err := s.LockOwnerNamespace(owner); err != nil {
			return err
		}
		if err := s.DeleteSessionFoldersByTrees(owner, byOwner[owner]); err != nil {
			return err
		}
	}
	return nil
}

// BranchAttachmentQuery identifies one attachment part collected from a branch
// for batched revocation and Cloud Space metadata resolution.
type BranchAttachmentQuery struct {
	RefID  string
	FileID domain.FileID
	Key    string
}

// BranchAttachmentStatus reports whether an attachment is deleted/revoked and,
// when live and bound in Cloud Space, its current path and metadata.
type BranchAttachmentStatus struct {
	Deleted   bool
	SpacePath string
	BaseName  string
	Size      int64
}

// ResolveBranchAttachments resolves deletion/revocation status and current
// Cloud Space paths for all queries in ONE transaction using batched IN queries
// instead of per-item transactions.
func (r *RefService) ResolveBranchAttachments(ctx context.Context, owner kernel.OwnerID, queries []BranchAttachmentQuery, includeSpace bool) (map[string]BranchAttachmentStatus, error) {
	if r == nil || len(queries) == 0 {
		return map[string]BranchAttachmentStatus{}, nil
	}
	refIDSet := make(map[string]bool, len(queries))
	refIDs := make([]string, 0, len(queries))
	fileIDSet := make(map[domain.FileID]bool, len(queries))
	fileIDs := make([]domain.FileID, 0, len(queries))
	for _, q := range queries {
		if q.RefID != "" && !refIDSet[q.RefID] {
			refIDSet[q.RefID] = true
			refIDs = append(refIDs, q.RefID)
		}
		if domain.IsFileID(string(q.FileID)) && !fileIDSet[q.FileID] {
			fileIDSet[q.FileID] = true
			fileIDs = append(fileIDs, q.FileID)
		}
	}
	var result map[string]BranchAttachmentStatus
	err := r.tx.read(ctx, func(st Store) error {
		result = nil
		refs, err := st.ReferencesByRefIDs(owner, refIDs)
		if err != nil {
			return err
		}
		byRefID := make(map[string]domain.FileReference, len(refs))
		for _, ref := range refs {
			byRefID[ref.RefID] = ref
		}
		revokedFiles, err := st.RevokedFileIDs(owner, fileIDs)
		if err != nil {
			return err
		}
		var entries map[domain.FileID]domain.EntryView
		if includeSpace && len(fileIDs) > 0 {
			entries, err = st.EntriesByFileIDs(owner, fileIDs)
			if err != nil {
				return err
			}
		}

		objIDSet := make(map[domain.ObjectID]bool)
		objIDs := make([]domain.ObjectID, 0)
		itemObj := make(map[string]domain.ObjectID, len(queries))
		out := make(map[string]BranchAttachmentStatus, len(queries))
		for _, q := range queries {
			if ref, ok := byRefID[q.RefID]; ok {
				if ref.Revoked() {
					out[q.RefID] = BranchAttachmentStatus{Deleted: true}
					continue
				}
				if ref.ObjectID != "" {
					itemObj[q.RefID] = ref.ObjectID
					if !objIDSet[ref.ObjectID] {
						objIDSet[ref.ObjectID] = true
						objIDs = append(objIDs, ref.ObjectID)
					}
				}
			}
			if q.FileID != "" && revokedFiles[q.FileID] {
				out[q.RefID] = BranchAttachmentStatus{Deleted: true}
				continue
			}
			if _, hasObj := itemObj[q.RefID]; !hasObj {
				if ev, ok := entries[q.FileID]; ok && ev.ObjectID != "" {
					itemObj[q.RefID] = ev.ObjectID
					if !objIDSet[ev.ObjectID] {
						objIDSet[ev.ObjectID] = true
						objIDs = append(objIDs, ev.ObjectID)
					}
				} else if q.Key != "" {
					o, found, err := lookupObjectByKey(st, owner, q.Key)
					if err != nil {
						return err
					}
					if found && !o.Live() {
						out[q.RefID] = BranchAttachmentStatus{Deleted: true}
						continue
					}
				}
			}
		}
		deadObjs := make(map[domain.ObjectID]bool)
		if len(objIDs) > 0 {
			objs, err := st.Objects(owner, objIDs)
			if err != nil {
				return err
			}
			for _, o := range objs {
				if !o.Live() {
					deadObjs[o.ID()] = true
				}
			}
		}
		for _, q := range queries {
			if cur, done := out[q.RefID]; done && cur.Deleted {
				continue
			}
			if oid, ok := itemObj[q.RefID]; ok && deadObjs[oid] {
				out[q.RefID] = BranchAttachmentStatus{Deleted: true}
				continue
			}
			stOut := BranchAttachmentStatus{}
			if includeSpace && q.FileID != "" {
				if ev, ok := entries[q.FileID]; ok {
					stOut.SpacePath = ev.Path.String()
					stOut.BaseName = ev.Path.Base()
					stOut.Size = ev.Size
				}
			}
			out[q.RefID] = stOut
		}
		result = out
		return nil
	})
	return result, err
}

// ListBranchReferences returns references recorded for owner on branch.
func (r *RefService) ListBranchReferences(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID) ([]domain.FileReference, error) {
	if r == nil {
		return nil, nil
	}
	var out []domain.FileReference
	err := r.tx.read(ctx, func(s Store) error {
		out = nil
		refs, err := s.ListReferencesByBranch(owner, branch)
		if err != nil {
			return err
		}
		out = refs
		return nil
	})
	return out, err
}

// RecordBackfillRefs inserts backfilled legacy references for one batch under
// each owner's namespace lock (sorted ascending).
func (r *RefService) RecordBackfillRefs(ctx context.Context, refs []domain.FileReference) error {
	if r == nil || len(refs) == 0 {
		return nil
	}
	byOwner := make(map[kernel.OwnerID][]domain.FileReference)
	for _, ref := range refs {
		byOwner[ref.Owner] = append(byOwner[ref.Owner], ref)
	}
	owners := make([]kernel.OwnerID, 0, len(byOwner))
	for o := range byOwner {
		owners = append(owners, o)
	}
	slices.Sort(owners)
	return r.tx.do(ctx, func(s Store) error {
		for _, owner := range owners {
			if err := s.LockOwnerNamespace(owner); err != nil {
				return err
			}
			resolved := make([]domain.FileReference, 0, len(byOwner[owner]))
			for _, ref := range byOwner[owner] {
				if ref.ObjectID == "" && ref.RefID != "" {
					continue
				}
				resolved = append(resolved, ref)
			}
			if err := s.InsertReferences(resolved); err != nil {
				return err
			}
		}
		return nil
	})
}

// ResolveBackfillKey maps a legacy blob key to its recorded object_id and
// matching space file_id (if a space entry currently points at it).
func (r *RefService) ResolveBackfillKey(ctx context.Context, owner kernel.OwnerID, key string) (objID domain.ObjectID, fileID domain.FileID, ok bool, err error) {
	if r == nil || key == "" {
		return "", "", false, nil
	}
	err = r.tx.read(ctx, func(s Store) error {
		objID, fileID, ok = "", "", false
		o, found, err := lookupObjectByKey(s, owner, key)
		if err != nil || !found {
			return err
		}
		objID = o.ID()
		ok = true
		if !o.Target().IsRoot() {
			if e, eerr := s.Entry(owner, o.Target()); eerr == nil && e.Object() == o.ID() {
				fileID = e.FileID()
			}
		}
		if fileID == "" {
			if fid, ferr := s.FirstFileIDByObject(owner, o.ID()); ferr == nil {
				fileID = fid
			}
		}
		return nil
	})
	return objID, fileID, ok, err
}

// BackfillState returns the durable cursor and completion state for the legacy
// conversation node reference backfill.
func (r *RefService) BackfillState(ctx context.Context) (cursor string, completed bool, err error) {
	if r == nil {
		return "", true, nil
	}
	err = r.tx.read(ctx, func(s Store) error {
		cursor, completed = "", false
		c, done, berr := s.BackfillState(domain.BackfillNameConvRefs)
		if berr != nil {
			return berr
		}
		cursor, completed = c, done
		return nil
	})
	return cursor, completed, err
}

// SaveBackfillState persists the durable backfill cursor and optional
// completion timestamp.
func (r *RefService) SaveBackfillState(ctx context.Context, cursor string, completed bool) error {
	if r == nil {
		return nil
	}
	var comp *time.Time
	if completed {
		now := r.clock.Now()
		comp = &now
	}
	return r.tx.do(ctx, func(s Store) error {
		return s.SaveBackfillState(domain.BackfillNameConvRefs, cursor, comp)
	})
}
