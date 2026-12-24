package app_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/callbacks"
	"github.com/cloudwego/eino/components"
	"github.com/cloudwego/eino/schema"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

func TestRoutedCallbacksMatchAttempts(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		ctx, owner := t.Context(), newOwner()
		up := fakeoai.New(t, fakeoai.Fail(503, "busy"), fakeoai.Text("ok"))
		scope := domain.OwnerScope(owner)
		ch, err := e.channels.Create(ctx, app.CreateChannelInput{Scope: scope, Name: "channel", BaseURL: up.URL(), Format: domain.FormatOpenAI, Location: server, Key: app.Key{Plain: kernel.NewSecret("sk-fixture")}})
		if err != nil {
			t.Fatal(err)
		}
		m, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: scope, Key: "chat", Name: "Chat"})
		if err != nil {
			t.Fatal(err)
		}
		m = bind(t, e, owner, m, ch.ID, "chat")
		router := e.realRouter(t, modelsql.NewRoutes(e.db), app.UsageLog{Begin: e.usage, Finish: discardFinish{}}, app.NewCredentials(e.sealer, nil, nil, e.sealer))
		lease := storetest.TakeOver(t, e.db, kernel.WriterKey("branch"), true)
		bound, err := router.Bind(ctx, app.CallSpec{Owner: owner, Branch: "branch", Run: "run", Root: "run", Model: m.ID, Purpose: "chat", Lease: lease})
		if err != nil {
			t.Fatal(err)
		}
		defer bound.Release()
		var starts, ends, failures atomic.Int32
		handler := callbacks.NewHandlerBuilder().
			OnStartFn(func(ctx context.Context, info *callbacks.RunInfo, _ callbacks.CallbackInput) context.Context {
				if info.Component == components.ComponentOfChatModel {
					starts.Add(1)
				}
				return ctx
			}).
			OnEndFn(func(ctx context.Context, info *callbacks.RunInfo, _ callbacks.CallbackOutput) context.Context {
				if info.Component == components.ComponentOfChatModel {
					ends.Add(1)
				}
				return ctx
			}).
			OnErrorFn(func(ctx context.Context, info *callbacks.RunInfo, _ error) context.Context {
				if info.Component == components.ComponentOfChatModel {
					failures.Add(1)
				}
				return ctx
			}).Build()
		agent, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{Name: "chat", Description: "chat", Model: bound.Model, ModelFailoverConfig: bound.Failover})
		if err != nil {
			t.Fatal(err)
		}
		it := adk.NewRunner(ctx, adk.RunnerConfig{Agent: agent}).Run(ctx, []*schema.Message{schema.UserMessage("hi")}, adk.WithCallbacks(handler))
		var content string
		for {
			event, ok := it.Next()
			if !ok {
				break
			}
			if event.Err != nil {
				t.Fatal(event.Err)
			}
			if event.Output != nil && event.Output.MessageOutput != nil {
				msg, err := event.Output.MessageOutput.GetMessage()
				if err != nil {
					t.Fatal(err)
				}
				content = msg.Content
			}
		}
		if content != "ok" || len(up.Requests()) != 2 || starts.Load() != 2 || ends.Load() != 1 || failures.Load() != 1 {
			t.Fatalf("reply=%q requests=%d callbacks=%d/%d/%d", content, len(up.Requests()), starts.Load(), ends.Load(), failures.Load())
		}
	})
}
