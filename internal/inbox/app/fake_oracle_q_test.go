package app_test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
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

var oracleChoices = []domain.Prompt{{Text: "pick", Options: []domain.Option{{Label: "a"}, {Label: "b"}}}}

// questionShow is what a caller can see of a question: its identity, its
// spec's fields, the clock and the version. Intent is rendered by kind and
// subject, since a round trip through the store's JSON column may not keep
// a nil and an empty slice apart.
func questionShow(q domain.Question, ver int64) string {
	s := q.Snapshot()
	return fmt.Sprintf("%s owner=%s b=%s rb=%s run=%s rr=%s call=%s wire=%s kind=%s subj=%s asked=%s away=%s eng=%v v%d",
		s.ID, s.Spec.Owner, s.Spec.Branch, s.Spec.RootBranch, s.Spec.Run, s.Spec.RootRun,
		s.Spec.ToolCallID, s.Spec.WireCall, q.Kind(), q.Subject(),
		s.AskedAt.UTC().Format(time.RFC3339), s.AwayFrom.UTC().Format(time.RFC3339), s.Engaged, ver)
}

// questionList is the listing's rows in the order the store returned them.
func questionList(vs []app.VersionedQuestion) string {
	var out []string
	for _, v := range vs {
		out = append(out, fmt.Sprintf("%s@v%d", v.Question.ID(), v.Version))
	}
	return strings.Join(out, ",")
}

// presenceShow is what a caller can read of one key's presence. The fake
// keeps leases in a map and the SQL store reads rows in no stated order, so
// only the lease of a named client and the watched-until instant are
// comparable.
func presenceShow(p domain.Presence) string {
	var b strings.Builder
	fmt.Fprintf(&b, "until=%s", p.WatchedUntil().UTC().Format(time.RFC3339))
	for _, c := range []string{"c0", "c1", "c2"} {
		l := p.Lease(c)
		fmt.Fprintf(&b, " %s=%d/%s", c, l.Seq, l.Until.UTC().Format(time.RFC3339))
	}
	return b.String()
}

// questionScript is a seeded sequence of ops on the question and presence
// ports. It opens with a sub-agent question whose root branch is another's,
// so a later ForgetBranches of the root branch has a sub-agent row to take.
// Calls repeat, so an insert meets the unique (run, tool call) pair and a
// get by id and by call meet rows written by earlier ops.
func questionScript(seed uint64, n int) []oracleOp {
	rng := rand.New(rand.NewPCG(seed, 13))
	owners := []kernel.OwnerID{"o1", "o2"}
	branches := []kernel.BranchID{"b1", "b2", "b3"}
	runs := []kernel.RunID{"r1", "r2"}
	tick := 0
	at := func() time.Time {
		tick++
		return oracleAt.Add(time.Duration(tick) * time.Second)
	}
	call := func() string { return fmt.Sprintf("c%d", rng.IntN(6)) }
	pick := func() (kernel.OwnerID, kernel.BranchID, kernel.BranchID, kernel.RunID, kernel.RunID) {
		o, b, r := owners[rng.IntN(2)], branches[rng.IntN(3)], runs[rng.IntN(2)]
		if rng.IntN(3) == 0 { // a sub-agent's question: its root branch and run are another's
			return o, "b3", "b1", "r2", "r1"
		}
		return o, b, b, r, r
	}
	spec := func(o kernel.OwnerID, b, rb kernel.BranchID, r, rr kernel.RunID, c string) domain.AskSpec {
		s := domain.AskSpec{Owner: o, Branch: b, RootBranch: rb, Run: r, RootRun: rr, ToolCallID: c,
			Policy: domain.AwayPolicy{AwayTimeout: time.Minute},
			Intent: domain.AskIntent{Kind: domain.KindQuestion, Prompts: oracleChoices}}
		if rng.IntN(2) == 0 {
			s.WireCall = "w" + c
		}
		if rng.IntN(3) == 0 {
			s.Intent = domain.AskIntent{Kind: domain.KindApproval,
				Subject: &domain.ApprovalSubject{Kind: domain.MountMachine, Target: "machine-" + c}}
		}
		return s
	}
	ask := func(o kernel.OwnerID, b, rb kernel.BranchID, r, rr kernel.RunID, c string) oracleOp {
		s := spec(o, b, rb, r, rr, c)
		when := at()
		return func(ctx context.Context, rs app.Repos) (string, error) {
			q, _, err := domain.Ask(domain.QuestionIDFor(r, c), s,
				domain.NewPresence(domain.PresenceKey{Owner: o, RootRun: rr}), when)
			if err != nil {
				return "", err
			}
			stored, inserted, err := rs.Questions.InsertIfAbsent(ctx, q)
			return fmt.Sprintf("insert %v %s", inserted, questionShow(stored, 0)), err
		}
	}
	// The sub-agent question first: a ForgetBranches of b1 below must take
	// the rows asked under it, not only those asked on it.
	ops := []oracleOp{ask("o1", "b3", "b1", "r2", "r1", "subcall")}
	for range n {
		switch rng.IntN(12) {
		case 0, 1, 2:
			o, b, rb, r, rr := pick()
			ops = append(ops, ask(o, b, rb, r, rr, call()))
		case 3:
			r, c := runs[rng.IntN(2)], call()
			ops = append(ops, func(ctx context.Context, rs app.Repos) (string, error) {
				q, ver, err := rs.Questions.Get(ctx, domain.QuestionIDFor(r, c))
				return fmt.Sprintf("get %s", questionShow(q, ver)), err
			})
		case 4:
			r, c := runs[rng.IntN(2)], call()
			ops = append(ops, func(ctx context.Context, rs app.Repos) (string, error) {
				q, ver, err := rs.Questions.GetByCall(ctx, r, c)
				return fmt.Sprintf("getbycall %s", questionShow(q, ver)), err
			})
		case 5:
			_, _, _, r, _ := pick()
			c := call()
			ops = append(ops, func(ctx context.Context, rs app.Repos) (string, error) {
				q, ver, err := rs.Questions.Get(ctx, domain.QuestionIDFor(r, c))
				if err != nil {
					return "", err
				}
				s := q.Snapshot()
				s.AwayFrom = s.AwayFrom.Add(time.Minute)
				s.Engaged = !s.Engaged
				next, err := domain.RestoreQuestion(s)
				if err != nil {
					return "", err
				}
				fresh := class(rs.Questions.Save(ctx, next, ver))
				stale := class(rs.Questions.Save(ctx, next, ver)) // the second save is one version behind
				return fmt.Sprintf("save fresh=%s stale=%s %s", fresh, stale, questionShow(next, ver+1)), nil
			})
		case 6:
			b := branches[rng.IntN(3)]
			ops = append(ops, func(ctx context.Context, rs app.Repos) (string, error) {
				vs, err := rs.Questions.ByBranch(ctx, b)
				return "bybranch " + questionList(vs), err
			})
		case 7:
			r := runs[rng.IntN(2)]
			ops = append(ops, func(ctx context.Context, rs app.Repos) (string, error) {
				vs, err := rs.Questions.ByRun(ctx, r)
				return "byrun " + questionList(vs), err
			})
		case 8:
			o, rr := owners[rng.IntN(2)], runs[rng.IntN(2)]
			ops = append(ops, func(ctx context.Context, rs app.Repos) (string, error) {
				vs, err := rs.Questions.ByRootRun(ctx, o, rr)
				return "byrootrun " + questionList(vs), err
			})
		case 9:
			a, ar, ac := runs[rng.IntN(2)], runs[rng.IntN(2)], call()
			b := call()
			ids := []domain.QuestionID{domain.QuestionIDFor(a, ac), domain.QuestionIDFor(ar, b)}
			if rng.IntN(4) == 0 {
				ids = nil
			}
			ops = append(ops, func(ctx context.Context, rs app.Repos) (string, error) {
				vs, err := rs.Questions.ByIDs(ctx, ids)
				return "byids " + questionList(vs), err
			})
		case 10:
			b, w := branches[rng.IntN(3)], "w"+call()
			ops = append(ops, func(ctx context.Context, rs app.Repos) (string, error) {
				vs, err := rs.Questions.ByWireCall(ctx, b, w)
				return "bywire " + questionList(vs), err
			})
		case 11:
			o, b := owners[rng.IntN(2)], branches[rng.IntN(3)]
			c := call()
			subject := "machine-" + c
			ops = append(ops, func(ctx context.Context, rs app.Repos) (string, error) {
				vs, err := rs.Questions.Approvals(ctx, o, b, subject)
				return "approvals " + questionList(vs), err
			})
		}
	}
	// The root branch's forget comes last, when rows asked both on b1 and
	// under it exist: the port takes both.
	ops = append(ops, func(ctx context.Context, rs app.Repos) (string, error) {
		return "forget", rs.Questions.ForgetBranches(ctx, []kernel.BranchID{"b1"})
	})
	for range n / 3 {
		switch rng.IntN(4) {
		case 0, 1:
			k := domain.PresenceKey{Owner: owners[rng.IntN(2)], RootRun: runs[rng.IntN(2)]}
			l := domain.Lease{Client: []string{"c0", "c1", "c2"}[rng.IntN(3)], Seq: int64(rng.IntN(4)),
				Until: oracleAt.Add(time.Duration(rng.IntN(60)) * time.Second)}
			ops = append(ops, func(ctx context.Context, rs app.Repos) (string, error) {
				return fmt.Sprintf("put %s", l.Client), rs.Presence.Put(ctx, k, l)
			})
		case 2:
			k := domain.PresenceKey{Owner: owners[rng.IntN(2)], RootRun: runs[rng.IntN(2)]}
			ops = append(ops, func(ctx context.Context, rs app.Repos) (string, error) {
				p, err := rs.Presence.Get(ctx, k.Owner, k.RootRun)
				return "getpresence " + presenceShow(p), err
			})
		default:
			before := oracleAt.Add(time.Duration(rng.IntN(60)) * time.Second)
			ops = append(ops, func(ctx context.Context, rs app.Repos) (string, error) {
				n, err := rs.Presence.PurgeExpired(ctx, before)
				return fmt.Sprintf("purge %d", n), err
			})
		}
	}
	return ops
}

// The in-memory store every inbox use case test runs on answers the
// question and presence ports as the SQL store does: the same script of
// asks (root and sub-agent), reads by id, by call and by listing, saves on
// a fresh and a stale version, approvals, a root branch's forget, and
// client leases of every seq, including 0, answered and purged, runs on
// both, each op in its own Tx. The trace of what each returned — the rows
// and their versions, the order of every listing, and which sentinel an
// error is — is the same.
func TestFakeQuestionsAndPresenceAnswerAsTheSQLStoreDo(t *testing.T) {
	t.Parallel()
	const n = 120
	matrix.Run(t, []store.Migrations{inboxdata.Migrations()}, func(t *testing.T, db store.DB) {
		st := inboxdata.New(db)
		fake := app.FakeRepos()
		seen := map[string]bool{} // outcomes the script reached, so a script that stops reaching one is noticed
		for seed := range uint64(6) {
			for i, op := range questionScript(seed, n) {
				var viaFake, viaSQL string
				fe := fake(t.Context(), func(r app.Repos) (err error) { viaFake, err = op(t.Context(), r); return err })
				se := db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) (err error) {
					viaSQL, err = op(ctx, st.Bind(tx, discardFacts{}))
					return err
				})
				if class(fe) != class(se) || (fe == nil && viaFake != viaSQL) {
					t.Fatalf("seed %d op %d:\nfake: %s (%v)\nsql:  %s (%v)", seed, i, viaFake, fe, viaSQL, se)
				}
				verb, _, _ := strings.Cut(viaFake+" -", " ")
				seen[class(fe)+" "+verb] = true
			}
			// The scripts of the seeds share the stores; start each from none.
			all := []kernel.BranchID{"b1", "b2", "b3"}
			reset := func(ctx context.Context, r app.Repos) error {
				if err := r.Questions.ForgetBranches(ctx, all); err != nil {
					return err
				}
				_, err := r.Presence.PurgeExpired(ctx, oracleAt.AddDate(100, 0, 0))
				return err
			}
			if err := fake(t.Context(), func(r app.Repos) error { return reset(t.Context(), r) }); err != nil {
				t.Fatal(err)
			}
			if err := db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
				return reset(ctx, st.Bind(tx, discardFacts{}))
			}); err != nil {
				t.Fatal(err)
			}
		}
		for _, want := range []string{"ok insert", "not-found get", "not-found getbycall", "ok save",
			"ok bybranch", "ok byrun", "ok byrootrun", "ok byids", "ok bywire", "ok approvals", "ok forget",
			"ok put", "ok getpresence", "ok purge"} {
			if !seen[want] {
				var reached []string
				for s := range seen {
					reached = append(reached, s)
				}
				t.Errorf("the script never reached %q: the oracle no longer holds the fake to it (reached %v)",
					want, slices.Sorted(slices.Values(reached)))
			}
		}
	})
}
