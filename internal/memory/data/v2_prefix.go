package data

import (
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
)

// MoveGlobalRows re-keys (owner, scope_id)'s card stats, vectors and summary
// baselines from the old global directory to domain.GlobalDir, fenced by
// reset_epoch == expectedEpoch under the scope lock it takes. Where both
// paths have an entry, the one at the new path stays. Each table takes an
// insert of the moved rows that skips a taken key, which stays correct when
// a writer that holds no scope lock adds the key meanwhile, and a delete of
// the old rows.
func (s *V2Store) MoveGlobalRows(o kernel.OwnerID, scopeID string, expectedEpoch int64) error {
	sc := domain.NormalizeScopeID(scopeID)
	if err := s.LockScope(o, sc); err != nil {
		return err
	}
	st, _, err := s.GetState(o, sc)
	if err != nil {
		return err
	}
	if st.ResetEpoch != expectedEpoch {
		return domain.ErrEpochMismatch
	}
	from, to := domain.LegacyGlobalPrefix, domain.GlobalDir+"/"
	n := len(from) // ASCII
	for _, t := range []struct{ table, cols string }{
		{"memory_card_stats", "read_count, cited_count, frontpage_hidden, last_used_at, created_at"},
		{"memory_vectors", "content_token, section, embedding"},
	} {
		if _, err := s.q().Exec(`INSERT INTO `+t.table+` (owner, scope_id, rel_path, `+t.cols+`)
SELECT owner, scope_id, ? || substr(rel_path, ?), `+t.cols+` FROM `+t.table+`
WHERE owner = ? AND scope_id = ? AND substr(rel_path, 1, ?) = ?
ON CONFLICT (owner, scope_id, rel_path) DO NOTHING`,
			to, n+1, string(o), sc, n, from); err != nil {
			return wrap("move "+t.table+" paths", err)
		}
		if _, err := s.q().Exec(`DELETE FROM `+t.table+` WHERE owner = ? AND scope_id = ? AND substr(rel_path, 1, ?) = ?`,
			string(o), sc, n, from); err != nil {
			return wrap("drop moved "+t.table+" paths", err)
		}
	}
	tokens, summaries, changed := domain.MoveGlobalBaselines(st.LastTokens, st.LastGeneratedSummaries)
	if !changed {
		return nil
	}
	if tokens == nil {
		tokens = map[string]string{}
	}
	if summaries == nil {
		summaries = map[string]string{}
	}
	return s.SaveSummaryState(o, sc, expectedEpoch, domain.SummaryStatePatch{
		Tokens:    tokens,
		Summaries: summaries,
	})
}
