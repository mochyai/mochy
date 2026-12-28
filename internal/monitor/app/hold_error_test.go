package app_test

import (
	"context"
	"errors"
	"testing"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/monitor/app"
	"github.com/mochyai/mochy/internal/monitor/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type failingGetRepo struct {
	app.Repo
	fail bool
	err  error
}

func (r failingGetRepo) Get(id domain.ID) (domain.Monitor, error) {
	if r.fail {
		return domain.Monitor{}, r.err
	}
	return r.Repo.Get(id)
}

// TestHoldCleanupPropagatesMonitorGetError verifies that markClosed (via Fire
// on an ended monitor) and non-dead Terminated propagate non-ErrNotFound errors
// from repo.Get instead of swallowing them and marking the row closed with a
// leaked sandbox hold.
func TestHoldCleanupPropagatesMonitorGetError(t *testing.T) {
	t.Parallel()
	getErr := errors.New("monitor get failed")
	matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
		failGet := false
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			origBind := d.Bind
			d.Bind = func(tx store.Tx) app.Repo {
				return failingGetRepo{Repo: origBind(tx), fail: failGet, err: getErr}
			}
			d.WorldHolds = func(store.Tx) envapp.TxHolds { return envapp.TxHolds{} }
			return d
		})
		m := f.create(f.in("hold-err-1", every(everyTenMin, "")))
		// 1. Non-dead Terminated (Cancelled) must fail when repo.Get fails.
		failGet = true
		err := f.db.InTx(f.ctx(), func(ctx context.Context, tx store.Tx) error {
			return f.svc.Terminated(ctx, tx, m.ID, false)
		})
		if !errors.Is(err, getErr) {
			t.Fatalf("Terminated(dead=false) err = %v, want %v", err, getErr)
		}
		failGet = false
		if got := f.row(m.ID); got.Closed {
			t.Fatal("monitor was marked closed despite repo.Get failure in Terminated")
		}

		// 2. markClosed (reached via Fire on a stopped monitor whose work item
		// already ran once so Stop wakes instead of voiding it) must fail when
		// repo.Get fails.
		f.clock.AdvanceTo(m.NextAt)
		first, ok := f.claim()
		if !ok {
			t.Fatal("initial monitor tick was not claimable")
		}
		if out := f.svc.Fire(f.ctx(), first); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("initial Fire = %+v, want Succeeded", out)
		}
		if _, err := f.svc.Stop(f.ctx(), domain.Reach{Owner: owner, Tree: tree}, m.ID); err != nil {
			t.Fatal(err)
		}
		in, ok := f.claim()
		if !ok {
			t.Fatal("stopped monitor work item was not claimable")
		}
		failGet = true
		out := f.svc.Fire(f.ctx(), in)
		if out.Kind != workdomain.OutcomeFailed {
			t.Fatalf("Fire on stopped monitor with Get error = %+v, want OutcomeFailed", out)
		}
		failGet = false
		if got := f.row(m.ID); got.Closed {
			t.Fatal("monitor was marked closed despite repo.Get failure in markClosed")
		}
	})
}
