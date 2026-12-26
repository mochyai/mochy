package loop_test

import (
	"bytes"
	"context"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/obs"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/toolrt"
)

func scrapeLoopProm(m *obs.Metrics) string {
	var buf bytes.Buffer
	m.WritePrometheus(&buf)
	return buf.String()
}

func loopPromSample(body, name, labels string) (string, bool) {
	prefix := name + "{" + labels + "} "
	for line := range strings.SplitSeq(body, "\n") {
		if val, ok := strings.CutPrefix(line, prefix); ok {
			return strings.TrimSpace(val), true
		}
	}
	return "", false
}

func requireLoopFirstOutput(t *testing.T, m *obs.Metrics, kind string, wantCount int64, wantSum float64) {
	t.Helper()
	body := scrapeLoopProm(m)
	labels := `kind="` + kind + `"`
	rawCount, ok := loopPromSample(body, "mochy_run_first_output_seconds_count", labels)
	if !ok {
		t.Fatalf("missing mochy_run_first_output_seconds_count{%s} in:\n%s", labels, body)
	}
	gotCount, err := strconv.ParseInt(rawCount, 10, 64)
	if err != nil {
		t.Fatalf("parse count %q: %v", rawCount, err)
	}
	if gotCount != wantCount {
		t.Fatalf("mochy_run_first_output_seconds_count{%s} = %d, want %d", labels, gotCount, wantCount)
	}
	rawSum, ok := loopPromSample(body, "mochy_run_first_output_seconds_sum", labels)
	if !ok {
		t.Fatalf("missing mochy_run_first_output_seconds_sum{%s} in:\n%s", labels, body)
	}
	gotSum, err := strconv.ParseFloat(rawSum, 64)
	if err != nil {
		t.Fatalf("parse sum %q: %v", rawSum, err)
	}
	if math.Abs(gotSum-wantSum) > 1e-6 {
		t.Fatalf("mochy_run_first_output_seconds_sum{%s} = %g, want %g", labels, gotSum, wantSum)
	}
}

func TestRunFirstOutputMetricIgnoresNonSubstantiveAndMultiRound(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		start := time.Unix(2000, 0)
		clk := logicalclock.New(start)
		m := obs.NewMetrics(obs.Config{})

		idx0 := 0
		tc := call("c1", "ping", `{}`)
		tc.Index = &idx0

		emptyMeta := schema.AssistantMessage("", nil)
		emptyMeta.ResponseMeta = &schema.ResponseMeta{Usage: &schema.TokenUsage{PromptTokens: 5}}
		endToolCalls := schema.AssistantMessage("", nil)
		endToolCalls.ResponseMeta = &schema.ResponseMeta{FinishReason: "tool_calls"}
		endStop := schema.AssistantMessage("", nil)
		endStop.ResponseMeta = &schema.ResponseMeta{FinishReason: "stop"}

		h := newHarness(t,
			turn{
				raw: []*schema.Message{
					emptyMeta,                                          // non-substantive metadata frame at +1s
					schema.AssistantMessage("hel", nil),                // first substantive text at +2.5s
					schema.AssistantMessage("lo", nil),                 // later text chunk at +5s
					schema.AssistantMessage("", []schema.ToolCall{tc}), // tool call at +6s
					endToolCalls,
				},
				pace: func(i int) {
					switch i {
					case 0:
						clk.AdvanceTo(start.Add(1 * time.Second))
					case 1:
						clk.AdvanceTo(start.Add(2500 * time.Millisecond))
					case 2:
						clk.AdvanceTo(start.Add(5 * time.Second))
					case 3:
						clk.AdvanceTo(start.Add(6 * time.Second))
					}
				},
			},
			turn{
				raw: []*schema.Message{
					schema.AssistantMessage("round two answer", nil), // round 2 at +10s
					endStop,
				},
				pace: func(i int) {
					if i == 0 {
						clk.AdvanceTo(start.Add(10 * time.Second))
					}
				},
			},
		)
		h.clock = clk
		h.metrics = m
		h.spec = func(s *app.AttemptSpec) {
			s.Kind = "user"
			s.AdmittedAt = start
		}
		h.tool("ping", idem, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			clk.AdvanceTo(start.Add(8 * time.Second))
			return reply("pong")(ctx, inv)
		})

		h.mustDrive(app.Ended)
		requireLoopFirstOutput(t, m, "user", 1, 2.5)
	})
}

func TestRunFirstOutputMetricReasoningAndToolCallStart(t *testing.T) {
	t.Parallel()
	t.Run("reasoning_first", func(t *testing.T) {
		t.Parallel()
		harnesses(t, func(t *testing.T, newHarness harnessFactory) {
			start := time.Unix(3000, 0)
			clk := logicalclock.New(start)
			m := obs.NewMetrics(obs.Config{})

			thought := schema.AssistantMessage("", nil)
			thought.ReasoningContent = "thinking"
			endStop := schema.AssistantMessage("", nil)
			endStop.ResponseMeta = &schema.ResponseMeta{FinishReason: "stop"}

			h := newHarness(t, turn{
				raw: []*schema.Message{
					schema.AssistantMessage("", nil),     // empty non-substantive frame at +500ms
					thought,                              // first substantive output at +1.25s
					schema.AssistantMessage("done", nil), // later text at +4s
					endStop,
				},
				pace: func(i int) {
					switch i {
					case 0:
						clk.AdvanceTo(start.Add(500 * time.Millisecond))
					case 1:
						clk.AdvanceTo(start.Add(1250 * time.Millisecond))
					case 2:
						clk.AdvanceTo(start.Add(4 * time.Second))
					}
				},
			})
			h.clock = clk
			h.metrics = m
			h.spec = func(s *app.AttemptSpec) {
				s.Kind = "user"
				s.AdmittedAt = start
			}

			h.mustDrive(app.Ended)
			requireLoopFirstOutput(t, m, "user", 1, 1.25)
		})
	})

	t.Run("tool_call_first", func(t *testing.T) {
		t.Parallel()
		harnesses(t, func(t *testing.T, newHarness harnessFactory) {
			start := time.Unix(4000, 0)
			clk := logicalclock.New(start)
			m := obs.NewMetrics(obs.Config{})

			idx0 := 0
			tc := call("c1", "ping", `{}`)
			tc.Index = &idx0
			endToolCalls := schema.AssistantMessage("", nil)
			endToolCalls.ResponseMeta = &schema.ResponseMeta{FinishReason: "tool_calls"}
			endStop := schema.AssistantMessage("", nil)
			endStop.ResponseMeta = &schema.ResponseMeta{FinishReason: "stop"}

			h := newHarness(t,
				turn{
					raw: []*schema.Message{
						schema.AssistantMessage("", nil),
						schema.AssistantMessage("", []schema.ToolCall{tc}),
						endToolCalls,
					},
					pace: func(i int) {
						switch i {
						case 0:
							clk.AdvanceTo(start.Add(200 * time.Millisecond))
						case 1:
							clk.AdvanceTo(start.Add(1750 * time.Millisecond))
						}
					},
				},
				turn{
					raw: []*schema.Message{
						schema.AssistantMessage("after tool", nil),
						endStop,
					},
					pace: func(i int) {
						if i == 0 {
							clk.AdvanceTo(start.Add(7 * time.Second))
						}
					},
				},
			)
			h.clock = clk
			h.metrics = m
			h.spec = func(s *app.AttemptSpec) {
				s.Kind = "wake"
				s.AdmittedAt = start
			}
			h.tool("ping", idem, reply("ok"))

			h.mustDrive(app.Ended)
			requireLoopFirstOutput(t, m, "wake", 1, 1.75)
		})
	})
}

func TestRunFirstOutputMetricTakeoverAfterCommittedRound1DoesNotRefire(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		start := time.Unix(5000, 0)
		clk := logicalclock.New(start)
		m1 := obs.NewMetrics(obs.Config{})

		idx0 := 0
		tc := call("c1", "ping", `{}`)
		tc.Index = &idx0
		endToolCalls := schema.AssistantMessage("", nil)
		endToolCalls.ResponseMeta = &schema.ResponseMeta{FinishReason: "tool_calls"}
		endStop := schema.AssistantMessage("", nil)
		endStop.ResponseMeta = &schema.ResponseMeta{FinishReason: "stop"}

		h := newHarness(t,
			turn{
				raw: []*schema.Message{
					schema.AssistantMessage("", []schema.ToolCall{tc}),
					endToolCalls,
				},
				pace: func(i int) {
					if i == 0 {
						clk.AdvanceTo(start.Add(1500 * time.Millisecond))
					}
				},
			},
			turn{
				raw: []*schema.Message{
					schema.AssistantMessage("recovered", nil),
					endStop,
				},
				pace: func(i int) {
					if i == 0 {
						clk.AdvanceTo(start.Add(25 * time.Second))
					}
				},
			},
		)
		h.clock = clk
		h.metrics = m1
		h.spec = func(s *app.AttemptSpec) {
			s.Kind = "user"
			s.AdmittedAt = start
		}

		firstCall := true
		h.tool("ping", idem, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			if firstCall {
				firstCall = false
				return toolrt.Outcome{}, app.ErrFenced
			}
			return reply("ok")(ctx, inv)
		})

		// Attempt 1 commits round 1 and loses its lease while executing the tool.
		h.mustDrive(app.LeaseLost)
		requireLoopFirstOutput(t, m1, "user", 1, 1.5)

		// Attempt 2 takes over on a fresh Metrics instance (simulating another process)
		// after round 1 is already committed; a.lastRound != "" must prevent re-recording.
		m2 := obs.NewMetrics(obs.Config{})
		h.metrics = m2
		clk.AdvanceTo(start.Add(20 * time.Second))

		h.mustDrive(app.Ended)
		if body := scrapeLoopProm(m2); strings.Contains(body, "mochy_run_first_output_seconds") {
			t.Fatalf("takeover after committed round 1 recorded first output:\n%s", body)
		}
		requireLoopFirstOutput(t, m1, "user", 1, 1.5)
	})
}
