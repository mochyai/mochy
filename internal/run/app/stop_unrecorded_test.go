package app_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

var errDown = errors.New("database down")

// downDB fails every Tx and read while down is set, before it touches the
// store: a database the process cannot reach.
type downDB struct {
	store.DB
	down *atomic.Bool
}

func (d downDB) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	if d.down.Load() {
		return errDown
	}
	return d.DB.InTx(ctx, fn, opts...)
}

func (d downDB) Read(ctx context.Context, fn func(context.Context, store.Snapshot) error) error {
	if d.down.Load() {
		return errDown
	}
	return d.DB.Read(ctx, fn)
}

// A stop by the client's key whose record cannot be written still stops
// the run this process holds, and the store's failure is returned (old
// TestRunAdmissionStopByIDStopsTheRunHereWhenItsRecordFails, on both
// engines).
func TestStopByKeyStopsTheRunHereWhenItsRecordFails(t *testing.T) {
	t.Parallel()
	matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
		var down atomic.Bool
		r := newRig(t, newDepsAs(t, downDB{DB: db, down: &down}, nil))
		out, lease := r.admitOn(t, "stop-unrecorded")
		entered := make(chan struct{})
		cause := make(chan error, 1)
		deps := r.attemptDeps()
		deps.Drive = func(ctx context.Context, _ loop.DriveInput) (loop.DriveResult, error) {
			close(entered)
			<-ctx.Done()
			cause <- context.Cause(ctx)
			return loop.DriveResult{Kind: loop.Stopped}, nil
		}
		done := make(chan error, 1)
		go func() {
			_, err := runapp.NewAttempts(deps).RunAttempt(ctx, runapp.Attempt{Run: out.Run, Owner: owner, Lease: lease})
			done <- err
		}()
		<-entered
		down.Store(true)
		stop := runapp.NewStopByKey(r.Runs, nil, r.Exec)
		if err := stop.Do(ctx, p1, domain.AdmitKey("stop-unrecorded")); !errors.Is(err, errDown) {
			t.Fatalf("stop = %v, want the store's failure", err)
		}
		select {
		case c := <-cause:
			if !errors.Is(c, execdomain.ErrStopped) {
				t.Fatalf("attempt ended by %v, want a stop", c)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the run held here kept going after its stop could not be recorded")
		}
		down.Store(false)
		<-done
	})
}
