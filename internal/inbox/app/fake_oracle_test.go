package app_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/inbox/app"
	inboxdata "github.com/mochyai/mochy/internal/inbox/data"
	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

var oracleAt = time.Date(2026, 10, 30, 9, 0, 0, 0, time.UTC)

// discardFacts drops what the SQL store's Repos publish: the oracle compares
// the stores' rows and answers, not the facts.
type discardFacts struct{}

func (discardFacts) Publish(context.Context, app.Fact) error { return nil }

// class names an error by the sentinel a caller can tell it by, so the
// fake and the SQL store are compared on what a caller can act on and not
// on the wording.
func class(err error) string {
	for _, c := range []struct {
		name string
		is   error
	}{
		{"conflict", store.ErrVersionConflict}, {"not-found", app.ErrNotFound},
		{"claimed", domain.ErrItemClaimed}, {"withdrawn", domain.ErrItemWithdrawn},
		{"not-claimable", domain.ErrNotClaimable}, {"not-promotable", domain.ErrNotPromotable},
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

// show is what the item holds except its Seq, which each store assigns
// from its own counter and only the order of which means anything.
func show(it domain.Item, ver int64) string {
	s := it.Snapshot()
	s.Seq = 0
	return fmt.Sprintf("%+v v%d", s, ver)
}

// ids is the items' ids in order, which is their Seq order.
func ids(vs []app.VersionedItem) string {
	var out []string
	for _, v := range vs {
		out = append(out, string(v.Item.ID())+fmt.Sprintf("@v%d", v.Version))
	}
	return strings.Join(out, ",")
}

// oracleOp is one operation of the oracle's script, run on a store's Repos
// in its own Tx. It returns what it saw for the trace.
type oracleOp func(ctx context.Context, r app.Repos) (string, error)

// oracleScript is a seeded sequence of operations over a few owners,
// branches and keys, so keys repeat across branches and kinds and every
// state of an item is reached.
func oracleScript(seed uint64, n int) []oracleOp {
	rng := rand.New(rand.NewPCG(seed, 7))
	owners, branches := []kernel.OwnerID{"o1", "o2"}, []kernel.BranchID{"b1", "b2", "b3"}
	keyID := func() domain.IdempotencyKey { return domain.IdempotencyKey(fmt.Sprintf("k%d", rng.IntN(8))) }
	itemID := func() domain.ItemID { return domain.ItemIDFor(owners[rng.IntN(len(owners))], keyID()) }
	var ops []oracleOp
	for range n {
		switch rng.IntN(9) {
		case 0, 1, 2:
			o, b, k, notice := owners[rng.IntN(2)], branches[rng.IntN(3)], keyID(), rng.IntN(3) == 0
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				kind, c := domain.Turn, domain.Content{Text: "hi " + string(k)}
				if notice {
					kind, c = domain.TaskNotice, domain.Content{Text: "done", Notice: domain.Notice{Source: "background_task:" + string(k), Status: "completed"}}
				}
				it, _, err := domain.NewItem(domain.ItemIDFor(o, k), b, o, kind, domain.Queued, c, k, oracleAt)
				if err != nil {
					return "", err
				}
				stored, inserted, err := r.Items.InsertIfAbsent(ctx, it.WithRequest([]byte(k), nil))
				return fmt.Sprintf("insert %s %v", show(stored, 0), inserted), err
			})
		case 3:
			id := itemID()
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				it, ver, err := r.Items.Get(ctx, id)
				return "get " + show(it, ver), err
			})
		case 4, 5:
			id, withdraw := itemID(), rng.IntN(2) == 0
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				it, ver, err := r.Items.Get(ctx, id)
				if err != nil {
					return "", err
				}
				switch {
				case withdraw:
					_, _, err = it.Withdraw()
				default:
					err = it.Claim("run1", domain.Admission)
				}
				if err != nil {
					return "", err
				}
				return "save", r.Items.Save(ctx, it, ver)
			})
		case 6:
			id := itemID()
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				it, ver, err := r.Items.Get(ctx, id)
				if err != nil {
					return "", err
				}
				if _, _, err = it.Promote(); err != nil {
					return "", err
				}
				return "save", r.Items.Save(ctx, it, ver+1) // a save on a stale version
			})
		case 7:
			b := branches[rng.IntN(3)]
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				all, err := r.Items.Pending(ctx, b)
				if err != nil {
					return "", err
				}
				turns, err := r.Items.PendingTurns(ctx, b)
				return fmt.Sprintf("pending %s; turns %s", ids(all), ids(turns)), err
			})
		default:
			bs := []kernel.BranchID{branches[rng.IntN(3)]}
			far := oracleAt.AddDate(100, 0, 0)
			purge := rng.IntN(2) == 0
			ops = append(ops, func(ctx context.Context, r app.Repos) (string, error) {
				if purge {
					n, err := r.Items.PurgeTerminal(ctx, far) // every settled item is older than this
					return fmt.Sprintf("purge %d", n), err
				}
				return "forget", r.Items.ForgetBranches(ctx, bs)
			})
		}
	}
	return ops
}

// The in-memory store every inbox use case test runs on gives the answers
// the SQL store gives: the same script of enqueues, reads, claims,
// withdrawals, promotions on a stale version, pending listings and purges
// runs on both, each operation in its own Tx, and the trace of what each
// returned (item fields, versions, the order of the pending lists, which
// sentinel an error is) is the same. Items that settled are purged by a
// time past all of them, since the SQL store stamps the end of an item with
// its own clock.
func TestFakeItemsAnswerAsTheSQLStoreDoes(t *testing.T) {
	t.Parallel()
	const n = 120
	matrix.Run(t, []store.Migrations{inboxdata.Migrations()}, func(t *testing.T, db store.DB) {
		st := inboxdata.New(db)
		fake := app.FakeRepos()
		seen := map[string]int{} // outcomes the script reached, so a script that stops reaching one is noticed
		for seed := range uint64(6) {
			for i, op := range oracleScript(seed, n) {
				var viaFake, viaSQL string
				fe := fake(t.Context(), func(r app.Repos) (err error) { viaFake, err = op(t.Context(), r); return err })
				se := db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) (err error) {
					viaSQL, err = op(ctx, st.Bind(tx, discardFacts{}))
					return err
				})
				if class(fe) != class(se) || (fe == nil && viaFake != viaSQL) {
					t.Fatalf("seed %d op %d:\nfake: %s (%v)\nsql:  %s (%v)", seed, i, viaFake, fe, viaSQL, se)
				}
				seen[class(fe)+" "+strings.Fields(viaFake + " -")[0]]++
			}
			// The scripts of the seeds share the stores; start each from none.
			if err := db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
				return st.Bind(tx, discardFacts{}).Items.ForgetBranches(ctx, []kernel.BranchID{"b1", "b2", "b3"})
			}); err != nil {
				t.Fatal(err)
			}
			if err := fake(t.Context(), func(r app.Repos) error {
				return r.Items.ForgetBranches(t.Context(), []kernel.BranchID{"b1", "b2", "b3"})
			}); err != nil {
				t.Fatal(err)
			}
		}
		for _, want := range []string{"conflict save", "claimed -", "withdrawn -", "not-promotable -", "not-found get",
			"ok insert", "ok save", "ok pending", "ok purge", "ok forget"} {
			if seen[want] == 0 {
				t.Errorf("the script never reached %q: the oracle no longer holds the fake to it (reached %v)", want, seen)
			}
		}
	})
}
