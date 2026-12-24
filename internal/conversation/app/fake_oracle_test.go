package app_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

var convAt = time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)

// convClass names an error by the sentinel a caller can tell it by, so the
// fake and the SQL store are compared on what a caller can act on.
func convClass(err error) string {
	for _, c := range []struct {
		name string
		is   error
	}{
		{"seq-conflict", domain.ErrSeqConflict}, {"branch-deleted", domain.ErrBranchDeleted},
		{"tree-not-found", domain.ErrTreeNotFound}, {"tree-deleted", domain.ErrTreeDeleted},
		{"fork-point", domain.ErrForkPointInvalid}, {"meta-conflict", domain.ErrMetaVersionConflict},
		{"fork-race", app.ErrForkRace}, {"lease-held", app.ErrLeaseHeld},
		{"lease-lost", store.ErrLeaseLost}, {"version-conflict", store.ErrVersionConflict},
	} {
		if errors.Is(err, c.is) {
			return c.name
		}
	}
	if err != nil {
		return "error"
	}
	return "ok"
}

func convTS(t time.Time) string {
	if t.IsZero() {
		return "zero"
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func viewShow(v domain.WriteView) string {
	var b strings.Builder
	fmt.Fprintf(&b, "owner=%s tree=%s branch=%s kind=%s head=%d leaf=%s lastclosed=%v open=%v segment=%v deleted=%v",
		v.Owner, v.Tree, v.Branch, v.Kind, v.Head, v.Leaf, v.LastClosed, v.OpenCalls, v.Segment, v.Deleted)
	for _, p := range v.Path {
		fmt.Fprintf(&b, " path=%s@%d", p.Branch, p.UpTo)
	}
	return b.String()
}

func mapShow(m domain.TreeMap, epochs map[kernel.BranchID]int64) string {
	rows := make(map[kernel.BranchID]domain.MapRow, len(m.Rows))
	for b, r := range m.Rows { // the stores stamp write times; the shape is what is compared
		r.CreatedAt = time.Time{}
		r.LeafAt = time.Time{}
		r.DeletedAt = time.Time{}
		r.PurgeAt = time.Time{}
		rows[b] = r
	}
	return fmt.Sprintf("tree=%s root=%s rows=%+v epochs=%v", m.Tree, m.Root, rows, epochs)
}

func rawShow(rs []wire.RawEntry) string {
	var b strings.Builder
	for _, r := range rs {
		fmt.Fprintf(&b, "%v:%s ", r.Type, r.Body)
	}
	return b.String()
}

func logShow(es []domain.LogEntry) string {
	var b strings.Builder
	for _, e := range es {
		fmt.Fprintf(&b, "%d/%d@%s %s ", e.Seq, e.No, convTS(e.At), rawShow([]wire.RawEntry{e.Raw}))
	}
	return b.String()
}

func indexShow(ns []domain.IndexNode) string {
	slices.SortFunc(ns, func(a, b domain.IndexNode) int {
		return strings.Compare(string(a.Ref.Branch)+fmt.Sprint(a.Ref.Seq), string(b.Ref.Branch)+fmt.Sprint(b.Ref.Seq))
	})
	return fmt.Sprint(ns)
}

func pointShow(p app.NodePoint) string {
	return fmt.Sprintf("%s %v no=%d closed=%v", p.ID, p.Ref, p.No, p.Closed)
}

func committedShow(cs []wire.Committed) string {
	var b strings.Builder
	for _, c := range cs {
		fmt.Fprintf(&b, "%v closed=%v no=%d ", c.Ref, c.Closed, c.No)
	}
	return b.String()
}

func metaShow(m domain.BranchMeta) string {
	s := m.Snapshot()
	var title string
	if s.Title != nil {
		title = s.Title.Text + "/" + string(s.Title.Source)
	}
	return fmt.Sprintf("%s kind=%s title=%q pinned=%v pinnedat=%s deleted=%v v%d",
		s.Branch, s.Kind, title, s.Pinned, convTS(s.PinnedAt), s.Deleted, s.Version)
}

func treeShow(t domain.Tree) string {
	s := t.Snapshot()
	return fmt.Sprintf("%s owner=%s root=%s created=%s deleted=%v", s.ID, s.Owner, s.Root, convTS(s.CreatedAt), s.Deleted)
}

func receiptShow(r domain.ImportReceipt) string {
	return fmt.Sprintf("%s/%s/%s owner=%s tree=%s branch=%s nos=%v",
		r.Key.Source(), r.Key.Key(), r.Key.ContentHash(), r.Owner, r.Tree, r.Branch, r.Nos)
}

// convOp is one step of the oracle's script, run on a store's Repos in its
// own Tx. It returns what it saw; the facts published in the step are
// compared by the caller.
type convOp func(ctx context.Context, r app.Repos) (string, error)

// convScript is a seeded sequence of use-case calls and port reads over two
// trees: roots, a root fork, appends with a writer lease, branch and map
// reads, node lookups, number allocation, metas, an import receipt and its
// quota, and leases taken, released and asked for twice.
func convScript(seed uint64, n int) []convOp {
	rng := rand.New(rand.NewPCG(seed, 23))
	branches := []kernel.BranchID{"b1", "b2", "b3"}
	trees := map[kernel.BranchID]kernel.TreeID{"b1": "t1", "b2": "t2", "b3": "t1"}
	nodeID := func(b kernel.BranchID, i int) kernel.NodeID {
		return kernel.NodeID(fmt.Sprintf("s%d-%s-n%d", seed, b, i))
	}
	open := func(tree kernel.TreeID, root kernel.BranchID) convOp {
		return func(ctx context.Context, r app.Repos) (string, error) {
			return "open", app.NewOpenRoot().Do(ctx, r, "alice", tree, root, convAt)
		}
	}
	ops := []convOp{
		open("t1", "b1"),
		open("t2", "b2"),
		func(ctx context.Context, r app.Repos) (string, error) {
			_, _, err := app.NewForkBranch().Do(ctx, r, app.ForkInput{Owner: "alice", Parent: "b1", FromRoot: true,
				Kind: wire.BranchUser, Child: "b3", Time: convAt})
			return "fork", err
		},
	}
	for i := range n {
		switch rng.IntN(16) {
		case 0, 1, 2:
			b := branches[rng.IntN(len(branches))]
			count := 1 + rng.IntN(3)
			entries := make([]wire.Entry, count)
			for j := range entries {
				role := wire.RoleUser
				if j%2 == 1 || rng.IntN(2) == 0 {
					role = wire.RoleAssistant
				}
				entries[j] = wire.Node{ID: nodeID(b, i*4+j), Role: role, Parts: wire.Parts{wire.Text{Text: fmt.Sprintf("say %d %d", i, j)}}}
			}
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				ref, err := r.Leases().Acquire(ctx, kernel.WriterKey(b))
				if err != nil {
					return "acquire", err
				}
				v, err := r.Branches().WriteView(ctx, b)
				if err != nil {
					return "view", err
				}
				cs, head, err := app.NewAppendEntries().Do(ctx, r, b, v.Head, &ref, entries)
				if err != nil {
					return "append", err
				}
				rel := r.Leases().Release(ctx, ref)
				return fmt.Sprintf("append head=%d %s release=%s", head, committedShow(cs), convClass(rel)), nil
			})
		case 3:
			b := branches[rng.IntN(len(branches))]
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				v, err := r.Branches().WriteView(ctx, b)
				return "view " + viewShow(v), err
			})
		case 4:
			b := branches[rng.IntN(len(branches))]
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				m, epochs, err := r.Branches().Map(ctx, trees[b])
				return "map " + mapShow(m, epochs), err
			})
		case 5:
			b := branches[rng.IntN(len(branches))]
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				es, err := r.Branches().ReadLog(ctx, b, 1, 20)
				for i := range es {
					es[i].At = time.Time{}
				}
				return "readlog " + logShow(es), err
			})
		case 6:
			b := branches[rng.IntN(len(branches))]
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				rs, err := r.Branches().ReadRange(ctx, b, 1, 20)
				return "readrange " + rawShow(rs), err
			})
		case 7:
			tr := trees[branches[rng.IntN(len(branches))]]
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				ns, err := r.Branches().NodeIndex(ctx, tr)
				return "index " + indexShow(ns), err
			})
		case 8:
			b := branches[rng.IntN(len(branches))]
			id := nodeID(b, rng.IntN(n*4+1))
			no := int64(1 + rng.IntN(20))
			which := rng.IntN(3)
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				switch which {
				case 0:
					p, err := r.Branches().Point(ctx, id)
					return "point " + pointShow(p), err
				case 1:
					p, err := r.Branches().PointByNo(ctx, no)
					return "pointbyno " + pointShow(p), err
				default:
					ref, closed, err := r.Branches().ForkPoint(ctx, id)
					return fmt.Sprintf("forkpoint %v closed=%v", ref, closed), err
				}
			})
		case 9:
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				nos, err := r.Branches().NextNos(ctx, 3)
				if err != nil {
					return "nextnos", err
				}
				if err := r.Branches().ReserveNos(ctx, nos[1]+10); err != nil {
					return "reserve", err
				}
				more, err := r.Branches().NextNos(ctx, 1)
				return fmt.Sprintf("nos %v then %v", nos, more), err
			})
		case 10:
			tr := trees[branches[rng.IntN(len(branches))]]
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				t, err := r.Trees().Get(ctx, tr)
				count, cerr := r.Trees().Count(ctx)
				if err != nil {
					return "treeget", err
				}
				if cerr != nil {
					return "", cerr
				}
				return fmt.Sprintf("tree %s count=%d", treeShow(t), count), nil
			})
		case 11:
			b := branches[rng.IntN(len(branches))]
			branch := rng.IntN(3) == 0
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				var m domain.BranchMeta
				var err error
				if branch {
					m, err = r.Metas().Get(ctx, b)
				} else {
					m, err = r.Metas().Get(ctx, "missing")
				}
				if err != nil {
					return "metaget", err
				}
				if branch {
					next := m
					if _, err := next.SetTitle(domain.Title{Text: fmt.Sprintf("t-%d", i), Source: wire.TitleUser}); err != nil {
						return "settitle", err
					}
					fresh := convClass(r.Metas().Save(ctx, next))
					stale := convClass(r.Metas().Save(ctx, next))
					after, err := r.Metas().Get(ctx, b)
					return fmt.Sprintf("metasave fresh=%s stale=%s %s", fresh, stale, metaShow(after)), err
				}
				set, err := r.Metas().AutoTitle(ctx, b, domain.Title{Text: fmt.Sprintf("auto-%d", i), Source: wire.TitleAuto})
				after, gerr := r.Metas().Get(ctx, b)
				if err != nil {
					return "autotitle", err
				}
				if gerr != nil {
					return "", gerr
				}
				return fmt.Sprintf("autotitle set=%v %s", set, metaShow(after)), nil
			})
		case 12:
			key := fmt.Sprintf("k%d", rng.IntN(4))
			tr := trees[branches[rng.IntN(len(branches))]]
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				rc, found, err := r.Imports().Find(ctx, "alice", "src", key)
				if err != nil {
					return "find", err
				}
				inserted, err := r.Imports().Insert(ctx, domain.ImportReceipt{Key: domain.RestoreImportKey("src", key, "hash"+key),
					Owner: "alice", Tree: tr, Branch: "b1", Nos: []int64{1}})
				count, cerr := r.Imports().Count(ctx)
				if err != nil {
					return "insert", err
				}
				if cerr != nil {
					return "", cerr
				}
				return fmt.Sprintf("import found=%v %s inserted=%v count=%d", found, receiptShow(rc), inserted, count), nil
			})
		case 13:
			ok := rng.IntN(2) == 0
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				if ok {
					taken, err := r.Imports().Take(ctx, "alice", convAt, time.Minute, 2)
					return fmt.Sprintf("take %v", taken), err
				}
				taken, err := r.Imports().Take(ctx, "alice", convAt.Add(2*time.Minute), time.Minute, 1)
				return fmt.Sprintf("take %v", taken), err
			})
		case 14:
			kind := rng.IntN(3)
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				ref, err := r.Leases().Acquire(ctx, kernel.WriterKey("b1"))
				if err != nil {
					return "lease", err
				}
				switch kind {
				case 0:
					return "lease release=" + convClass(r.Leases().Release(ctx, ref)), nil
				case 1:
					return "lease forget=" + convClass(r.Leases().Forget(ctx, kernel.WriterKey("b1"))), nil
				default:
					_, held := r.Leases().Acquire(ctx, kernel.WriterKey("b1"))
					_ = r.Leases().Release(ctx, ref)
					return "lease again=" + convClass(held), nil
				}
			})
		default:
			b := branches[rng.IntN(len(branches))]
			if rng.IntN(4) == 0 {
				tr := trees[b]
				ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
					return "treemark", r.Trees().MarkDeleted(ctx, tr, convAt)
				})
			} else {
				ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
					return "branchmark", r.Branches().MarkDeleted(ctx, b, 0, convAt)
				})
			}
		}
	}
	return ops
}

// The in-memory store every conversation use case test runs on keeps the
// SQL store's contract: the same script of roots, forks, appends under a
// writer lease, branch, map, log and node-index reads, number allocation,
// meta reads and saves, an import receipt and its quota, and leases runs on
// both in its own Tx. Every step's answer and the facts it published are
// the same; write times are the store's own and are not compared.
func TestFakeStoresAnswerAsTheSQLStoreDo(t *testing.T) {
	t.Parallel()
	const n = 90
	matrix.Run(t, []store.Migrations{conversationdata.Migrations()}, func(t *testing.T, db store.DB) {
		st := conversationdata.New(db, wire.NewRegistry())
		do, fakeFacts := app.FakeRepos()
		// A writer lease needs its key registered on the process first; the
		// fake has no such register.
		for _, b := range []kernel.BranchID{"b1", "b2", "b3"} {
			_, done := db.Process().Hold(t.Context(), kernel.WriterKey(b))
			t.Cleanup(done)
		}
		for seed := range uint64(3) {
			for i, op := range convScript(seed, n) {
				var viaFake, viaSQL string
				beforeFake := len(fakeFacts())
				fe := do(t.Context(), func(r app.Repos) (err error) { viaFake, err = op(t.Context(), r); return err })
				var sink convSink
				se := db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) (err error) {
					viaSQL, err = op(ctx, st.Bind(tx, &sink))
					return err
				})
				if convClass(fe) != convClass(se) || (fe == nil && viaFake != viaSQL) {
					t.Fatalf("seed %d op %d:\nfake: %s (%v)\nsql:  %s (%v)", seed, i, viaFake, fe, viaSQL, se)
				}
				if se != nil {
					continue
				}
				if got := fmt.Sprintf("%+v", fakeFacts()[beforeFake:]); got != fmt.Sprintf("%+v", []wire.Fact(sink)) {
					t.Fatalf("seed %d op %d facts:\nfake: %s\nsql:  %s", seed, i, got, fmt.Sprintf("%+v", []wire.Fact(sink)))
				}
			}
		}
	})
}

// convSink keeps what the SQL store's writer publishes in its Tx.
type convSink []wire.Fact

func (s *convSink) Publish(_ context.Context, fs ...wire.Fact) error {
	*s = append(*s, fs...)
	return nil
}
