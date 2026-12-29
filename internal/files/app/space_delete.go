package app

import (
	"context"
	"fmt"

	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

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
// the owner namespace lock. Returns *domain.DeleteConflictError if impactToken
// drifted, if active references exist and !force, or if force is set with
// active references and an empty impactToken.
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
			if impactToken != "" && innerToken != rawToken {
				return &domain.DeleteConflictError{Impact: imp, Drifted: true}
			}
			if imp.TotalRefs > 0 && !force {
				return &domain.DeleteConflictError{Impact: imp}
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
			candidates := []domain.ObjectID{v.ObjectID}
			if v.FileID != "" {
				revokedObjIDs, err := st.RevokeReferencesByFiles(owner, []domain.FileID{v.FileID}, now)
				if err != nil {
					return err
				}
				candidates = append(candidates, revokedObjIDs...)
				tx.OnCommit(func() { s.cfg.invalidateOwnerURLs(owner) })
			}
			if err := s.cfg.releaseCandidates(tx, st, owner, candidates, now); err != nil {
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
		if impactToken != "" && innerToken != rawToken {
			return &domain.DeleteConflictError{Impact: imp, Drifted: true}
		}
		if imp.TotalRefs > 0 && !force {
			return &domain.DeleteConflictError{Impact: imp}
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
			revokedObjIDs, err := st.RevokeReferencesByFiles(owner, fids, now)
			if err != nil {
				return err
			}
			candidates = append(candidates, revokedObjIDs...)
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
