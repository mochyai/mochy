package data_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// Count variable-width values handed to Scan, including a whole JSON body if
// the query ever starts fetching it again. Fixed-width columns cannot grow
// when the same branch acquires older turn marks.
type measuredSessionSnapshot struct {
	store.Snapshot
	query.Q
	bytes *int
}

func (s measuredSessionSnapshot) Query(sql string, args ...any) (query.Rows, error) {
	rows, err := s.Q.Query(sql, args...)
	if err != nil {
		return nil, err
	}
	return measuredSessionRows{rows, s.bytes}, nil
}

type measuredSessionRows struct {
	query.Rows
	bytes *int
}

func (r measuredSessionRows) Scan(dest ...any) error {
	if err := r.Rows.Scan(dest...); err != nil {
		return err
	}
	for _, target := range dest {
		v := reflect.ValueOf(target).Elem()
		if v.Kind() == reflect.String || v.Kind() == reflect.Slice {
			*r.bytes += v.Len()
		}
	}
	return nil
}

func TestSessionSummaryBytesIndependentOfHistory(t *testing.T) {
	t.Parallel()
	engines(t, func(t *testing.T, h *harness) {
		entry := domain.Entry{
			Owner: "alice", Branch: "branch", Tree: "tree", Title: "tree title", LineTitle: "line title", Listed: true, Pinned: true,
			LastActivityAt: t0, Spawn: &domain.Spawn{ParentBranch: "source"}, Preview: domain.Preview{Text: "latest"},
			PendingInputs: []domain.InputID{"one", "two"}, PendingQuestions: []domain.QuestionID{"question"},
			Runs: []domain.RunRecord{{Run: "previous"}, {Run: "latest"}},
		}
		cost := func() int {
			t.Helper()
			if err := h.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
				return h.s.Bind(tx).Entries.Put(ctx, entry)
			}); err != nil {
				t.Fatal(err)
			}
			var n int
			err := h.db.Read(t.Context(), func(_ context.Context, sn store.Snapshot) error {
				rows, err := h.s.SessionEntries(measuredSessionSnapshot{sn, query.Of(sn), &n}, app.SessionPage{Owner: entry.Owner, Branch: entry.Branch})
				if err != nil {
					return err
				}
				want := app.SessionEntry{Branch: "branch", Tree: "tree", Title: "line title", LastActivityAt: t0, Parent: "source", Preview: "latest", LatestRun: "latest", Pending: 2, Waiting: true, Pinned: true}
				if len(rows) != 1 || rows[0] != want {
					t.Fatalf("summary %+v; want %+v", rows, want)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		before := cost()
		label := strings.Repeat("history", 32)
		for i := range 2048 {
			entry.Turns = append(entry.Turns, domain.TurnMark{No: int64(i + 1), Title: label})
		}
		after := cost()
		if before == 0 || before != after {
			t.Fatalf("summary payload grew from %d to %d bytes", before, after)
		}
		t.Logf("scanned %d string bytes with 0 and 2048 turn marks", after)
	})
}
