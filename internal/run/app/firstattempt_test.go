package app_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// firstAttempts records the local claims admission makes in its Tx and
// answers each with err; committed counts the claims whose Tx committed.
type firstAttempts struct {
	err       error
	mu        sync.Mutex
	claims    []workapp.LocalClaim
	committed int
}

func (f *firstAttempts) In(tx store.Tx, c workapp.LocalClaim) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.claims = append(f.claims, c)
	tx.OnCommit(func() {
		f.mu.Lock()
		f.committed++
		f.mu.Unlock()
	})
	return f.err
}

func (f *firstAttempts) taken() ([]workapp.LocalClaim, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]workapp.LocalClaim(nil), f.claims...), f.committed
}

// TestAdmissionClaimsFirstAttemptHere: an admission that starts a new
// run claims its run.attempt item, under the branch's writer key, in the
// Tx that admits it, so the claim commits with the run; a queued turn and
// a replay start no run and claim nothing.
func TestAdmissionClaimsFirstAttemptHere(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		first := &firstAttempts{}
		adm := r.admission(runapp.WithFirstAttempt(first))
		in := runapp.AdmitRunInput{Target: domain.NewTree(), Key: "k1", Message: text("k1")}
		out, err := adm.AdmitRun(ctx, p1, in)
		if err != nil {
			t.Fatal(err)
		}
		got, committed := first.taken()
		if len(got) != 1 || committed != 1 {
			t.Fatalf("local claims %+v, %d committed; want one, in the admitting Tx", got, committed)
		}
		item, _, err := r.Work.Get(ctx, workapp.RefID(got[0].ItemID))
		if err != nil || string(item.Key()) != string(out.Run) {
			t.Fatalf("claimed item %v (%v), want the run.attempt of %s", item.Key(), err, out.Run)
		}
		if got[0].Kind != runapp.KindAttempt || got[0].FenceKey != kernel.WriterKey(out.Branch) {
			t.Fatalf("claim %+v, want run.attempt under %s", got[0], kernel.WriterKey(out.Branch))
		}
		if again, err := adm.AdmitRun(ctx, p1, in); err != nil || again.Run != out.Run {
			t.Fatalf("replay = %+v, %v", again, err)
		}
		q, err := adm.Send(ctx, p1, runapp.SendInput{Branch: out.Branch, Key: "k2", Message: text("k2")})
		if err != nil || !q.Queued {
			t.Fatalf("send to the busy branch = %+v, %v; want queued", q, err)
		}
		if got, _ := first.taken(); len(got) != 1 {
			t.Fatalf("%d local claims after a replay and a queued turn, want 1", len(got))
		}
	})
}

// TestAdmissionWithoutLocalSlot: no local slot, or a writer key still
// held, admits the run all the same, its run.attempt Scheduled for any
// instance's ClaimLoop; any other claim error fails the admission, which
// then wrote nothing.
func TestAdmissionWithoutLocalSlot(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		for i, refused := range []error{workapp.ErrNoLocalSlot, store.ErrLeaseHeld} {
			key := domain.AdmitKey(fmt.Sprintf("k%d", i))
			adm := r.admission(runapp.WithFirstAttempt(&firstAttempts{err: refused}))
			out, err := adm.AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: domain.NewTree(), Key: key, Message: text("hi")})
			if err != nil {
				t.Fatalf("admission with %v: %v", refused, err)
			}
			rec, err := r.Runs.ByAdmitKey(ctx, p1.Owner, key)
			if err != nil || rec == nil || rec.ID != out.Run {
				t.Fatalf("run under %s = %+v, %v; want %s", key, rec, err, out.Run)
			}
			item, _, err := r.Work.Get(ctx, workapp.RefKey(runapp.KindAttempt, workdomain.DedupeKey(out.Run)))
			if err != nil || item.State() != workdomain.Scheduled {
				t.Fatalf("run.attempt after %v: %+v, %v; want Scheduled", refused, item, err)
			}
		}

		boom := errors.New("claim failed")
		adm := r.admission(runapp.WithFirstAttempt(&firstAttempts{err: boom}))
		if _, err := adm.AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: domain.NewTree(), Key: "kx", Message: text("hi")}); !errors.Is(err, boom) {
			t.Fatalf("admission with a failed claim = %v, want %v", err, boom)
		}
		if rec, err := r.Runs.ByAdmitKey(ctx, p1.Owner, "kx"); err != nil || rec != nil {
			t.Fatalf("run under kx = %+v, %v; want none", rec, err)
		}
	})
}
