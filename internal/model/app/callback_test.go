package app_test

import (
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/app"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

func TestRoutedAttemptsMatchUsageAndUpstream(t *testing.T) {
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
		usage := &canaryUsage{}
		router := e.realRouter(t, modelsql.NewRoutes(e.db), app.UsageLog{Begin: e.usage, Finish: usage}, app.NewCredentials(e.sealer, nil, nil, e.sealer))
		lease := storetest.TakeOver(t, e.db, kernel.WriterKey("branch"), true)
		replies, err := router.RunInternal(ctx, []*llm.Message{llm.UserMessage("hi")}, app.InternalRun{
			Spec:   app.CallSpec{Owner: owner, Branch: "branch", Run: "run", Root: "run", Model: m.ID, Purpose: "chat", Lease: lease},
			Direct: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		var content string
		if len(replies) > 0 {
			content = replies[len(replies)-1].Content
		}
		var failed, ok int
		for _, f := range usage.finishes {
			if f.Failure != nil {
				failed++
			} else {
				ok++
			}
		}
		if content != "ok" || len(up.Requests()) != 2 || len(usage.finishes) != 2 || failed != 1 || ok != 1 {
			t.Fatalf("reply=%q requests=%d finishes=%+v (failed=%d ok=%d)", content, len(up.Requests()), usage.finishes, failed, ok)
		}
	})
}
