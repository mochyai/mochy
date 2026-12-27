package app_test

import (
	"context"
	"testing"
	"time"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// awaiting records call 0 of run "1" as backgrounded and claims its
// tools.await item, as work's claim does.
func awaiting(t *testing.T, d fx) (loopapp.Write, kernel.ExecID, workapp.AttemptInput) {
	t.Helper()
	w, _ := claimed(t, d, "1", time.Minute)
	return awaitingRun(t, d, w)
}

func awaitingRun(t *testing.T, d fx, w loopapp.Write) (loopapp.Write, kernel.ExecID, workapp.AttemptInput) {
	t.Helper()
	rs := adopted(t, d, &w, 1)
	r := &rs[0]
	r.Effect, r.Node = loopapp.EffectBackground, result(w, *r, "running in background", false)
	r.Deferred = &tool.Deferred{Kind: tool.DeferBackground, Exec: r.Exec, Pos: r.Key.Pos(), Handle: []byte("h1")}
	if _, err := writes(d).RecordResults(ctx, w, rs); err != nil {
		t.Fatal(err)
	}
	it, _, err := d.Work.Get(ctx, workapp.RefKey(toolsapp.KindAwait, workdomain.DedupeKey(r.Exec)))
	if err != nil {
		t.Fatal(err)
	}
	s, _ := kinds(toolsapp.KindAwait)
	in, err := acquireItem(t, d.DB, d.Work, it, time.Now(), s)
	if err != nil {
		t.Fatal(err)
	}
	return w, r.Exec, in
}

// complete runs the tools.await job of exec, whose call returns text,
// under in's lease: tools continues the call, run commits its end.
func complete(d fx, w loopapp.Write, exec kernel.ExecID, in workapp.AttemptInput, text string, isErr bool) error {
	return awaitJob(d.Stores, execapp.NewToolExecs(d.Exec), returns(text, isErr), d.Exec).Run(ctx, awaitPayloadOf(w, exec), in.Lease, nil)
}

// awaitJob is the tools.await job on s, continuing calls with await.
func awaitJob(s runapp.Stores, streams toolsapp.ExecStreams, await toolrt.AwaitFunc, stops toolsapp.ExecStops) *runapp.Awaits {
	return runapp.NewAwaits(toolsapp.NewAwaitBackground(streams, await, stops), s)
}

// awaitPayloadOf is the tools.await payload of exec, a call of w's run.
func awaitPayloadOf(w loopapp.Write, exec kernel.ExecID) toolsapp.AwaitPayload {
	return toolsapp.AwaitPayload{Scope: toolrt.AwaitScope{Owner: owner, Run: w.Ref.Run, Exec: exec},
		Deferred: tool.Deferred{Kind: tool.DeferBackground, Exec: exec}}
}

// returns is a continuation whose call ends with text.
func returns(text string, isErr bool) toolrt.AwaitFunc {
	return func(context.Context, toolrt.AwaitScope, tool.Deferred, toolrt.Emitter) (toolrt.Outcome, error) {
		r := &llm.ToolResult{Parts: []llm.ToolOutputPart{{Type: llm.ToolPartTypeText, Text: text}}}
		return toolrt.Outcome{Result: r, IsError: isErr}, nil
	}
}
