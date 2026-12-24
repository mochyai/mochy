package app_test

import (
	"context"
	"errors"
	"maps"
	"testing"

	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// tableRows is the row count of every table a run's transactions can
// write: the history, the executions and their streams, the inbox, the
// work, the environment and the activity. A failed transaction must
// roll back all of them together; a redone one must leave the rows of a
// clean one.
func tableRows(t *testing.T, db store.DB) map[string]int {
	t.Helper()
	counts := map[string]int{}
	err := db.Read(t.Context(), func(_ context.Context, snap store.Snapshot) error {
		for _, table := range []string{"conv_trees", "conv_branches", "conv_nodes", "conv_log", "environment_branches",
			"execution_executions", "execution_runs", "execution_stream", "execution_early_stops",
			"inbox_items", "inbox_questions", "work_items", "work_attempts",
			"activity_entries", "activity_trees", "activity_receipts"} {
			var n int
			if err := query.Of(snap).QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
				return err
			}
			counts[table] = n
		}
		// A transaction that changed the list bumps its tree's version once,
		// so the sum counts the activity writes a row count cannot.
		var v int
		if err := query.Of(snap).QueryRow("SELECT COALESCE(SUM(version), 0) FROM activity_trees").Scan(&v); err != nil {
			return err
		}
		counts["activity_tree_versions"] = v
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return counts
}

type admissionCall func(context.Context) (runapp.AdmitOutput, error)

func admissionCalls() map[string]func(*testing.T, *rig) admissionCall {
	return map[string]func(*testing.T, *rig) admissionCall{
		"new tree": func(t *testing.T, r *rig) admissionCall {
			return func(ctx context.Context) (runapp.AdmitOutput, error) {
				return r.admission().AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: rundomain.NewTree(), Key: "new", Message: text("next")})
			}
		},
		"fork": func(t *testing.T, r *rig) admissionCall {
			w := r.idle(t, "base")
			return func(ctx context.Context) (runapp.AdmitOutput, error) {
				return r.admission().AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: rundomain.ForkFromRoot(w.Tree), Key: "fork", Message: text("next")})
			}
		},
		"send": func(t *testing.T, r *rig) admissionCall {
			w := r.idle(t, "base")
			return func(ctx context.Context) (runapp.AdmitOutput, error) {
				return r.admission().Send(ctx, p1, runapp.SendInput{Branch: w.Branch, Key: "send", Message: text("next")})
			}
		},
		"queued send": func(t *testing.T, r *rig) admissionCall {
			out, _ := r.admitOn(t, "base")
			return func(ctx context.Context) (runapp.AdmitOutput, error) {
				return r.admission().Send(ctx, p1, runapp.SendInput{Branch: out.Branch, Key: "queued", Message: text("next")})
			}
		},
		"continue": func(t *testing.T, r *rig) admissionCall {
			w := r.failedTurn(t, "base")
			return func(ctx context.Context) (runapp.AdmitOutput, error) {
				return r.admission().ContinueRun(ctx, p1, w.Branch, "continue")
			}
		},
	}
}

// An admission that fails at any of its COMMITs leaves the rows it found,
// whichever COMMIT that is: were it to commit in two Txs, the first would
// stay behind when the second fails. Each run fails one COMMIT more and
// the next is the same admission after that rollback; the one past the
// last COMMIT admits.
func TestAdmitRollsBackWhole(t *testing.T) {
	t.Parallel()
	for name, prepare := range admissionCalls() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := &storetest.CommitFault{}
			matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
				call := prepare(t, newRig(t, newDepsAs(t, db, nil)))
				before := tableRows(t, db)
				fault := errors.New("admission commit refused")
				commits := f.EachCommit(t.Context(), fault, false, func(ctx context.Context, k int, reached func() bool) {
					_, err := call(ctx)
					if !reached() {
						if err != nil {
							t.Fatalf("admission past its last COMMIT: %v", err)
						}
						return
					}
					if !errors.Is(err, fault) {
						t.Fatalf("admission error at COMMIT %d: %v, want %v", k, err, fault)
					}
					if after := tableRows(t, db); !maps.Equal(after, before) {
						t.Fatalf("admission failed at COMMIT %d changed rows: before %v, after %v", k, before, after)
					}
				})
				if commits == 0 {
					t.Fatal("the admission reached no COMMIT")
				}
			}, matrix.Fault(f))
		})
	}
}
