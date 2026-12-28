package loop_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/llm"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/toolrt"
)

// TestGivenUpAttemptWritesNothing: an attempt cancelled with a cause other
// than execdomain.ErrStopped (work's drain past budget, a lost lease, a timeout) returns
// that cause and commits nothing more: no partial text of the cut round and
// no cancelled results for its open calls. Only a user stop closes them.
func TestGivenUpAttemptWritesNothing(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		causes := []error{errors.New("work: process draining"), errors.New("work: attempt timed out"),
			errors.New("store: lease lost")}
		for _, cause := range causes {
			t.Run("mid-stream "+cause.Error(), func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithCancelCause(context.Background())
				h := newHarness(t, turn{text: "partial", block: true})
				defer cancel(nil)
				wait := h.driveAsync(ctx)
				testkit.Eventually(t, "the partial stream chunk", 10*time.Second, func() bool {
					return slices.ContainsFunc(h.mem.Chunks(), func(c chunk) bool { return strings.Contains(c.Event.Delta, "partial") })
				})
				cancel(cause)
				res, err := wait()
				if !errors.Is(err, cause) || res.Kind == app.Stopped {
					t.Fatalf("drive = %+v, %v; want the cause %v", res, err, cause)
				}
				if got := h.roles(); !slices.Equal(got, []string{"user:hello"}) {
					t.Fatalf("history = %v, want no partial round", got)
				}
			})
			t.Run("mid-tool "+cause.Error(), func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithCancelCause(context.Background())
				h := newHarness(t, turn{text: "working", calls: []llm.ToolCall{call("s", "sleep", "{}")}, stop: "tool_calls"})
				h.tool("sleep", unsafe, func(ctx context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
					cancel(cause)
					<-ctx.Done()
					return toolrt.Outcome{}, ctx.Err()
				})
				res, err := h.drive(ctx, false)
				if !errors.Is(err, cause) || res.Kind == app.Stopped {
					t.Fatalf("drive = %+v, %v; want the cause %v", res, err, cause)
				}
				if got := h.roles(); !slices.Equal(got, []string{"user:hello", "assistant:working"}) {
					t.Fatalf("history = %v, want the open call left without a result", got)
				}
			})
		}
	})
}
