package data_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/work/app"
	"github.com/mochyai/mochy/internal/work/domain"
)

// testEndTx: an owner ends its attempt in its own Tx. The commit ends the
// item, runs the own end, lets the key go and hints ready; the attempt's
// own End afterwards is superseded and changes nothing. EndTx again, or
// under a lease nothing runs under, is a no-op.
func testEndTx(t *testing.T, f *fx) {
	id := f.enqueue(t, "owned", "p")
	a := f.acquire(t, id, "")
	ready := f.db.Hints().Subscribe(t.Context(), "work.ready")
	endTx := func() error {
		return f.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
			return f.st.EndTx(ctx, tx, a.Lease, succeeded(), f.clock.Now())
		}, store.FencedRelease(a.Lease))
	}
	if err := endTx(); err != nil {
		t.Fatalf("EndTx: %v", err)
	}
	if st := f.state(t, id); st != domain.Succeeded {
		t.Fatalf("state %v, want Succeeded", st)
	}
	if got := f.ownFor(id); len(got) != 1 || got[0].Outcome.Kind != domain.OutcomeSucceeded {
		t.Fatalf("own ends %+v, want one Succeeded", got)
	}
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("no ready Hint after EndTx let the key go")
	}
	infos, err := leases(t, f, a.Lease.Key)
	if err != nil || len(infos) != 1 || infos[0].Holder != "" {
		t.Fatalf("lease after EndTx %+v, %v; want released", infos, err)
	}
	if _, err := f.st.End(t.Context(), a.No, a.Lease, succeeded(), f.clock.Now(), specs["owned"]); !errors.Is(err, domain.ErrStaleAttempt) {
		t.Fatalf("End after EndTx = %v, want ErrStaleAttempt", err)
	}
	// A fresh Fenced Tx on the already-released lease is rejected before fn runs.
	if err := endTx(); !errors.Is(err, store.ErrLeaseLost) {
		t.Fatalf("fenced EndTx again = %v, want ErrLeaseLost", err)
	}
	// EndTx itself on a lease with no running item is a no-op.
	if err := f.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		return f.st.EndTx(ctx, tx, a.Lease, succeeded(), f.clock.Now())
	}); err != nil {
		t.Fatalf("EndTx again = %v, want a no-op", err)
	}
	if got := f.ownFor(id); len(got) != 1 {
		t.Fatalf("own ends %d after the repeats, want 1", len(got))
	}
}

// testProgressTx: an attempt that commits progress of its own clears the
// failures before it, here a takeover's, so its item stays as far from
// Dead as after a success; a lease no item runs under changes nothing.
func testProgressTx(t *testing.T, f *fx) {
	id := f.enqueue(t, "job", "p")
	a := f.acquire(t, id, "A")
	f.kill(t, "A")
	b := f.acquire(t, id, "")
	failures := func() int {
		t.Helper()
		it, _, err := f.st.Get(t.Context(), app.RefID(id))
		if err != nil {
			t.Fatal(err)
		}
		return it.Snapshot().Failures
	}
	if n := failures(); n != 1 {
		t.Fatalf("failures after the takeover %d, want 1", n)
	}
	progress := func(lease kernel.LeaseRef) error {
		return f.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
			return f.st.ProgressTx(ctx, tx, lease)
		})
	}
	if err := progress(a.Lease); err != nil || failures() != 1 {
		t.Fatalf("progress under the old lease: %v, failures %d", err, failures())
	}
	if err := progress(b.Lease); err != nil || failures() != 0 {
		t.Fatalf("progress: %v, failures %d", err, failures())
	}
	if err := progress(b.Lease); err != nil || failures() != 0 {
		t.Fatalf("progress again: %v", err)
	}
	if st := f.state(t, id); st != domain.Running {
		t.Fatalf("state %v, want the attempt still Running", st)
	}
}

func leases(t *testing.T, f *fx, key string) ([]store.LeaseInfo, error) {
	t.Helper()
	var out []store.LeaseInfo
	err := f.db.Read(t.Context(), func(_ context.Context, s store.Snapshot) error {
		var err error
		out, err = f.db.Leases().Get(s, key)
		return err
	})
	return out, err
}
