package app_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

var activityAt = time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func responderShow(r domain.Responder) string {
	return fmt.Sprintf("%s/%s/%s/%s", r.Agent, r.Mode, r.Model, r.Upstream)
}

func entryShow(e domain.Entry) string {
	var b strings.Builder
	fmt.Fprintf(&b, "owner=%s tree=%s branch=%s parent=%s origin=%s title=%q prev=%v pinned=%v preview=%q/%q created=%s activity=%s "+
		"fork=%s/%d forkno=%d head=%d own=%d maxno=%d vis=%d active=%q starting=%v pendq=%v pendi=%v ended=%d listed=%v "+
		"group=%q primary=%v linetitle=%q",
		e.Owner, e.Tree, e.Branch, e.Parent, e.Origin, e.Title, e.PreviousTitles, e.Pinned, e.Preview.Role, e.Preview.Text,
		ts(e.CreatedAt), ts(e.LastActivityAt), e.ForkAt.Branch, e.ForkAt.Seq, e.ForkNo, e.HeadSeq, e.OwnNodes,
		e.MaxNo, e.VisibleNo, e.ActiveRunID, startingShow(e.Starting), e.PendingQuestions, e.PendingInputs,
		e.LastEndedSeq, e.Listed, e.Group, e.Primary, e.LineTitle)
	if e.Spawn != nil {
		fmt.Fprintf(&b, " spawn=%+v", *e.Spawn)
	}
	for _, r := range e.Runs {
		fmt.Fprintf(&b, " run=%s/%s/%s/%s/%d/final=%d/stop=%v", r.Run, r.ClientRun, r.Status, ts(r.StartedAt),
			r.EndedNo, r.FinalNo, r.Stop)
	}
	for _, m := range e.Marks {
		fmt.Fprintf(&b, " mark=%d/%s", m.No, responderShow(m.Responder))
	}
	for _, m := range e.Inherited {
		fmt.Fprintf(&b, " inherited=%d/%s", m.No, responderShow(m.Responder))
	}
	for _, s := range e.Spans {
		fmt.Fprintf(&b, " span=%d..%d", s.From, s.To)
	}
	for _, t := range e.Turns {
		fmt.Fprintf(&b, " turn=%d/%q/%s", t.No, t.Title, t.Source)
	}
	return b.String()
}

func startingShow(s *domain.RunStarted) string {
	if s == nil {
		return "nil"
	}
	return fmt.Sprintf("%s/%s/%s/%s", s.Branch, s.Run, s.ClientRun, ts(s.At))
}

func runViewShow(v *domain.RunView) string {
	if v == nil {
		return "nil"
	}
	return fmt.Sprintf("%s/%s/%s/final=%d/stop=%v", v.Run, v.ClientRun, v.Status, v.FinalNo, v.Stop)
}

func listItemShow(it domain.ListItem) string {
	var b strings.Builder
	b.WriteString(entryShow(it.Entry))
	fmt.Fprintf(&b, " manual=%v unread=%v path=%d latest=%s active=%s", it.ManualUnread, it.Unread, it.PathEnd,
		runViewShow(it.LatestRun), runViewShow(it.ActiveRun))
	for _, r := range it.Responders {
		fmt.Fprintf(&b, " responder=%s", responderShow(r))
	}
	for _, r := range it.UnreadRuns {
		fmt.Fprintf(&b, " unreadrun=%s/%s/%s/%d", r.Run, r.ClientRun, r.Status, r.FinalNo)
	}
	return b.String()
}

func mustEncodeCursor(t *testing.T, c *domain.TreeCursor) string {
	t.Helper()
	s, err := app.EncodeCursor(c)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func snapshotShow(s domain.Snapshot) string {
	var b strings.Builder
	for _, v := range s.Trees {
		fmt.Fprintf(&b, "tree=%s v=%d deleted=%v\n", v.Tree, v.Version, v.Deleted)
		for _, it := range v.Items {
			fmt.Fprintf(&b, "  %s\n", listItemShow(it))
		}
	}
	return b.String()
}

func entriesShow(es []domain.Entry) string {
	var rows []string
	for _, e := range es {
		rows = append(rows, entryShow(e))
	}
	slices.Sort(rows)
	return strings.Join(rows, "\n")
}

func itemsShow(its []domain.ListItem) string {
	var rows []string
	for _, it := range its {
		rows = append(rows, listItemShow(it))
	}
	slices.Sort(rows)
	return strings.Join(rows, "\n")
}

// activityClass names an error by the sentinel a caller can act on, so the
// fake and the SQL store are compared on what a caller can tell apart.
func activityClass(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, domain.ErrVersionConflict):
		return "conflict"
	}
	return "error"
}

// activityOp is one step of the oracle's script, run on a store's Repos in
// its own Tx. It returns what it saw; the All list is compared separately.
type activityOp func(ctx context.Context, r app.Repos) (string, error)

// activityScript is a seeded sequence of folds and reads over two trees and
// four branches: forks (one delegated), messages, titles, pins, tasks, runs,
// questions, inbox items, a delete, and receipt marks whose saves lose a
// version race. Reads see the state the folds before them built.
func activityScript(seed uint64, n int) ([]activityOp, []kernel.TreeID) {
	rng := rand.New(rand.NewPCG(seed, 19))
	prefix := fmt.Sprintf("s%d-", seed)
	trees := []kernel.TreeID{kernel.TreeID(prefix + "t1"), kernel.TreeID(prefix + "t2")}
	branches := []kernel.BranchID{kernel.BranchID(prefix + "b1"), kernel.BranchID(prefix + "b2"),
		kernel.BranchID(prefix + "b3"), kernel.BranchID(prefix + "b4")}
	tick := 0
	at := func() time.Time {
		tick++
		return activityAt.Add(time.Duration(tick) * time.Second)
	}
	head := map[kernel.BranchID]kernel.Seq{}
	node := map[kernel.BranchID]int64{}
	fork := func(b, parent kernel.BranchID, tr kernel.TreeID, origin domain.Origin, spawn *domain.Spawn) activityOp {
		f := domain.BranchForked{Branch: b, Owner: "alice", Tree: tr, Parent: parent, Origin: origin, Spawn: spawn, At: at()}
		if parent != "" {
			f.ForkAt = wire.NodeRef{Branch: parent, Seq: head[parent]}
		}
		return func(ctx context.Context, r app.Repos) (string, error) {
			return "fork", app.NewApply().Do(ctx, r, []domain.Fact{f})
		}
	}
	ops := []activityOp{
		fork(branches[0], "", trees[0], domain.OriginUser, nil),
		fork(branches[2], "", trees[1], domain.OriginUser, nil),
		fork(branches[1], branches[0], trees[0], domain.OriginUser, nil),
		fork(branches[3], branches[0], trees[0], domain.OriginDelegation, &domain.Spawn{ParentTree: trees[0],
			ParentBranch: branches[0], RootTree: trees[0], Depth: 1, ToolCall: "call", AgentID: "a", AgentName: "helper", Task: "do it"}),
	}
	type runRef struct {
		branch kernel.BranchID
		run    kernel.RunID
	}
	var runs []runRef
	for i := range n {
		b := branches[rng.IntN(len(branches))]
		switch rng.IntN(14) {
		case 0, 1, 2:
			head[b]++
			node[b]++
			role := wire.RoleUser
			var resp *wire.Responder
			if rng.IntN(2) == 0 {
				role = wire.RoleAssistant
				resp = &wire.Responder{Agent: "chat", Mode: "agent", Model: "m", Upstream: "u"}
			}
			f := domain.MessageCommitted{Branch: b, Head: head[b], At: at(), Nodes: []wire.CommittedNode{{
				Node: kernel.NodeID(fmt.Sprintf("n-%d-%d", seed, i)), No: node[b], Role: role, Run: "r",
				Visible: rng.IntN(4) != 0, Preview: fmt.Sprintf("text %d", i), Responder: resp, Turn: role == wire.RoleUser && rng.IntN(3) == 0}}}
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				return "message", app.NewApply().Do(ctx, r, []domain.Fact{f})
			})
		case 3:
			f := domain.TitleSet{Branch: b, Title: fmt.Sprintf("title %d", i)}
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				return "title", app.NewApply().Do(ctx, r, []domain.Fact{f})
			})
		case 4:
			f := domain.PinSet{Branch: b, Pinned: rng.IntN(2) == 0}
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				return "pin", app.NewApply().Do(ctx, r, []domain.Fact{f})
			})
		case 5:
			f := domain.TaskChanged{Branch: b}
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				return "task", app.NewApply().Do(ctx, r, []domain.Fact{f})
			})
		case 6:
			run := kernel.RunID(fmt.Sprintf("run-%d-%d", seed, i))
			runs = append(runs, runRef{b, run})
			f := domain.RunStarted{Branch: b, Run: run, ClientRun: string(run), At: at()}
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				return "runstart", app.NewApply().Do(ctx, r, []domain.Fact{f})
			})
		case 7:
			var ref runRef
			if len(runs) > 0 {
				ref = runs[rng.IntN(len(runs))]
			} else {
				ref = runRef{b, "never-started"}
			}
			outcome := []domain.RunOutcome{domain.OutcomeCompleted, domain.OutcomeFailed, domain.OutcomeCancelled}[rng.IntN(3)]
			f := domain.RunEnded{Branch: ref.branch, Run: ref.run, Outcome: outcome}
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				return "runend", app.NewApply().Do(ctx, r, []domain.Fact{f})
			})
		case 8:
			q := domain.QuestionID(fmt.Sprintf("q-%d-%d", seed, i))
			ask := domain.QuestionAsked{Question: q, RootRun: "rr", RootBranch: b}
			settle := domain.QuestionSettled{Question: q, RootBranch: b}
			asks := rng.IntN(2) == 0
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				if asks {
					return "question", app.NewApply().Do(ctx, r, []domain.Fact{ask})
				}
				return "question", app.NewApply().Do(ctx, r, []domain.Fact{settle})
			})
		case 9:
			item := domain.InputID(fmt.Sprintf("in-%d-%d", seed, i))
			switch rng.IntN(2) {
			case 0:
				f := domain.InboxPending{Branch: b, Item: item}
				ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
					return "inbox", app.NewApply().Do(ctx, r, []domain.Fact{f})
				})
			default:
				f := domain.InboxSettled{Branch: b, Item: item, Run: "r"}
				ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
					return "inbox", app.NewApply().Do(ctx, r, []domain.Fact{f})
				})
			}
		case 10:
			f := domain.BranchDeleted{Branch: b}
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				return "delete", app.NewApply().Do(ctx, r, []domain.Fact{f})
			})
		case 11:
			switch rng.IntN(3) {
			case 0:
				ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
					e, found, err := r.Entries.Get(ctx, b)
					return fmt.Sprintf("entryget found=%v %s", found, entryShow(e)), err
				})
			case 1:
				tr := trees[rng.IntN(len(trees))]
				ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
					es, err := r.Entries.ListByTree(ctx, tr)
					return "entries " + entriesShow(es), err
				})
			default:
				ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
					return "remove", r.Entries.Remove(ctx, "alice", b)
				})
			}
		case 12:
			switch rng.IntN(4) {
			case 0:
				ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
					rc, rev, err := r.Receipts.Get(ctx, "alice", b)
					return fmt.Sprintf("receipt %+v rev=%d", rc.Snapshot(), rev), err
				})
			case 1:
				upTo := kernel.Seq(rng.IntN(6))
				ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
					rc, rev, err := r.Receipts.Get(ctx, "alice", b)
					if err != nil {
						return "", err
					}
					next, _ := rc.MarkRead(upTo)
					fresh := activityClass(r.Receipts.Save(ctx, next, rev))
					stale := activityClass(r.Receipts.Save(ctx, next, rev))
					return fmt.Sprintf("markread fresh=%s stale=%s %+v", fresh, stale, next.Snapshot()), nil
				})
			case 2:
				ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
					rc, rev, err := r.Receipts.Get(ctx, "alice", b)
					if err != nil {
						return "", err
					}
					next, _ := rc.MarkUnread()
					return fmt.Sprintf("markunread %s %+v", activityClass(r.Receipts.Save(ctx, next, rev)), next.Snapshot()), nil
				})
			default:
				upTo := kernel.Seq(rng.IntN(6))
				ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
					rc, rev, err := r.Receipts.Get(ctx, "alice", b)
					if err != nil {
						return "", err
					}
					next, _ := rc.Ack(upTo)
					return fmt.Sprintf("ack %s %+v", activityClass(r.Receipts.Save(ctx, next, rev)), next.Snapshot()), nil
				})
			}
		default:
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				return "noop", nil
			})
		}
	}
	return ops, trees
}

// The in-memory store every activity use case test runs on stores and
// answers what the SQL store does: the same script of forks, messages,
// titles, pins, tasks, runs, questions, inbox items, deletes and receipt
// marks runs on both in its own Tx, and after every step both ListViews —
// the whole list, the tree views, the stamps and the search — and the
// direct entry and receipt reads say the same thing, item for item and in
// the same order.
func TestFakeActivityStoresAnswerAsTheSQLStoreDo(t *testing.T) {
	t.Parallel()
	const n = 120
	matrix.Run(t, []store.Migrations{activitydata.Migrations()}, func(t *testing.T, db store.DB) {
		st := activitydata.New(db)
		do, view := app.FakeRepos()
		for seed := range uint64(4) {
			ops, trees := activityScript(seed, n)
			for i, op := range ops {
				var viaFake, viaSQL string
				fe := do(t.Context(), func(r app.Repos) (err error) { viaFake, err = op(t.Context(), r); return err })
				se := db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) (err error) {
					viaSQL, err = op(ctx, st.Bind(tx))
					return err
				})
				if activityClass(fe) != activityClass(se) || (fe == nil && viaFake != viaSQL) {
					t.Fatalf("seed %d op %d:\nfake: %s (%v)\nsql:  %s (%v)", seed, i, viaFake, fe, viaSQL, se)
				}
				fs, ferr := view.All(t.Context(), "alice")
				ss, serr := st.All(t.Context(), "alice")
				if (ferr == nil) != (serr == nil) || snapshotShow(fs) != snapshotShow(ss) {
					t.Fatalf("seed %d op %d list:\nfake: %s (%v)\nsql:  %s (%v)", seed, i,
						snapshotShow(fs), ferr, snapshotShow(ss), serr)
				}
				if i%7 == 0 { // the other reads, spread through the script
					fviews, ferr := view.Trees(t.Context(), "alice", trees)
					sviews, serr := st.Trees(t.Context(), "alice", trees)
					if (ferr == nil) != (serr == nil) || snapshotShow(domain.Snapshot{Trees: fviews}) !=
						snapshotShow(domain.Snapshot{Trees: sviews}) {
						t.Fatalf("seed %d op %d trees:\nfake: %+v (%v)\nsql:  %+v (%v)", seed, i, fviews, ferr, sviews, serr)
					}
					fstamps, _ := view.Stamps(t.Context(), "alice")
					sstamps, _ := st.Stamps(t.Context(), "alice")
					slices.SortFunc(fstamps, func(a, b domain.TreeStamp) int { return cmp.Compare(a.Tree, b.Tree) })
					slices.SortFunc(sstamps, func(a, b domain.TreeStamp) int { return cmp.Compare(a.Tree, b.Tree) })
					if !slices.Equal(fstamps, sstamps) {
						t.Fatalf("seed %d op %d stamps: fake %+v sql %+v", seed, i, fstamps, sstamps)
					}
					fits, _ := view.Search(t.Context(), "alice", "title", 1)
					sits, _ := st.Search(t.Context(), "alice", "title", 1)
					if itemsShow(fits) != itemsShow(sits) {
						t.Fatalf("seed %d op %d search:\nfake: %s\nsql:  %s", seed, i, itemsShow(fits), itemsShow(sits))
					}
					var fcur, scur *domain.TreeCursor
					for {
						fp, fperr := view.Page(t.Context(), "alice", fcur, 2)
						sp, sperr := st.Page(t.Context(), "alice", scur, 2)
						fnext, snext := mustEncodeCursor(t, fp.NextCursor), mustEncodeCursor(t, sp.NextCursor)
						if (fperr == nil) != (sperr == nil) || snapshotShow(fp) != snapshotShow(sp) || fnext != snext {
							t.Fatalf("seed %d op %d page:\nfake: %s next=%q (%v)\nsql:  %s next=%q (%v)",
								seed, i, snapshotShow(fp), fnext, fperr, snapshotShow(sp), snext, sperr)
						}
						if fp.NextCursor == nil {
							break
						}
						fcur, scur = fp.NextCursor, sp.NextCursor
					}
				}
			}
		}
	})
}
