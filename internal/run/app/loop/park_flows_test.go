package loop_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

func TestParallelDelegationWaitsForAll(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{calls: []llm.ToolCall{call("a", "delegate", `{"task":"a"}`), call("b", "delegate", `{"task":"b"}`)}}, turn{text: "done"})
		h.tool("delegate", delegator, deferring(tool.DeferDelegation))
		h.mustDrive(app.Parked)
		node := h.mem.Nodes()[1].ID
		h.mem.SetResult(domain.ExecOf("r1", domain.CallKey{Node: node}), domain.Settlement{Kind: domain.SettleDelegation, Payload: "A complete"})
		h.mustDrive(app.Parked)
		if h.model.calls() != 1 {
			t.Fatal("model ran while B was pending")
		}
		if results := h.results(); len(results) != 1 || results[0] != "A complete" {
			t.Fatalf("first settlement %v", results)
		}
		h.mem.SetResult(domain.ExecOf("r1", domain.CallKey{Node: node, Ordinal: 1}), domain.Settlement{Kind: domain.SettleDelegation, Payload: "Task was stopped by the user.", IsError: true})
		h.mustDrive(app.Ended)
		got := map[string][]string{}
		for _, n := range h.mem.Nodes() {
			if n.Msg.Role == llm.Tool {
				got[n.Msg.ToolCallID] = append(got[n.Msg.ToolCallID], n.Msg.Content)
			}
		}
		if len(got["a"]) != 1 || got["a"][0] != "A complete" || len(got["b"]) != 1 || got["b"][0] != "Task was stopped by the user." || h.model.calls() != 2 {
			t.Fatalf("results %v, model calls %d", got, h.model.calls())
		}
	})
}

func TestQuestionSurvivesYield(t *testing.T) {
	t.Parallel()
	matrix.Reopen(t, migrations, "", func(t *testing.T, open func(*testing.T) store.DB) {
		h := newHarnessOn(t, open(t), turn{calls: []llm.ToolCall{call("q", "ask", "{}")}}, turn{text: "answered"})
		h.tool("ask", asker, deferring(tool.DeferQuestion))
		h.ports = func(p *app.Ports) { p.Settlements = app.Settlements{Inbox: h.mem.d.Stores.Inbox, Exec: h.mem.d.Exec} }
		h.mustDrive(app.Parked)
		drain := make(chan struct{})
		close(drain)
		spec := app.AttemptSpec{Run: "r1", Exec: "rx1", Owner: "o1", Tree: "t1", Branch: "b1", RootRun: "r1", Lease: h.mem.TakeLease()}
		res, err := h.driver().Drive(t.Context(), app.DriveInput{Spec: spec, Drain: drain})
		if err != nil || res.Kind != app.Yielded {
			t.Fatalf("drain %+v, %v", res, err)
		}
		peer := h.mem.d.DB
		if peer.Engine() == store.EnginePG {
			peer = open(t)
		}
		h.mem.d = newFx(t, peer)
		qs, err := h.mem.d.Stores.Questions().PendingUnder(t.Context(), principal, "r1")
		if err != nil || len(qs) != 1 {
			t.Fatalf("peer pending questions %v: %v", qs, err)
		}
		if _, err := h.mem.d.Stores.Questions().Answer(t.Context(), principal, qs[0].Question.ID(), inboxdomain.Answer{Selections: []inboxdomain.Selection{{Labels: []string{"a"}}}}); err != nil {
			t.Fatal(err)
		}
		h.mustDrive(app.Ended)
		if h.model.calls() != 2 {
			t.Fatalf("model calls %d", h.model.calls())
		}
	})
}

func TestTurnAndNoticeDuringToolClaimedOnce(t *testing.T) {
	t.Parallel()
	harnessesBoth(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{calls: []llm.ToolCall{call("read", "read", "{}")}}, turn{text: "done"})
		started, release := make(chan struct{}), make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		h.tool("read", idem, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			close(started)
			select {
			case <-release:
				return reply("file")(ctx, inv)
			case <-ctx.Done():
				return toolrt.Outcome{}, ctx.Err()
			}
		})
		wait := h.driveAsync(t.Context())
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatal("tool did not start")
		}
		errs := make(chan error, 2)
		for _, kind := range []inboxdomain.ItemKind{inboxdomain.Turn, inboxdomain.TaskNotice} {
			go func() {
				errs <- h.mem.stores().InTx(t.Context(), func(ctx context.Context, tx store.Tx, l *actapp.Listing) error {
					content := inboxdomain.Content{Text: "arrived " + string(kind)}
					if kind == inboxdomain.TaskNotice {
						content.Notice = inboxdomain.Notice{Source: "background_task:task", Status: "completed"}
					}
					_, _, err := inboxapp.EnqueueIn(ctx, h.mem.d.Inbox.Bind(tx, inboxapp.Listed{List: l}), time.Now(), inboxapp.NewItem{Owner: "o1", Branch: "b1", Kind: kind, Mode: inboxdomain.NextCall, Key: inboxdomain.IdempotencyKey(kind), Content: content})
					return err
				})
			}()
		}
		for range 2 {
			if err := <-errs; err != nil {
				t.Fatal(err)
			}
		}
		unblock()
		if res, err := wait(); err != nil || res.Kind != app.Ended {
			t.Fatalf("drive %+v, %v", res, err)
		}
		for _, kind := range []inboxdomain.ItemKind{inboxdomain.Turn, inboxdomain.TaskNotice} {
			count := 0
			for _, m := range h.model.input(1) {
				count += strings.Count(m.Content, "arrived "+string(kind))
			}
			if count != 1 {
				t.Fatalf("%s appears %d times in next model input", kind, count)
			}
		}
		pending, err := h.mem.d.Inbox.Queue(t.Context(), kernel.OwnerID("o1"), "b1")
		if err != nil || len(pending) != 0 {
			t.Fatalf("pending %v, %v", pending, err)
		}
	})
}
