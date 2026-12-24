package app

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// A stop halts the attempt this process holds before its record is
// written, under the root lock, so a slow stop Tx never keeps the run
// going here and the attempt's own end still waits for the record (old
// TestStopHaltsGenerationWhileItsRecordIsWritten, 0d5092b; code:chat#73).
// A record that then fails leaves the attempt stopped.
func TestCancelStopsHereBeforeItsRecord(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		fail    bool
		wantErr error
		cancel  func(h *harness) error
	}{
		{"user stop", false, nil, func(h *harness) error {
			_, err := h.Cancel(ctx, CancelCmd{Owner: "o1", ID: "root", Reason: domain.UserStop})
			return err
		}},
		{"user stop, record fails", true, errInjected, func(h *harness) error {
			_, err := h.Cancel(ctx, CancelCmd{Owner: "o1", ID: "root", Reason: domain.UserStop})
			return err
		}},
		{"deleted", false, nil, func(h *harness) error {
			return h.db.Do(ctx, func(u Unit) error {
				_, err := h.CancelDeletedIn(ctx, u, "o1", []kernel.ExecID{"root"})
				return err
			})
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.startRoot(t, "root")
			watched, release := h.StopWatch().Watch(ctx, "root", "o1")
			defer release()
			var stoppedFirst, saved bool
			h.db.onSave = func(id kernel.ExecID) {
				if id == "root" && !saved {
					saved, stoppedFirst = true, watched.Err() != nil
				}
			}
			if c.fail {
				h.db.fails = maxTries
			}
			if err := c.cancel(h); !errors.Is(err, c.wantErr) {
				t.Fatalf("stop = %v, want %v", err, c.wantErr)
			}
			if !saved || !stoppedFirst {
				t.Fatalf("record written %v, attempt stopped before it %v", saved, stoppedFirst)
			}
			if !errors.Is(context.Cause(watched), domain.ErrStopped) {
				t.Fatalf("cause = %v, want a stop", context.Cause(watched))
			}
		})
	}
}
