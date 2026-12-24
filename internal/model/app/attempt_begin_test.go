package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
)

// A transient storage failure of usage Begin (deadlock, serialization, BUSY)
// is retried with the same request id before the call fails; a fence or
// attribution failure is not. Storage that stays down is the deployment's
// own failure, not the channel's: the call retries on the channel as for
// a failed request, never giving it up, and ends with the storage error.
// This deliberately differs from the old system, which wrote usage after
// the call and only logged a failure: Begin is fenced and precedes the
// send (see beginUsage).
func TestAttemptBeginRetriesTransientStorageErrors(t *testing.T) {
	t.Parallel()
	transient := fmt.Errorf("rollup: %w", store.ErrRetryable)
	tests := []struct {
		name     string
		err      error
		failures int
		sent     int
		begins   int
		switches int
		wantErr  bool
	}{
		{"one transient failure", transient, 1, 1, 2, 0, false},
		{"two transient failures", transient, 2, 1, 3, 0, false},
		{"transient every time", transient, 0, 0, beginTries * (domain.MaxRetries + 1), domain.MaxRetries, true},
		{"lease lost", store.ErrLeaseLost, 1, 0, 1, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.usage.beginErr, e.usage.beginFailures = tt.err, tt.failures
			b, err := e.router.Bind(context.Background(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			_, err = agentRun(t, b, true, &n)
			if (err != nil) != tt.wantErr || (err != nil && !errors.Is(err, tt.err)) {
				t.Fatalf("err = %v, want error %v", err, tt.wantErr)
			}
			if len(e.sender.sent) != tt.sent || e.usage.begins != tt.begins || n != tt.switches {
				t.Fatalf("sent %d, begins %d, failovers %d; want %d, %d, %d", len(e.sender.sent), e.usage.begins, n,
					tt.sent, tt.begins, tt.switches)
			}
			if !tt.wantErr && !slices.Equal(e.sender.channels(), []string{"a"}) {
				t.Fatalf("sent through %v", e.sender.channels())
			}
			if marks := e.states.markLog(); len(marks) != 0 {
				t.Fatalf("health %v: storage is not the channel's failure", marks)
			}
		})
	}
}
