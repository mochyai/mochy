package loop_test

import (
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	app "github.com/mochyai/mochy/internal/run/app/loop"
)

// A retry belongs to the same model iteration: it must not claim or show
// a queued user turn a second time.
func TestModelRetryDoesNotReclaim(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{text: "partial", streamErr: errReset}, turn{text: "done"})
		h.mem.AddInput("queued turn", 1)
		retrying(h)
		h.mustDrive(app.Ended)
		if h.model.calls() != 2 {
			t.Fatalf("model calls %d, want 2", h.model.calls())
		}
		for i := range 2 {
			n := 0
			for _, m := range h.model.input(i) {
				if m.Role == llm.User && strings.Contains(m.Content, "queued turn") {
					n++
				}
			}
			if n != 1 {
				t.Fatalf("request %d contains queued turn %d times", i, n)
			}
		}
		n := 0
		for _, m := range h.mem.Nodes() {
			if m.Msg.Role == llm.User && strings.Contains(m.Msg.Content, "queued turn") {
				n++
			}
		}
		queued, err := h.mem.d.Inbox.Queue(t.Context(), "o1", "b1")
		if err != nil {
			t.Fatal(err)
		}
		if n != 1 || len(queued) != 0 {
			t.Fatalf("committed turns %d or inbox not empty", n)
		}
	})
}
