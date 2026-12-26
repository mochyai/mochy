package loop_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/obs"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type spanRecorder struct {
	mu    sync.Mutex
	spans []obs.SpanData
}

func (r *spanRecorder) tracer(clk kernel.Clock) *obs.Tracer {
	return obs.NewTracer(obs.TracerConfig{
		Now: clk.Now,
		Export: func(s obs.SpanData) {
			r.mu.Lock()
			r.spans = append(r.spans, s)
			r.mu.Unlock()
		},
	})
}

func (r *spanRecorder) snapshot() []obs.SpanData {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]obs.SpanData, len(r.spans))
	copy(out, r.spans)
	return out
}

func findSpan(t *testing.T, spans []obs.SpanData, name string) obs.SpanData {
	t.Helper()
	for _, s := range spans {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("span %q not found in %+v", name, spans)
	return obs.SpanData{}
}

func attrMap(attrs []obs.Attr) map[string]obs.Attr {
	m := make(map[string]obs.Attr, len(attrs))
	for _, a := range attrs {
		m[a.Key] = a
	}
	return m
}

func assertNoSecretInSpans(t *testing.T, spans []obs.SpanData, secret string) {
	t.Helper()
	for _, s := range spans {
		if strings.Contains(s.Name, secret) || strings.Contains(s.ErrMsg, secret) {
			t.Fatalf("secret %q leaked in span header %+v", secret, s)
		}
		for _, a := range s.Attrs {
			if strings.Contains(a.Key, secret) || strings.Contains(a.Str, secret) {
				t.Fatalf("secret %q leaked in span %q attr %+v", secret, s.Name, a)
			}
		}
	}
}

func TestDriveAndToolSpansAndNoArgsLeak(t *testing.T) {
	t.Parallel()
	const (
		parentTrace = "4bf92f3577b34da6a3ce929d0e0e4736"
		parentSpan  = "00f067aa0ba902b7"
		parentTP    = "00-" + parentTrace + "-" + parentSpan + "-01"
		secretArg   = "super-secret-token-xyz-999"
	)
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{calls: []schema.ToolCall{call("c1", "read", `{"token":"`+secretArg+`"}`)}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"},
		)
		var rec spanRecorder
		h.tracer = rec.tracer(h.clock)

		var gotExec kernel.ExecID
		var toolCtxSC obs.SpanContext
		h.tool("read", idem, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			gotExec = inv.Scope.Exec
			toolCtxSC = obs.SpanContextOf(ctx)
			return reply("ok")(ctx, inv)
		})

		ctx := obs.WithRemoteTraceParent(t.Context(), parentTP)
		res, err := h.drive(ctx, false)
		if err != nil {
			t.Fatalf("Drive: %v", err)
		}
		if res.Kind != app.Ended || res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("Drive = %+v", res)
		}

		spans := rec.snapshot()
		assertNoSecretInSpans(t, spans, secretArg)

		driveSpan := findSpan(t, spans, "run.drive")
		if driveSpan.Kind != obs.SpanKindInternal {
			t.Fatalf("run.drive kind = %v, want Internal", driveSpan.Kind)
		}
		if driveSpan.TraceID != parentTrace || driveSpan.ParentSpanID != parentSpan {
			t.Fatalf("run.drive trace/parent = %s/%s, want %s/%s", driveSpan.TraceID, driveSpan.ParentSpanID, parentTrace, parentSpan)
		}
		if driveSpan.Err {
			t.Fatalf("run.drive Err = true (%q), want false", driveSpan.ErrMsg)
		}
		da := attrMap(driveSpan.Attrs)
		if da["mochy.run.id"].Str != "r1" || da["mochy.branch.id"].Str != "b1" ||
			da["mochy.run.compact_only"].Bool || da["mochy.run.result_kind"].Str != string(app.Ended) {
			t.Fatalf("run.drive attrs = %+v", da)
		}

		toolSpan := findSpan(t, spans, "tool.read")
		if toolSpan.Kind != obs.SpanKindInternal {
			t.Fatalf("tool.read kind = %v, want Internal", toolSpan.Kind)
		}
		if toolSpan.TraceID != parentTrace || toolSpan.ParentSpanID != driveSpan.SpanID {
			t.Fatalf("tool.read trace/parent = %s/%s, want %s/%s", toolSpan.TraceID, toolSpan.ParentSpanID, parentTrace, driveSpan.SpanID)
		}
		if toolCtxSC.TraceID != toolSpan.TraceID || toolCtxSC.SpanID != toolSpan.SpanID {
			t.Fatalf("tool ctx span = %+v, want %s/%s", toolCtxSC, toolSpan.TraceID, toolSpan.SpanID)
		}
		if toolSpan.Err {
			t.Fatalf("tool.read Err = true (%q), want false", toolSpan.ErrMsg)
		}
		ta := attrMap(toolSpan.Attrs)
		if ta["mochy.tool.name"].Str != "read" || ta["mochy.exec.id"].Str != string(gotExec) ||
			ta["mochy.tool.is_error"].Bool || ta["mochy.tool.deferred"].Bool {
			t.Fatalf("tool.read attrs = %+v", ta)
		}
	})
}

func TestToolSpanRecordsErrorOutcomeAndPanic(t *testing.T) {
	t.Parallel()
	const secretArg = "secret-in-panicking-call"
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{calls: []schema.ToolCall{
				call("c1", "failtool", `{"secret":"`+secretArg+`"}`),
				call("c2", "panictool", `{"secret":"`+secretArg+`"}`),
			}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"},
		)
		var rec spanRecorder
		h.tracer = rec.tracer(h.clock)

		h.tool("failtool", idem, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			return callOut("bad input", true), nil
		})
		h.tool("panictool", idem, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			panic("boom")
		})

		h.mustDrive(app.Ended)

		spans := rec.snapshot()
		assertNoSecretInSpans(t, spans, secretArg)

		for _, name := range []string{"tool.failtool", "tool.panictool"} {
			s := findSpan(t, spans, name)
			if !s.Err || s.ErrMsg != "tool_error" {
				t.Fatalf("%s err = %v/%q, want true/tool_error", name, s.Err, s.ErrMsg)
			}
			a := attrMap(s.Attrs)
			if !a["mochy.tool.is_error"].Bool || a["mochy.tool.deferred"].Bool {
				t.Fatalf("%s attrs = %+v", name, a)
			}
		}
	})
}

func TestToolAndDriveSpansRecordInfraAndOutcomeFailures(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{calls: []schema.ToolCall{call("c1", "broken", `{}`)}, stop: "tool_calls"})
		var rec spanRecorder
		h.tracer = rec.tracer(h.clock)

		h.tool("broken", idem, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			return toolrt.Outcome{}, errInfra
		})
		if _, err := h.drive(t.Context(), false); !errors.Is(err, errInfra) {
			t.Fatalf("Drive err = %v, want %v", err, errInfra)
		}
		spans := rec.snapshot()
		toolSpan := findSpan(t, spans, "tool.broken")
		if !toolSpan.Err || !strings.Contains(toolSpan.ErrMsg, errInfra.Error()) {
			t.Fatalf("tool.broken err = %v/%q, want infra error", toolSpan.Err, toolSpan.ErrMsg)
		}
		driveSpan := findSpan(t, spans, "run.drive")
		if !driveSpan.Err || !strings.Contains(driveSpan.ErrMsg, errInfra.Error()) {
			t.Fatalf("run.drive err = %v/%q, want infra error", driveSpan.Err, driveSpan.ErrMsg)
		}
	})

	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{text: "unused", stop: "stop"})
		var rec spanRecorder
		h.tracer = rec.tracer(h.clock)
		h.spec = func(s *app.AttemptSpec) {
			s.Hidden = true
			s.SourceKind = "memory"
			s.Config.Selection = tool.Selection{Mode: "agent", Groups: []string{"fs"}}
		}
		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeFailed {
			t.Fatalf("outcome = %+v, want failed", res.Outcome)
		}
		driveSpan := findSpan(t, rec.snapshot(), "run.drive")
		if !driveSpan.Err {
			t.Fatalf("run.drive Err = false for OutcomeFailed, want true")
		}
		da := attrMap(driveSpan.Attrs)
		if da["mochy.run.result_kind"].Str != string(app.Ended) {
			t.Fatalf("run.drive result_kind = %q, want %q", da["mochy.run.result_kind"].Str, app.Ended)
		}
	})
}

func TestDeferredBackgroundPropagatesTraceParent(t *testing.T) {
	t.Parallel()
	const parentTP = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{calls: []schema.ToolCall{call("c1", "bg", `{"cmd":"sleep"}`)}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"},
		)
		var rec spanRecorder
		h.tracer = rec.tracer(h.clock)

		var bgExec kernel.ExecID
		h.tool("bg", tool.Traits{Idempotent: tool.Yes, Yieldable: tool.Yes, ConcurrentSafe: tool.No}, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			bgExec = inv.Exec
			o := callOut("running", false)
			o.Deferred = &tool.Deferred{Kind: tool.DeferBackground, Exec: inv.Exec, Pos: inv.Pos, Handle: []byte("h1")}
			return o, nil
		})

		ctx := obs.WithRemoteTraceParent(t.Context(), parentTP)
		res, err := h.drive(ctx, false)
		if err != nil {
			t.Fatalf("Drive: %v", err)
		}
		if res.Kind != app.Ended {
			t.Fatalf("Drive kind = %s, want ended", res.Kind)
		}

		spans := rec.snapshot()
		driveSpan := findSpan(t, spans, "run.drive")
		toolSpan := findSpan(t, spans, "tool.bg")
		ta := attrMap(toolSpan.Attrs)
		if !ta["mochy.tool.deferred"].Bool || ta["mochy.tool.is_error"].Bool || toolSpan.Err {
			t.Fatalf("tool.bg span = %+v", toolSpan)
		}

		item, _, err := h.mem.d.Work.Get(t.Context(), workapp.RefKey(toolsapp.KindAwait, workdomain.DedupeKey(bgExec)))
		if err != nil {
			t.Fatalf("Work.Get(tools.await): %v", err)
		}
		wantTP := obs.FormatTraceParent(obs.SpanContext{
			TraceID: driveSpan.TraceID,
			SpanID:  driveSpan.SpanID,
			Flags:   obs.TraceFlagSampled,
		})
		if gotTP := toolsapp.AwaitTraceParent(item.Payload()); gotTP != wantTP {
			t.Fatalf("tools.await TraceParent = %q, want %q", gotTP, wantTP)
		}
	})
}
