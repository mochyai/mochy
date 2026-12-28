package app

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
)

// globalMovedKey records in the migration ledger that a scope's global part
// left the old directory.
const globalMovedKey = "layout:" + domain.LegacyGlobalPrefix

// settleGlobalDir moves the global part out of the old directory before a
// memory job reads or writes the layout, so no job sees both. The move runs
// until the ledger records it for the scope, and again while a baseline is
// keyed under the old directory: the previous release, rolled back to,
// writes there.
func (s *Service) settleGlobalDir(ctx context.Context, o kernel.OwnerID, scopeID string, epoch int64) error {
	var (
		done bool
		st   domain.MemoryState
	)
	if err := s.tx.do(ctx, func(r Repos) (err error) {
		if done, err = r.V2.Migrated(o, scopeID, globalMovedKey); err != nil {
			return err
		}
		st, _, err = r.V2.GetState(o, scopeID)
		return err
	}); err != nil {
		return err
	}
	if done && !keyedUnderOldGlobal(st.LastTokens) && !keyedUnderOldGlobal(st.LastGeneratedSummaries) {
		return nil
	}
	if err := s.moveLegacyGlobal(ctx, o, scopeID, epoch); err != nil {
		return err
	}
	return s.inActiveScope(ctx, o, scopeID, epoch, func(_ context.Context, _ store.Tx, r Repos, _ domain.MemoryState) error {
		_, err := r.V2.MarkMigrated(o, scopeID, globalMovedKey, s.d.Clock.Now())
		return err
	})
}

func keyedUnderOldGlobal(m map[string]string) bool {
	for k := range m {
		if _, old := domain.MovedGlobalPath(k); old {
			return true
		}
	}
	return false
}

// moveLegacyGlobal renames the old global directory to global/: files, the
// rows keyed by path (card stats, vectors, summary baselines) and the links
// into it, in cards and summaries alike. It regenerates nothing: a summary
// and its baseline get the same rewrite, so the owner's pending edits stay
// pending, and the next absorb takes them as before.
//
// A file already at its new path stays and its source is dropped: an earlier
// pass copied it, or it was written there since. Sources are deleted last,
// so a pass that fails anywhere leaves them for the next one to finish.
func (s *Service) moveLegacyGlobal(ctx context.Context, o kernel.OwnerID, scopeID string, epoch int64) error {
	listed, err := s.d.Tree.List(ctx, o)
	if err != nil {
		return err
	}
	var olds []string
	for p := range listed {
		if _, old := domain.MovedGlobalPath(p); old {
			olds = append(olds, p)
		}
	}
	slices.Sort(olds)
	copied := make(map[string][]byte, len(olds))
	for _, p := range olds {
		dst, _ := domain.MovedGlobalPath(p)
		if _, taken := listed[dst]; taken {
			continue
		}
		raw, _, err := s.d.Tree.Read(ctx, o, p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		raw, _ = relinked(dst, raw)
		if err := s.writeFenced(ctx, o, scopeID, dst, raw, "", epoch); err != nil && !errors.Is(err, ErrConflict) {
			return err
		}
		copied[p] = raw
	}
	if err := s.tx.do(ctx, func(r Repos) error {
		return r.V2.MoveGlobalRows(o, scopeID, epoch)
	}); err != nil {
		return err
	}
	if err := s.relinkSections(ctx, o, scopeID, epoch, listed); err != nil {
		return err
	}
	for _, p := range olds {
		dst, _ := domain.MovedGlobalPath(p)
		dstRaw, _, err := s.d.Tree.Read(ctx, o, dst)
		if err != nil {
			return err
		}
		// For files copied in this pass, verify destination bytes match before
		// deleting the source. When dst already existed before this pass, the
		// new path wins (matching rollback re-move semantics).
		if wantRaw, wasCopied := copied[p]; wasCopied && !bytes.Equal(dstRaw, wantRaw) {
			s.d.Log.WarnContext(ctx, "memory: keeping legacy global file because copied destination differs",
				"owner", o, "src", p, "dst", dst)
			continue
		}
		if err := s.d.Tree.Delete(ctx, o, p, listed[p].Token, WriteFence{
			ScopeID:       scopeID,
			ExpectedEpoch: epoch,
		}); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// relinkSections rewrites the links into the old global directory in the
// section files of listed.
func (s *Service) relinkSections(ctx context.Context, o kernel.OwnerID, scopeID string, epoch int64, listed map[string]domain.ListedFile) error {
	var paths []string
	for p := range listed {
		if strings.HasPrefix(p, domain.SectionsPrefix) {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	for _, p := range paths {
		if !domain.IsCardRelPath(p) && !isSummaryPath(p) {
			continue
		}
		raw, tok, err := s.d.Tree.Read(ctx, o, p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		out, changed := relinked(p, raw)
		if !changed {
			continue
		}
		if err := s.writeFenced(ctx, o, scopeID, p, out, tok, epoch); err != nil {
			return err
		}
	}
	return nil
}

// relinked is raw, the file at p, with its links into the old global
// directory pointed at global/: a card's frontmatter links, a summary's
// Markdown links. Any other file comes back as it is.
func relinked(p string, raw []byte) ([]byte, bool) {
	switch {
	case domain.IsCardRelPath(p):
		return domain.RelinkCard(raw)
	case isSummaryPath(p):
		out := domain.RelinkSummary(string(raw))
		return []byte(out), out != string(raw)
	}
	return raw, false
}

// isSummaryPath reports whether p is the summary of the global part or of a
// section.
func isSummaryPath(p string) bool {
	sec := domain.SectionOfRelPath(p)
	return sec != "" && p == domain.SummaryRelPathOfSection(sec)
}
