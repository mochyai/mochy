package loop_test

import (
	"slices"
	"testing"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/llm"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/runevent"
)

// Parallel calls still open when their round ends are closed one
// TOOL_CALL_END each, in the order they started on the stream: neither the
// order of their stream indexes nor the order of their ids. The three
// orders differ here (arrival zeta, alpha, mid; index alpha, zeta, mid; id
// alpha, mid, zeta). The round ends either because the model finished it
// or because the user stopped it with the calls still streaming.
func TestParallelCallsCloseInArrivalOrder(t *testing.T) {
	t.Parallel()
	arrival := []string{"zeta", "alpha", "mid"}
	frames := []*llm.Message{
		callChunk(1, "zeta", "read", `{}`), callChunk(0, "alpha", "read", `{}`), callChunk(2, "mid", "read", `{}`)}
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		t.Run("round finished", func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, turn{raw: append(slices.Clone(frames), finish("length"))}, turn{text: "done", stop: "stop"})
			h.tool("read", idem, reply("file"))
			h.mustDrive(app.Ended)
			checkCloseOrder(t, h, arrival)
		})
		t.Run("user stop mid-stream", func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, turn{raw: frames, streamErr: execdomain.ErrStopped})
			h.tool("read", idem, reply("file"))
			if res, err := h.drive(t.Context(), false); err != nil || res.Kind != app.Stopped {
				t.Fatalf("drive = %+v, %v", res, err)
			}
			checkCloseOrder(t, h, arrival)
		})
	})
}

// checkCloseOrder requires the round's calls to start and end on the stream
// in arrival order, each once.
func checkCloseOrder(t *testing.T, h *harness, arrival []string) {
	t.Helper()
	if got := idsOf(h, runevent.ToolCallStart); !slices.Equal(got, arrival) {
		t.Fatalf("TOOL_CALL_START ids %v, want %v", got, arrival)
	}
	if got := idsOf(h, runevent.ToolCallEnd); !slices.Equal(got, arrival) {
		t.Fatalf("TOOL_CALL_END ids %v, want %v", got, arrival)
	}
}
