package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cloudwego/eino/adk"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/runevent"
)

var errReset = errors.New("stream reset")

// retrying binds h's model with a failover that calls it again after every
// failure but a stop (a CallError with a Stop), as the model's retries
// and switches do.
func retrying(h *harness) {
	h.ports = func(p *app.Ports) {
		p.Models = binderFunc(func(context.Context, modelapp.CallSpec) (modelapp.Bound, error) {
			again := func(_ context.Context, _ *schema.Message, err error) bool {
				var ce *modelapp.CallError
				return !errors.As(err, &ce) || ce.Stop == nil
			}
			same := func(context.Context, *adk.FailoverContext[*schema.Message]) (einomodel.BaseChatModel, []*schema.Message, error) {
				return h.model, nil, nil
			}
			return modelapp.Bound{Model: h.model, Failover: &adk.ModelFailoverConfig[*schema.Message]{
				MaxRetries: 1 << 16, ShouldFailover: again, GetFailoverModel: same}}, nil
		})
	}
}

// stopped is the failure a call ends with when the run stops on channel
// a, by kind.
func stopped(kind domain.StopKind) error {
	return &modelapp.CallError{Class: domain.FailInterrupted, MidStream: true, Err: errReset,
		Stop: &modelapp.CallStop{Kind: kind, Channel: domain.ChannelRef{ID: "a", Upstream: "api-a", Key: "p1", Name: "渠道 A"},
			At: time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)}}
}

func roundResets(h *harness) int {
	n := 0
	for _, c := range h.mem.Chunks() {
		if _, ok := runevent.ResetRound(c.Event); ok {
			n++
		}
	}
	return n
}

// Replaced attempts stay in history under their streamed identities and
// never enter a later request or consume a completed iteration.
func TestMidStreamFailurePreservesTheRound(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		for _, tries := range []int{1, 11} {
			var turns []turn
			for range tries {
				turns = append(turns, turn{text: "half", streamErr: errReset})
			}
			h := newHarness(t, append(turns, turn{text: "whole"})...)
			retrying(h)
			h.mustDrive(app.Ended)
			if n := roundResets(h); n != tries {
				t.Fatalf("tries %d: %d round resets", tries, n)
			}
			nodes := h.mem.Nodes()
			last := nodes[len(nodes)-1]
			if len(nodes) != tries+2 || last.Msg.Content != "whole" || last.Meta.Incomplete || last.Meta.Superseded {
				t.Fatalf("tries %d: committed %+v", tries, last)
			}
			for _, n := range nodes[1 : len(nodes)-1] {
				if !n.Meta.Superseded || !n.Meta.Incomplete || n.Msg.Content != "half" {
					t.Fatalf("archived attempt %+v", n)
				}
			}
			for i := 0; i <= tries; i++ {
				if got := render(h.model.input(i)); !slices.Equal(got, []string{"user:hello"}) {
					t.Fatalf("request %d includes abandoned output: %v", i, got)
				}
			}
			// The new try opens a message the client has not seen.
			var starts []string
			for _, c := range h.mem.Chunks() {
				if c.Event.Type == runevent.TextMessageStart {
					starts = append(starts, c.Event.MessageID)
				}
			}
			if len(starts) != tries+1 || slices.Contains(starts[:tries], string(last.ID)) {
				t.Fatalf("tries %d: messages %v, committed %s", tries, starts, last.ID)
			}
		}
	})
}

// Old TestManualSwitchKeepsTheLastPartialRound,
// TestFailingStreamKeepsTheLastPartialRound and TestRunStoppedPrecedesRunError:
// a call that stops on its channels keeps its last partial round as the
// run's end, committed incomplete for continue to take up; once the
// round's streams are closed, run_stopped says how the run stopped, with
// the run's own error text, which the outcome hands on to be kept.
func TestStoppedCallKeepsTheLastPartialRound(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		for _, kind := range []domain.StopKind{domain.StopChannelFailed, domain.StopAllChannels} {
			t.Run(string(kind), func(t *testing.T) {
				t.Parallel()
				h := newHarness(t, turn{text: "x1", streamErr: errReset}, turn{text: "x2", streamErr: errReset},
					turn{text: "x3", streamErr: stopped(kind)})
				retrying(h)
				res := h.mustDrive(app.Ended)
				if n := roundResets(h); n != 2 {
					t.Fatalf("%d round resets", n)
				}
				nodes := h.mem.Nodes()
				last := nodes[len(nodes)-1]
				if last.Msg.Content != "x3" || !last.Meta.Incomplete || last.Meta.Superseded {
					t.Fatalf("committed %+v", last)
				}
				chunks := h.mem.Chunks()
				at := slices.IndexFunc(chunks, func(c chunk) bool {
					return c.Event.Type == runevent.Custom && c.Event.Name == app.RunStoppedName
				})
				if at < 0 || at != len(chunks)-1 || chunks[at-1].Event.Type != runevent.TextMessageEnd {
					t.Fatalf("run_stopped at %d of %d, after %v", at, len(chunks), chunks[max(at-1, 0)].Event.Type)
				}
				var stop wire.RunStop
				if err := json.Unmarshal(chunks[at].Event.Value, &stop); err != nil {
					t.Fatal(err)
				}
				if stop.Kind != string(kind) || stop.Channel != "渠道 A" || stop.ProviderID != "p1" || stop.At.IsZero() ||
					stop.Error != "stream reset" || res.Outcome.Reason != stop.Error ||
					res.Outcome.ChannelStop == nil || *res.Outcome.ChannelStop != stop {
					t.Fatalf("run_stopped %+v, outcome %+v", stop, res.Outcome)
				}
			})
		}
	})
}

// Only a stop on the channels says run_stopped: any other model failure
// does not.
func TestNoRunStopForOtherFailures(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{err: modelFailure{kind: runevent.FailureUnavailable}})
		res := h.mustDrive(app.Ended)
		if evs := customs(h, app.RunStoppedName); len(evs) != 0 || res.Outcome.ChannelStop != nil {
			t.Fatalf("run_stopped = %s", evs)
		}
	})
}
