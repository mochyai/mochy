package app

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// A stop whose record cannot be written still stops the attempts this
// process holds for the execution, and its error is returned (old
// TestRunAdmissionStopByIDStopsTheRunHereWhenItsRecordFails). A stop the
// store answers rather than fails (another owner's execution) stops
// nothing here (old TestRunAdmissionStopByIDRefusedStopsNothingHere); nor
// does a failed record of another owner's stop, which the store never
// authorised (the old fallback stopped only the caller's own executions).
func TestCancelUnrecordedStillStopsHere(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		owner   kernel.OwnerID // the caller; the attempt runs for o1
		fail    bool
		early   bool // the Tx fails before it reads the row, so before the owner check
		wantErr error
		stopped bool
	}{
		{"record fails", "o1", true, false, errInjected, true},
		{"refused", "o2", false, false, ErrNotFound, false},
		{"read fails", "o1", false, true, errInjected, true},
		{"read fails, other owner", "o2", false, true, errInjected, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.startRoot(t, "root")
			watched, release := h.StopWatch().Watch(ctx, "root", "o1")
			defer release()
			if c.fail {
				h.db.mu.Lock()
				h.db.fails = maxTries
				h.db.mu.Unlock()
			}
			if c.early {
				h.db.mu.Lock()
				h.db.early = maxTries
				h.db.mu.Unlock()
			}
			_, err := h.Cancel(ctx, CancelCmd{Owner: c.owner, ID: "root", Reason: domain.UserStop})
			if !errors.Is(err, c.wantErr) {
				t.Fatalf("Cancel = %v, want %v", err, c.wantErr)
			}
			if got := watched.Err() != nil; got != c.stopped {
				t.Fatalf("attempt stopped = %v, want %v", got, c.stopped)
			}
			if c.stopped && !errors.Is(context.Cause(watched), domain.ErrStopped) {
				t.Fatalf("cause = %v, want a stop", context.Cause(watched))
			}
			if h.exec(t, "root").State() != domain.StateLive {
				t.Fatal("the store refused the stop, yet the row changed")
			}
		})
	}
}
