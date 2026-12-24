package app

import (
	"context"
	"errors"
	"fmt"
	"testing"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/toolrt"
)

// The status a call's execution ends with, from what the tool returned,
// is the old one: an error the tool returns for a cancelled or expired
// context is cancelled or timed_out, any other error failed, a declared
// failure failed (old TestCallOutcomeStatus; code:execution#12).
func TestCallOutcomeStatus(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		o    func(ctx context.Context) (toolrt.Outcome, error)
		want execdomain.Status
	}{
		{"completed", func(context.Context) (toolrt.Outcome, error) { return textOutcome("ok"), nil }, execdomain.Completed},
		{"failed", func(ctx context.Context) (toolrt.Outcome, error) { return settle(ctx, errors.New("boom")) }, execdomain.Failed},
		{"cancelled", func(ctx context.Context) (toolrt.Outcome, error) {
			return settle(ctx, fmt.Errorf("fetch: %w", context.Canceled))
		}, execdomain.Cancelled},
		{"timed out", func(ctx context.Context) (toolrt.Outcome, error) {
			return settle(ctx, fmt.Errorf("fetch: %w", context.DeadlineExceeded))
		}, execdomain.TimedOut},
		{"declared", func(context.Context) (toolrt.Outcome, error) {
			return toolrt.Outcome{Result: textResult("exited 2"), Failed: true}, nil
		}, execdomain.Failed},
	} {
		t.Run(c.name, func(t *testing.T) {
			o, err := c.o(t.Context())
			if err != nil {
				t.Fatalf("outcome err = %v", err)
			}
			if got := CallOutcome(o).Status; got != c.want {
				t.Fatalf("status = %s, want %s", got, c.want)
			}
		})
	}
}
