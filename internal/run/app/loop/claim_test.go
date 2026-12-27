package loop_test

import (
	"context"
	"slices"
	"sync"
	"testing"

	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/store"
)

// boundaryRecorder records the boundary of each Claimable / ClaimableAt call,
// and of those that found items. The claim itself is the loop's own write: it
// claims at the boundary its read saw.
type boundaryRecorder struct {
	app.InputSource
	mu    sync.Mutex
	read  []inboxdomain.Boundary
	found []inboxdomain.Boundary
}

func (r *boundaryRecorder) record(at inboxdomain.Boundary, items []inboxdomain.Item) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.read = append(r.read, at)
	if len(items) > 0 {
		r.found = append(r.found, at)
	}
}

func (r *boundaryRecorder) Claimable(ctx context.Context, b kernel.BranchID, at inboxdomain.Boundary) ([]inboxdomain.Item, error) {
	items, err := r.InputSource.Claimable(ctx, b, at)
	r.record(at, items)
	return items, err
}

func (r *boundaryRecorder) ClaimableAt(sn store.Snapshot, b kernel.BranchID, at inboxdomain.Boundary) ([]inboxdomain.Item, error) {
	items, err := r.InputSource.ClaimableAt(sn, b, at)
	r.record(at, items)
	return items, err
}

func recordBoundaries(h *harness) *boundaryRecorder {
	r := &boundaryRecorder{InputSource: h.mem.d.Stores.Inbox}
	h.ports = func(p *app.Ports) { p.Inputs = r }
	return r
}

// Every boundary, the run's first included, claims at a round boundary:
// what waited for a new run is moved into history by the admission.
func TestClaimOnlyAtRoundBoundaries(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		tests := []struct {
			name      string
			setup     func(h *harness)
			turns     func(h *harness) []turn
			wantFound int
		}{
			{
				name:      "first boundary of the run",
				setup:     func(h *harness) { h.mem.AddInput("early", 1) },
				turns:     func(*harness) []turn { return []turn{{text: "done", stop: "stop"}} },
				wantFound: 1,
			},
			{
				name:  "claim after a committed tool round",
				setup: func(h *harness) { h.tool("read", idem, reply("file")) },
				turns: func(h *harness) []turn {
					return []turn{{calls: []llm.ToolCall{call("c1", "read", "{}")}, stop: "tool_calls", hook: func() { h.mem.AddInput("late", 5) }},
						{text: "second", stop: "stop"}}
				},
				wantFound: 1,
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				h := newHarness(t)
				h.model.turns = tt.turns(h)
				tt.setup(h)
				r := recordBoundaries(h)
				h.mustDrive(app.Ended)
				if len(r.read) < 2 || slices.ContainsFunc(r.read, func(b inboxdomain.Boundary) bool { return b != inboxdomain.RoundBoundary }) {
					t.Errorf("boundaries read = %v, want only round boundaries", r.read)
				}
				if len(r.found) != tt.wantFound {
					t.Errorf("claims that found items = %v, want %d", r.found, tt.wantFound)
				}
			})
		}
	})
}
