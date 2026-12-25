package wiretest

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

// The grant survives a new Stack: spending the last credits advances the
// route to the owner's channel, and rebuilding does not fund it again.
func TestOfficialCreditsLifecycleAcrossRestart(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		used := &fakeoai.Usage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5}
		official := fakeoai.New(t, fakeoai.Reply{Content: []string{"first"}, Usage: used}, fakeoai.Reply{Content: []string{"second"}, Usage: used})
		own := fakeoai.New(t, fakeoai.Text("own before restart"), fakeoai.Text("own after restart"))
		deploy := upDeploy(official)
		grant := 0.00003
		deploy.Channels[0].Grant = &grant
		deploy.Channels[0].Models[0].Input, deploy.Channels[0].Models[0].Output = 2, 8
		deploy.DefaultModels = []wire.DeployModel{{ID: "up-model", Name: "Up"}}
		balance := func(t *testing.T, p *wireProc, micro int64) {
			t.Helper()
			var out struct{ Channels []struct{ Balance *float64 } }
			p.call(http.MethodGet, "/api/channels/official", nil, http.StatusOK, &out)
			if len(out.Channels) != 1 || out.Channels[0].Balance == nil || *out.Channels[0].Balance != usagedomain.Credits(micro) {
				t.Fatalf("balance %+v, want %d microcredits", out, micro)
			}
		}
		chat := func(t *testing.T, p *wireProc, key string) {
			t.Helper()
			p.send("", agentChat(key, "hello"))
		}
		t.Run("spend and fall back", func(t *testing.T) {
			p := newWireProcWith(t, db, wire.Options{Deploy: deploy})
			p.start()
			var ch struct {
				ID string `json:"id"`
			}
			p.call(http.MethodPost, "/api/channels", map[string]any{
				"client_key": "mine",
				"name":       "Mine",
				"base_url":   own.URL(),
				"format":     "openai",
				"formats":    []string{"openai"},
				"location":   map[string]any{"kind": "server"},
				"key":        map[string]any{"plain": "sk-own"},
			}, http.StatusCreated, &ch)
			var models []struct {
				ID      string `json:"id"`
				Key     string `json:"key"`
				Version int    `json:"version"`
			}
			p.call(http.MethodGet, "/api/models", nil, http.StatusOK, &models)
			at := slices.IndexFunc(models, func(m struct {
				ID      string `json:"id"`
				Key     string `json:"key"`
				Version int    `json:"version"`
			}) bool {
				return m.Key == "up-model"
			})
			if at < 0 {
				t.Fatalf("missing up-model in catalog %+v", models)
			}
			p.call(http.MethodPost, "/api/catalog/"+models[at].ID+"/bind", map[string]any{
				"version":  models[at].Version,
				"channel":  ch.ID,
				"upstream": "up-model",
			}, http.StatusOK, nil)
			p.call(http.MethodPost, "/api/channels/reorder", map[string]any{"ids": []string{"managed:up", "mine"}}, http.StatusNoContent, nil)
			balance(t, p, 30)
			for i, micro := range []int64{8, -14, -14} {
				chat(t, p, fmt.Sprintf("credit-%d", i))
				balance(t, p, micro)
			}
			if len(official.Requests()) != 2 || len(own.Requests()) != 1 {
				t.Fatalf("requests official=%d own=%d", len(official.Requests()), len(own.Requests()))
			}
		})
		t.Run("rebuild", func(t *testing.T) {
			p := newWireProcWith(t, db, wire.Options{Deploy: deploy})
			p.start()
			balance(t, p, -14)
			chat(t, p, "credit-after-restart")
			balance(t, p, -14)
			if len(official.Requests()) != 2 || len(own.Requests()) != 2 {
				t.Fatalf("requests official=%d own=%d", len(official.Requests()), len(own.Requests()))
			}
			var got, charged int64
			err := db.Read(t.Context(), func(_ context.Context, s store.Snapshot) error {
				q := query.Of(s)
				if err := q.QueryRow(`SELECT balance FROM usage_balances WHERE channel_id = 'managed:up'`).Scan(&got); err != nil {
					return err
				}
				return q.QueryRow(`SELECT SUM((input * price_input + output * price_output) / 1000000) FROM usage_records WHERE channel_id = 'managed:up'`).Scan(&charged)
			})
			if err != nil {
				t.Fatal(err)
			}
			if charged != 44 || got != 30-charged {
				t.Fatalf("balance %d, grant 30, charged %d", got, charged)
			}
		})
	})
}
