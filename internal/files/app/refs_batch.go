package app

import (
	"context"

	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// RefCheckItem identifies one attachment reference/object to test for deletion.
type RefCheckItem struct {
	RefID  string
	FileID domain.FileID
	Key    string
}

// CheckRefsDeleted batch-checks revocation and object liveness for items in a
// single read snapshot using O(1) batched SQL queries. It returns a parallel
// slice where deleted[i] is true iff CheckRefLive would return ErrObjectDeleted
// for items[i]. Any storage error fails closed and is returned to the caller.
func (r *RefService) CheckRefsDeleted(ctx context.Context, owner kernel.OwnerID, items []RefCheckItem) ([]bool, error) {
	if r == nil || len(items) == 0 {
		return make([]bool, len(items)), nil
	}
	var out []bool
	err := r.tx.read(ctx, func(st Store) error {
		var rerr error
		out, rerr = checkRefsDeletedInStore(st, owner, items)
		return rerr
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func checkRefsDeletedInStore(st Store, owner kernel.OwnerID, items []RefCheckItem) ([]bool, error) {
	out := make([]bool, len(items))
	if len(items) == 0 {
		return out, nil
	}
	refIDSet := make(map[string]struct{}, len(items))
	var refIDs []string
	for _, it := range items {
		if it.RefID != "" {
			if _, seen := refIDSet[it.RefID]; !seen {
				refIDSet[it.RefID] = struct{}{}
				refIDs = append(refIDs, it.RefID)
			}
		}
	}
	byRefID := make(map[string]domain.FileReference, len(refIDs))
	if len(refIDs) > 0 {
		refs, err := st.ReferencesByRefIDs(owner, refIDs)
		if err != nil {
			return nil, err
		}
		for _, ref := range refs {
			if cur, ok := byRefID[ref.RefID]; !ok || (ref.Revoked() && !cur.Revoked()) {
				byRefID[ref.RefID] = ref
			}
		}
	}
	fileIDSet := make(map[domain.FileID]struct{})
	var fileIDs []domain.FileID
	for i, it := range items {
		if it.RefID != "" {
			if ref, found := byRefID[it.RefID]; found {
				if ref.Revoked() {
					out[i] = true
				}
				// CheckRefState returns immediately when refID matches a row.
				continue
			}
		}
		if it.FileID != "" {
			if _, seen := fileIDSet[it.FileID]; !seen {
				fileIDSet[it.FileID] = struct{}{}
				fileIDs = append(fileIDs, it.FileID)
			}
		}
	}
	var revokedFiles map[domain.FileID]bool
	if len(fileIDs) > 0 {
		var err error
		revokedFiles, err = st.RevokedFileIDs(owner, fileIDs)
		if err != nil {
			return nil, err
		}
	}
	keySet := make(map[string]struct{})
	var keys []string
	for i, it := range items {
		if out[i] {
			continue
		}
		if it.RefID == "" {
			if it.FileID != "" && revokedFiles[it.FileID] {
				out[i] = true
				continue
			}
		} else if _, found := byRefID[it.RefID]; !found {
			if it.FileID != "" && revokedFiles[it.FileID] {
				out[i] = true
				continue
			}
		}
		if it.Key != "" {
			if _, seen := keySet[it.Key]; !seen {
				keySet[it.Key] = struct{}{}
				keys = append(keys, it.Key)
			}
		}
	}
	if len(keys) == 0 {
		return out, nil
	}
	objsByKey, err := st.ObjectsByKeys(owner, keys)
	if err != nil {
		return nil, err
	}
	fallbackIDSet := make(map[domain.ObjectID]struct{})
	var fallbackIDs []domain.ObjectID
	parsedIDByKey := make(map[string]domain.ObjectID)
	for _, k := range keys {
		if _, ok := objsByKey[k]; ok {
			continue
		}
		id, perr := domain.ParseObjectKey(owner, k)
		if perr != nil {
			id, perr = domain.ParseAttachmentKey(owner, k)
		}
		if perr != nil {
			continue
		}
		parsedIDByKey[k] = id
		if _, seen := fallbackIDSet[id]; !seen {
			fallbackIDSet[id] = struct{}{}
			fallbackIDs = append(fallbackIDs, id)
		}
	}
	objsByID := make(map[domain.ObjectID]domain.Object, len(fallbackIDs))
	if len(fallbackIDs) > 0 {
		objs, err := st.Objects(owner, fallbackIDs)
		if err != nil {
			return nil, err
		}
		for _, o := range objs {
			objsByID[o.ID()] = o
		}
	}
	unscopedSet := make(map[domain.ObjectID]struct{})
	var unscopedIDs []domain.ObjectID
	unscopedItemObj := make(map[int]domain.ObjectID)
	for i, it := range items {
		if out[i] || it.Key == "" {
			continue
		}
		o, found := objsByKey[it.Key]
		if !found {
			if pid, ok := parsedIDByKey[it.Key]; ok {
				if cand, ok := objsByID[pid]; ok && cand.Key() == it.Key {
					o, found = cand, true
				}
			}
		}
		if !found {
			continue
		}
		if !o.Live() {
			out[i] = true
			continue
		}
		if it.RefID == "" && it.FileID == "" {
			unscopedItemObj[i] = o.ID()
			if _, seen := unscopedSet[o.ID()]; !seen {
				unscopedSet[o.ID()] = struct{}{}
				unscopedIDs = append(unscopedIDs, o.ID())
			}
		}
	}
	if len(unscopedIDs) > 0 {
		revokedObjs, err := st.RevokedObjectIDs(owner, unscopedIDs)
		if err != nil {
			return nil, err
		}
		for i, oid := range unscopedItemObj {
			if revokedObjs[oid] {
				out[i] = true
			}
		}
	}
	return out, nil
}
