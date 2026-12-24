package wire

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

// officialBody is GET /v1/providers/official of the difftest deployment
// with the channel at position (null: unplaced).
func officialBody(position string) string {
	return `{"channels":[{"id":"managed:difftest","name":"difftest","label":"","models":["difftest-model"],` +
		`"balance":null,"position":` + position + `}]}`
}

// GET /v1/providers/official lists the deployment's channels in the old
// shape: the managed: id, name, label, the catalog models each serves, a
// null balance for a channel without credits, and the channel's place in
// the owner's order, which the own providers' positions share: null until
// the owner places it. Without a deployment it is the old body of no
// channels. Ports old TestListOfficialChannels and
// TestReorderPlacesOfficialChannel: each id takes its index in the
// reorder, the official channel's included, wherever it is; a list
// without it removes its position.
func TestCompatOfficialChannels(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		none := newModelsRig(t, db, nil)
		if r := none.do(t, "alice", http.MethodGet, "/v1/providers/official", nil).want(t, "no deployment", http.StatusOK); r.raw != `{"channels":[]}` {
			t.Fatalf("no deployment: %s", r.raw)
		}
		g := newModelsRig(t, db, difftestDeploy())
		official := func(step, want string) {
			t.Helper()
			if r := g.do(t, "bob", http.MethodGet, "/v1/providers/official", nil).want(t, step, http.StatusOK); r.raw != officialBody(want) {
				t.Fatalf("%s: %s\nwant %s", step, r.raw, officialBody(want))
			}
		}
		official("never placed", "null")
		for _, id := range []string{"aihubmix", "openrouter"} {
			g.do(t, "bob", http.MethodPost, "/v1/providers", provider(id, "openai")).want(t, "create "+id, http.StatusCreated)
		}
		reorder := func(ids ...string) {
			t.Helper()
			g.do(t, "bob", http.MethodPost, "/v1/providers/reorder", map[string]any{"ids": ids}).want(t, "reorder", http.StatusNoContent)
		}
		reorder("aihubmix", "managed:difftest", "openrouter")
		official("middle", "1")
		ps := g.do(t, "bob", http.MethodGet, "/v1/providers", nil)
		if len(ps.list) != 2 || ps.list[1].(map[string]any)["id"] != "openrouter" || ps.list[1].(map[string]any)["position"] != 2.0 {
			t.Fatalf("providers share the order's positions: %s", ps.raw)
		}
		reorder("managed:difftest", "openrouter", "aihubmix")
		official("front", "0")
		reorder("openrouter", "aihubmix")
		official("omitted", "null")
		// Neither an unknown id, nor a list missing an own provider, nor the
		// official channel twice is an order; none changes the stored one.
		reorder("managed:difftest", "aihubmix", "openrouter")
		for _, ids := range [][]string{
			{"aihubmix", "managed:other", "openrouter"},
			{"aihubmix", "openrouter", "mine"},
			{"openrouter", "managed:difftest"},
			{"managed:difftest", "aihubmix", "managed:difftest", "openrouter"},
		} {
			g.do(t, "bob", http.MethodPost, "/v1/providers/reorder", map[string]any{"ids": ids}).want(t, "refused", http.StatusBadRequest)
		}
		official("after refused reorders", "0")
		g.do(t, "bob", http.MethodPost, "/v1/providers/reset", nil).want(t, "reset", http.StatusOK)
		official("after reset", "null")
	})
}

// Ports TestCreateProviderRejectsOfficialID: a user's provider cannot take
// an official channel's id, or the order could not tell the two apart;
// the bare configuration id is not one.
func TestCompatCreateProviderRejectsOfficialID(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		g := newModelsRig(t, db, difftestDeploy())
		g.do(t, "bob", http.MethodPost, "/v1/providers", provider("managed:difftest", "openai")).want(t, "official id", http.StatusConflict)
		g.do(t, "bob", http.MethodPost, "/v1/providers", provider("difftest", "openai")).want(t, "own id", http.StatusCreated)
		if ps := g.do(t, "bob", http.MethodGet, "/v1/providers", nil); len(ps.list) != 1 {
			t.Fatalf("providers after the refused create: %s", ps.raw)
		}
	})
}

// creditedDeploy is upDeploy with a balance of grant credits per owner and
// the default model priced at 2 credits per million input tokens and 8 per
// million output tokens.
func creditedDeploy(up *fakeoai.Server, grant float64) *DeployConfig {
	d := upDeploy(up)
	d.Channels[0].Grant = &grant
	d.Channels[0].Models[0].Input, d.Channels[0].Models[0].Output = 2, 8
	return d
}

// The deployment's channel with credits over the real services: listing
// it grants the balance; each run on it is admitted against the balance,
// charged what it used in the Tx that records it, and shown on the next
// listing; once spent, the next run is refused before the upstream sees
// it and ends credits_exhausted with the channel's text.
func TestCompatOfficialBalance(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		used := &fakeoai.Usage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5} // 3×2 + 2×8 = 22 µ
		up := fakeoai.New(t, fakeoai.Reply{Content: []string{"a"}, Usage: used}, fakeoai.Reply{Content: []string{"b"}, Usage: used})
		p := newCompatProcWith(t, db, Options{Deploy: creditedDeploy(up, 0.00003)})
		p.start()
		balance := func(want float64) {
			t.Helper()
			var out struct{ Channels []struct{ Balance *float64 } }
			p.call(http.MethodGet, "/api/v1/providers/official", nil, http.StatusOK, &out)
			if len(out.Channels) != 1 || out.Channels[0].Balance == nil || *out.Channels[0].Balance != want {
				t.Fatalf("balance %+v, want %v", out, want)
			}
		}
		balance(usagedomain.Credits(30))
		for i, want := range []int64{30 - 22, 30 - 44} {
			if fs := p.chatWith(fmt.Sprintf("run-credit-%d", i), nil); fs[len(fs)-1].typ() != "RUN_FINISHED" {
				t.Fatalf("run %d ends %v", i, types(fs))
			}
			balance(usagedomain.Credits(want))
		}
		fs := p.chatWith("run-credit-spent", nil)
		end := fs[len(fs)-1]
		if end.typ() != "RUN_ERROR" || end.ev["code"] != "credits_exhausted" || end.ev["message"] != "该渠道余额已用完" {
			t.Fatalf("spent run ends %v (%v)", end.ev, types(fs))
		}
		if n := len(up.Requests()); n != 2 {
			t.Fatalf("upstream saw %d requests", n)
		}
	})
}

// Ports old TestManualCreditsFailureWaitsForASwitch over the real
// services: switching by hand, an official channel out of credits stops
// the run on its first call, with the channel failed and another left and
// nothing sent; continuing with a switch runs on the user's own channel.
func TestCompatManualCreditsFailureWaitsForASwitch(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		official := fakeoai.New(t)
		own := fakeoai.New(t, fakeoai.Text("own answer"))
		d := creditedDeploy(official, 0)
		d.DefaultModels = []DeployModel{{ID: "up-model", Name: "Up"}}
		p := newCompatProcWith(t, db, Options{Deploy: d})
		p.start()
		p.call(http.MethodPost, "/api/v1/providers", map[string]any{"id": "mine", "name": "Mine", "base_url": own.URL(),
			"supported_formats": []string{"openai"}, "api_key": "sk-mine"}, http.StatusCreated, nil)
		p.call(http.MethodPost, "/api/v1/providers/mine/bindings", map[string]any{"model_id": "up-model"}, http.StatusCreated, nil)
		p.call(http.MethodPost, "/api/v1/providers/reorder", map[string]any{"ids": []string{"managed:up", "mine"}},
			http.StatusNoContent, nil)
		putPrefs(t, p, `{"manual_channel_switch":true}`, http.StatusOK)

		fs := p.chatWith("run-manual-credits", nil)
		stops := customsOf(fs, "run_stopped")
		if len(stops) != 1 || stops[0]["kind"] != "channel_failed" || stops[0]["provider_id"] != "managed:up" ||
			stops[0]["failure_kind"] != "credits_exhausted" || stops[0]["error"] != "该渠道余额已用完" {
			t.Fatalf("run_stopped %v (%v)", stops, types(fs))
		}
		if end := fs[len(fs)-1]; end.typ() != "RUN_ERROR" || end.ev["code"] != "credits_exhausted" || end.ev["message"] != stops[0]["error"] {
			t.Fatalf("ends %v, the stop said %v", end.ev, stops[0]["error"])
		}
		session, _ := fs[0].ev["sessionId"].(string)
		cont := map[string]any{"runId": "run-manual-switch", "sessionId": session, "continue": true, "switchChannel": true,
			"messages": []any{}}
		fs = p.open(p.request(http.MethodPost, "/api/v1/chat", cont)).rest()
		if end := fs[len(fs)-1]; end.typ() != "RUN_FINISHED" || len(customsOf(fs, "run_stopped")) != 0 {
			t.Fatalf("continue ends %v (%v)", end.ev, types(fs))
		}
		if len(official.Requests()) != 0 || len(own.Requests()) != 1 {
			t.Fatalf("requests official=%d own=%d", len(official.Requests()), len(own.Requests()))
		}
	})
}
