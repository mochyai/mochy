package data

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

const questionCols = `id, owner, branch, root_branch, run_id, root_run, tool_call_id, wire_call, intent,
	away_timeout, engaged_timeout, asked_at, away_from, engaged, version`

// questions implements app.QuestionRepo in one Tx or read snapshot. kind and
// subject are written once at insert for the approval index and never rewritten.
type questions struct {
	e store.Engine
	q store.Snapshot
}

func (r questions) InsertIfAbsent(ctx context.Context, q domain.Question) (domain.Question, bool, error) {
	intent, err := jsonText(q.Intent())
	if err != nil {
		return domain.Question{}, false, err
	}
	res, err := query.Of(r.q).Exec(`INSERT INTO inbox_questions (id, owner, branch, root_branch, run_id, root_run, tool_call_id,
		wire_call, kind, subject, intent, away_timeout, engaged_timeout, asked_at, away_from, engaged, version)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1) ON CONFLICT DO NOTHING`,
		string(q.ID()), string(q.Owner()), string(q.Branch()), string(q.RootBranch()), string(q.Run()),
		string(q.RootRun()), q.ToolCallID(), q.WireCall(), string(q.Kind()), q.Subject(), intent,
		int64(q.Policy().AwayTimeout), int64(q.Policy().EngagedTimeout), q.AskedAt(), q.AwayFrom(), boolInt(q.Engaged()))
	n, err := affected(res, err)
	if err != nil {
		return domain.Question{}, false, err
	}
	if n == 0 {
		stored, _, err := r.GetByCall(ctx, q.Run(), q.ToolCallID())
		return stored, false, err
	}
	return q, true, nil
}

func (r questions) Get(_ context.Context, id domain.QuestionID) (domain.Question, int64, error) {
	return r.one("id = ?", string(id))
}

func (r questions) GetByCall(_ context.Context, run kernel.RunID, toolCall string) (domain.Question, int64, error) {
	return r.one("run_id = ? AND tool_call_id = ?", string(run), toolCall)
}

func (r questions) one(where string, args ...any) (domain.Question, int64, error) {
	return oneQuestion(query.Of(r.q), where, args...)
}

func oneQuestion(q query.Q, where string, args ...any) (domain.Question, int64, error) {
	v, err := scanQuestion(q.QueryRow(`SELECT `+questionCols+` FROM inbox_questions WHERE `+where, args...))
	if err != nil {
		return domain.Question{}, 0, notFound(err, fmt.Sprintf("question %v", args))
	}
	return v.Question, v.Version, nil
}

// Save rewrites the away clock and engaged.
func (r questions) Save(_ context.Context, q domain.Question, version int64) error {
	res, err := query.Of(r.q).Exec(`UPDATE inbox_questions SET away_from = ?, engaged = ?, version = version + 1
		WHERE id = ? AND version = ?`, q.AwayFrom(), boolInt(q.Engaged()), string(q.ID()), version)
	if err != nil {
		return err
	}
	return query.ExpectOne(res)
}

func (r questions) ByBranch(_ context.Context, b kernel.BranchID) ([]app.VersionedQuestion, error) {
	return r.list("(branch = ? OR root_branch = ?) ORDER BY asked_at, id", string(b), string(b))
}

func (r questions) ByRun(_ context.Context, run kernel.RunID) ([]app.VersionedQuestion, error) {
	return r.list("run_id = ? ORDER BY asked_at, id", string(run))
}

func (r questions) ByRootRun(_ context.Context, o kernel.OwnerID, root kernel.RunID) ([]app.VersionedQuestion, error) {
	return r.list("owner = ? AND root_run = ? ORDER BY asked_at, id", string(o), string(root))
}

func (r questions) ByIDs(_ context.Context, ids []domain.QuestionID) ([]app.VersionedQuestion, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = string(id)
	}
	return r.list("id IN (?"+strings.Repeat(", ?", len(ids)-1)+") ORDER BY asked_at, id", args...)
}

func (r questions) ByWireCall(_ context.Context, b kernel.BranchID, wire string) ([]app.VersionedQuestion, error) {
	return r.list("wire_call = ? AND (branch = ? OR root_branch = ?) ORDER BY asked_at DESC, id DESC",
		wire, string(b), string(b))
}

func (r questions) Approvals(_ context.Context, o kernel.OwnerID, b kernel.BranchID, subject string) ([]app.VersionedQuestion, error) {
	return r.list("owner = ? AND branch = ? AND subject = ? AND kind = ? ORDER BY asked_at DESC, id DESC",
		string(o), string(b), subject, string(domain.KindApproval))
}

func (r questions) list(where string, args ...any) ([]app.VersionedQuestion, error) {
	return listQuestions(query.Of(r.q), where, args...)
}

func listQuestions(q query.Q, where string, args ...any) ([]app.VersionedQuestion, error) {
	rows, err := q.Query(`SELECT `+questionCols+` FROM inbox_questions WHERE `+where, args...)
	return collect(rows, err, scanQuestion)
}

// ForgetBranches drops the questions asked on the branches; a deleted root
// branch takes its sub-agents' questions with it.
func (r questions) ForgetBranches(_ context.Context, bs []kernel.BranchID) error {
	if len(bs) == 0 {
		return nil
	}
	in, args := inBranches("branch", bs)
	rootIn, rootArgs := inBranches("root_branch", bs)
	_, err := query.Of(r.q).Exec(`DELETE FROM inbox_questions WHERE `+in+` OR `+rootIn, append(args, rootArgs...)...)
	return err
}

func scanQuestion(sc scanner) (app.VersionedQuestion, error) {
	var (
		id, owner, branch, rootBranch, run, rootRun, call, wire, intent string
		away, engagedFor, engaged, version                              int64
		askedAt, awayFrom                                               time.Time
	)
	if err := sc.Scan(&id, &owner, &branch, &rootBranch, &run, &rootRun, &call, &wire, &intent, &away, &engagedFor,
		&askedAt, &awayFrom, &engaged, &version); err != nil {
		return app.VersionedQuestion{}, err
	}
	s := domain.QuestionSnapshot{ID: domain.QuestionID(id), AskedAt: askedAt, AwayFrom: awayFrom, Engaged: engaged != 0,
		Spec: domain.AskSpec{Owner: kernel.OwnerID(owner), Branch: kernel.BranchID(branch),
			RootBranch: kernel.BranchID(rootBranch), Run: kernel.RunID(run), RootRun: kernel.RunID(rootRun),
			ToolCallID: call, WireCall: wire, Policy: domain.AwayPolicy{AwayTimeout: time.Duration(away), EngagedTimeout: time.Duration(engagedFor)}}}
	if err := json.Unmarshal([]byte(intent), &s.Spec.Intent); err != nil {
		return app.VersionedQuestion{}, fmt.Errorf("inbox: question %s: %w", id, err)
	}
	q, err := domain.RestoreQuestion(s)
	return app.VersionedQuestion{Question: q, Version: version}, err
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
