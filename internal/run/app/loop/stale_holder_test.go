package loop_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/msg/wire"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/tool"
)

// dump is every row a loop write can touch, one line per row, sorted: the
// history, the stream, executions, inbox items and questions, work items.
func dump(t *testing.T, d fx) []string {
	t.Helper()
	tables := []struct{ table, columns, order string }{
		{"conv_log", "key, seq", "key, seq"},
		{"conv_nodes", "id, branch, seq, closed", "id"},
		{"execution_stream", "key, seq", "key, seq"},
		{"execution_executions", "id, state, delivery, cancel_reason", "id"},
		{"inbox_items", "id, state, claimed_by", "id"},
		{"inbox_questions", "id", "id"},
		{"work_items", "id, state, wait_gen", "id"},
	}
	var out []string
	err := d.DB.Read(ctx, func(_ context.Context, s store.Snapshot) error {
		for _, tb := range tables {
			cols := strings.Split(tb.columns, ", ")
			for i, c := range cols {
				cols[i] = "CAST(" + c + " AS TEXT)"
			}
			rows, err := query.Of(s).Query(fmt.Sprintf("SELECT %s FROM %s ORDER BY %s", strings.Join(cols, " || '|' || "), tb.table, tb.order))
			if err != nil {
				return err
			}
			for rows.Next() {
				var line string
				if err := rows.Scan(&line); err != nil {
					rows.Close()
					return err
				}
				out = append(out, tb.table+" "+line)
			}
			if err := errors.Join(rows.Err(), rows.Close()); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// staleCall is a write of a holder whose writer key is its to lose.
type staleCall func() error

// A holder whose writer key another process took over is refused on every
// write path, and the refused write leaves no row behind: not a node, a
// chunk, an execution, a claim, a question or a work item. The same call
// under the live lease succeeds, so the refusal is the fence's and not the
// setup's.
func TestStaleHolderWritesNothing(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		// prep readies the write on d and returns the call under test.
		prep func(t *testing.T, d fx) (loopapp.Write, staleCall)
	}{
		{"open stream", func(t *testing.T, d fx) (loopapp.Write, staleCall) {
			w := write(t, d, "1")
			return w, func() error { _, err := writes(d).OpenStream(ctx, w, 1, loopapp.Resume{}); return err }
		}},
		{"commit round", func(t *testing.T, d fx) (loopapp.Write, staleCall) {
			w := write(t, d, "1")
			open(t, d, w)
			return w, func() error { _, err := writes(d).CommitRound(ctx, w, assistant(w, "a1")); return err }
		}},
		{"claim inputs", func(t *testing.T, d fx) (loopapp.Write, staleCall) {
			w := write(t, d, "1")
			open(t, d, w)
			p := loopdomain.ClaimPlan{Items: []loopdomain.InputItem{queued(t, d, w, "k-q", "later")}}
			return w, func() error { _, err := writes(d).ClaimInputs(ctx, w, p, nil, nil); return err }
		}},
		{"record results", func(t *testing.T, d fx) (loopapp.Write, staleCall) {
			w := write(t, d, "1")
			rs := adopted(t, d, &w, 1)
			rs[0].Effect, rs[0].Node = loopapp.EffectEnd, result(w, rs[0], "done", false)
			return w, func() error { _, err := writes(d).RecordResults(ctx, w, rs); return err }
		}},
		{"record a question", func(t *testing.T, d fx) (loopapp.Write, staleCall) {
			w := write(t, d, "1")
			rs := adopted(t, d, &w, 1)
			rs[0].Effect, rs[0].Approval = loopapp.EffectAsk, "m1"
			return w, func() error { _, err := writes(d).RecordResults(ctx, w, rs); return err }
		}},
		{"record a background hand-off", func(t *testing.T, d fx) (loopapp.Write, staleCall) {
			w := write(t, d, "1")
			rs := adopted(t, d, &w, 1)
			rs[0].Effect, rs[0].Node = loopapp.EffectBackground, result(w, rs[0], "background", false)
			rs[0].Deferred = &tool.Deferred{Kind: tool.DeferBackground, Exec: rs[0].Exec, Pos: rs[0].Key.Pos(), Handle: []byte("h1")}
			return w, func() error { _, err := writes(d).RecordResults(ctx, w, rs); return err }
		}},
		{"adopt executions", func(t *testing.T, d fx) (loopapp.Write, staleCall) {
			w := write(t, d, "1")
			round(t, d, &w)
			starts := []loopapp.ExecStart{execCall(w, 0), execCall(w, 1)}
			return w, func() error { _, err := writes(d).AdoptExecs(ctx, w, starts); return err }
		}},
		{"flush stream", func(t *testing.T, d fx) (loopapp.Write, staleCall) {
			w := write(t, d, "1")
			open(t, d, w)
			writes(d).Emit(w.Ref, runevent.NewTextMessageContent("m", "shown"))
			return w, func() error { return writes(d).FlushStream(ctx, w) }
		}},
		{"commit segment", func(t *testing.T, d fx) (loopapp.Write, staleCall) {
			w := answered(t, d, "1")
			h, err := d.Stores.Conversation.ReadMessages(ctx, w.Branch)
			if err != nil || len(h.View.Entries) < 2 {
				t.Fatalf("history %+v, %v", h.View.Entries, err)
			}
			seg, keep := wire.Segment{UpTo: h.View.Entries[0].Ref, Summary: "sum"}, h.View.Entries[1].Entry.(wire.Node).ID
			return w, func() error { _, _, err := writes(d).CommitSegment(ctx, w, seg, keep); return err }
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			t.Run("live holder", func(t *testing.T) {
				t.Parallel()
				both(t, func(t *testing.T, d fx) {
					_, call := c.prep(t, d)
					if err := call(); err != nil {
						t.Fatalf("under the live lease: %v", err)
					}
				})
			})
			t.Run("stale holder", func(t *testing.T) {
				t.Parallel()
				both(t, func(t *testing.T, d fx) {
					w, call := c.prep(t, d)
					steal(t, d, w.Ref.Lease.Key, "next")
					before := dump(t, d)
					if err := call(); !errors.Is(err, loopapp.ErrFenced) {
						t.Fatalf("after the takeover: %v, want ErrFenced", err)
					}
					if after := dump(t, d); !slices.Equal(before, after) {
						t.Fatalf("a refused write changed rows:\n%s", diffLines(before, after))
					}
				})
			})
		})
	}
}

// diffLines lists the lines only in a ("-") and only in b ("+").
func diffLines(a, b []string) string {
	var out []string
	for _, l := range a {
		if !slices.Contains(b, l) {
			out = append(out, "- "+l)
		}
	}
	for _, l := range b {
		if !slices.Contains(a, l) {
			out = append(out, "+ "+l)
		}
	}
	return strings.Join(out, "\n")
}
