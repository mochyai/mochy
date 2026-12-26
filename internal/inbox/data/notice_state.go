package data

import (
	"context"
	"strings"

	"github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

func (r items) NoticeStates(_ context.Context, bs []kernel.BranchID, runs []kernel.RunID) ([]app.NoticeState, error) {
	if len(bs) == 0 && len(runs) == 0 {
		return nil, nil
	}
	var clauses []string
	args := make([]any, 0, len(bs)+len(runs))
	if len(bs) > 0 {
		clauses = append(clauses, `(branch IN (?`+strings.Repeat(",?", len(bs)-1)+`) AND state = 'pending' AND kind = 'task_notice')`)
		for _, b := range bs {
			args = append(args, string(b))
		}
	}
	if len(runs) > 0 {
		clauses = append(clauses, `claimed_by IN (?`+strings.Repeat(",?", len(runs)-1)+`)`)
		for _, run := range runs {
			args = append(args, string(run))
		}
	}
	return readNoticeStates(query.Of(r.tx), `SELECT branch, claimed_by, state = 'pending', MAX(seq) FROM inbox_items
 WHERE `+strings.Join(clauses, " OR ")+` GROUP BY branch, claimed_by, state`, args...)
}
func (s *Store) SessionNotices(sn store.Snapshot, owner kernel.OwnerID, branches []kernel.BranchID, runs []kernel.RunID) ([]app.NoticeState, error) {
	if len(runs) > 0 {
		args := []any{string(owner)}
		for _, r := range runs {
			args = append(args, string(r))
		}
		return readNoticeStates(query.Of(sn), "SELECT branch,claimed_by,false,MAX(seq) FROM inbox_items WHERE owner=? AND claimed_by IN (?"+strings.Repeat(",?", len(runs)-1)+") GROUP BY branch,claimed_by", args...)
	}
	filter := "owner=? AND kind='task_notice' AND state='pending'"
	args := []any{string(owner)}
	if len(branches) > 0 {
		filter += " AND branch IN (?" + strings.Repeat(",?", len(branches)-1) + ")"
		for _, b := range branches {
			args = append(args, string(b))
		}
	}
	return readNoticeStates(query.Of(sn), "SELECT branch,'',true,MAX(seq) FROM inbox_items WHERE "+filter+" GROUP BY branch", args...)
}
func readNoticeStates(q query.Q, sql string, args ...any) ([]app.NoticeState, error) {
	rows, err := q.Query(sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []app.NoticeState
	for rows.Next() {
		var s app.NoticeState
		if err := rows.Scan(&s.Branch, &s.ClaimedBy, &s.Pending, &s.Newest); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
