package probe

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/model/domain"
)

// DeepSeek, as recorded with a real key: its list carries names, context
// windows and output limits; its balance judges the key too.
func TestProbeDeepSeek(t *testing.T) {
	u := newUpstream(t, map[string]reply{
		"/v1/models":       {200, fixture(t, "ds_models.json")},
		"/v1/user/balance": {200, fixture(t, "ds_balance.json")},
	})
	got := newReader(&sender{}).Probe(t.Context(), channel(t, u, "deepseek", "sk-test"))
	if got.Auth != domain.AuthOK || got.Error != nil || got.ModelsError != nil {
		t.Fatalf("auth %s error %+v models_error %+v", got.Auth, got.Error, got.ModelsError)
	}
	if ids(got.Models) != "deepseek-flash,deepseek-v4-pro" {
		t.Fatalf("models %s", ids(got.Models))
	}
	m := got.Models[0]
	if m.Name != "DeepSeek-V4.1-Flash" || m.ContextWindow != 1048576 || m.MaxOutput != 393216 || m.PriceIn != nil {
		t.Fatalf("model %+v", m)
	}
	if b := got.Balance; b == nil || b.Kind != domain.BalanceAccount || b.Amount != "79.37" || b.Currency != "CNY" || b.Low {
		t.Fatalf("balance %+v", got.Balance)
	}
	if h, _ := u.got("/v1/models"); h.Get("Authorization") != "Bearer sk-test" {
		t.Fatalf("list sent without the key")
	}
}

// A refused key: DeepSeek's real 401 on both its list and its balance.
func TestProbeRefusedKey(t *testing.T) {
	bad := fixture(t, "ds_bad.json")
	u := newUpstream(t, map[string]reply{"/v1/models": {401, bad}, "/v1/user/balance": {401, bad}})
	got := newReader(&sender{}).Probe(t.Context(), channel(t, u, "deepseek", "sk-bad"))
	refused := &domain.ProbeError{Kind: domain.ProbeAuth, Status: 401}
	want := domain.ProbeResult{Auth: domain.AuthInvalid, Error: refused, Models: []domain.ChannelModel{}, ModelsError: refused}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

// OpenRouter's list is public: read without the key (it judges nothing),
// prices per million tokens, free when both are 0, a negative price dropped.
func TestProbeOpenRouterList(t *testing.T) {
	u := newUpstream(t, map[string]reply{"/v1/models": {200, fixture(t, "openrouter_models.json")}})
	got := newReader(&sender{}).Probe(t.Context(), channel(t, u, "openrouter", ""))
	if got.Auth != domain.AuthUnknown || got.Error != nil || len(got.Models) != 3 {
		t.Fatalf("auth %s error %+v models %s", got.Auth, got.Error, ids(got.Models))
	}
	by := map[string]domain.ChannelModel{}
	for _, m := range got.Models {
		by[m.ID] = m
	}
	paid := by["anthropic/claude-haiku-5.5"]
	if paid.PriceIn == nil || *paid.PriceIn != 0.1 || *paid.PriceOut != 0.5 || paid.PriceCurrency != "USD" || paid.Free || paid.ContextWindow == 0 || paid.Name == "" {
		t.Fatalf("priced model %+v", paid)
	}
	free := 0
	for id, m := range by {
		switch {
		case strings.HasPrefix(id, "typesafe/"):
			if m.PriceIn != nil || m.Free {
				t.Fatalf("negative price kept: %+v", m)
			}
		case m.Free:
			free++
			if *m.PriceIn != 0 || *m.PriceOut != 0 {
				t.Fatalf("free model priced: %+v", m)
			}
		}
	}
	if free != 1 {
		t.Fatalf("%d free models, want 1", free)
	}
	if h, _ := u.got("/v1/models"); h.Get("Authorization") != "" {
		t.Fatal("the public list was sent the key")
	}
}

// AiHubMix answers its list for any key, so the check judges the key: the
// real 401 for a bad one, 200 for a good one. The key's own list is filled
// in from the public catalog; non-LLMs it names are left out.
func TestProbePublicCatalogEnrichment(t *testing.T) {
	for _, tt := range []struct {
		name, check string
		status      int
		auth        domain.ProbeAuthResult
	}{
		{"good key", fixture(t, "ahm_sub.json"), 200, domain.AuthOK},
		{"bad key", fixture(t, "ahm_sub_bad.json"), 401, domain.AuthInvalid},
	} {
		t.Run(tt.name, func(t *testing.T) {
			u := newUpstream(t, map[string]reply{
				"/v1/models":                         {200, fixture(t, "aihubmix_key_models.json")},
				"/api/v1/models":                     {200, fixture(t, "aihubmix_catalog.json")},
				"/v1/dashboard/billing/subscription": {tt.status, tt.check},
			})
			got := newReader(&sender{}).Probe(t.Context(), channel(t, u, "aihubmix", "sk-test"))
			if got.Auth != tt.auth || got.Balance != nil || got.ModelsError != nil {
				t.Fatalf("auth %s balance %+v models_error %+v", got.Auth, got.Balance, got.ModelsError)
			}
			if ids(got.Models) != "auto,crouton-alpha-free,gemini-2.5-pro-search,gpt-6.1-terra" {
				t.Fatalf("models %s", ids(got.Models))
			}
			terra := got.Models[3]
			if terra.Name != "GPT 6.1 Terra" || terra.ContextWindow != 1050000 || terra.MaxOutput != 128000 || *terra.PriceIn != 1 || *terra.PriceOut != 5 {
				t.Fatalf("enriched %+v", terra)
			}
			if unknown := got.Models[1]; unknown.Name != "" || unknown.PriceIn != nil {
				t.Fatalf("a model the catalog lacks was changed: %+v", unknown)
			}
			if h, _ := u.got("/api/v1/models"); h.Get("Authorization") != "" {
				t.Fatal("the public catalog was sent the key")
			}
		})
	}
}

// The public catalog is read once for every reader's probes for ten
// minutes, on the reader's clock.
func TestPublicCatalogCached(t *testing.T) {
	u := newUpstream(t, map[string]reply{
		"/v1/models":     {200, fixture(t, "aihubmix_key_models.json")},
		"/api/v1/models": {200, fixture(t, "aihubmix_catalog.json")},
	})
	r := newReader(&sender{})
	c := channel(t, u, "aihubmix", "sk-test")
	catalogHits := func() int {
		u.mu.Lock()
		defer u.mu.Unlock()
		n := 0
		for _, h := range u.hits {
			if h.path == "/api/v1/models" {
				n++
			}
		}
		return n
	}
	r.Probe(t.Context(), c)
	r.Probe(t.Context(), c)
	if n := catalogHits(); n != 1 {
		t.Fatalf("catalog read %d times within its ttl", n)
	}
	r.clock.(interface{ AdvanceTo(time.Time) }).AdvanceTo(r.clock.Now().Add(catalogTTL))
	r.Probe(t.Context(), c)
	if n := catalogHits(); n != 2 {
		t.Fatalf("catalog read %d times after its ttl", n)
	}
}

func TestUnknownBalanceSchemaDoesNotPanic(t *testing.T) {
	t.Parallel()
	u := newUpstream(t, map[string]reply{
		"/v1/models": {200, fixture(t, "ds_models.json")},
	})
	c := channel(t, u, "deepseek", "sk-test")
	c.Preset.BalanceSchema = "unknown_future_schema"
	c.Preset.BalancePath = "/v1/user/balance"

	r := newReader(&sender{})
	got := r.Probe(t.Context(), c)
	if got.Auth != domain.AuthOK || got.Balance != nil || got.Error != nil {
		t.Fatalf("Probe with unknown balance_schema = %+v, want AuthOK and nil balance", got)
	}
	if _, _, err := r.Balance(t.Context(), c); !errors.Is(err, domain.ErrNoBalance) {
		t.Fatalf("Balance with unknown balance_schema err = %v, want ErrNoBalance", err)
	}
}

func TestPublicCatalogCacheIsolatedByOriginAndPath(t *testing.T) {
	t.Parallel()
	catA := `{"data":[{"model_id":"m1","model_name":"Origin A","types":"llm","context_length":100000}]}`
	catB := `{"data":[{"model_id":"m1","model_name":"Origin B","types":"llm","context_length":200000}]}`
	catPath2 := `{"data":[{"model_id":"m1","model_name":"Alt Path","types":"llm","context_length":300000}]}`
	keyList := `{"data":[{"id":"m1"}]}`

	uA := newUpstream(t, map[string]reply{
		"/v1/models":       {200, keyList},
		"/api/v1/models":   {200, catA},
		"/api/v2/catalogs": {200, catPath2},
	})
	uB := newUpstream(t, map[string]reply{
		"/v1/models":     {200, keyList},
		"/api/v1/models": {200, catB},
	})

	r := newReader(&sender{})
	const sharedKey = "sk-shared"
	cA := channel(t, uA, "aihubmix", sharedKey)
	cA.Preset.Check = ""
	cB := channel(t, uB, "aihubmix", sharedKey)
	cB.Preset.Check = ""
	cA2 := channel(t, uA, "aihubmix", sharedKey)
	cA2.Preset.Check = ""
	cA2.Preset.CatalogPath = "/api/v2/catalogs"

	gotA := r.Probe(t.Context(), cA)
	gotB := r.Probe(t.Context(), cB)
	gotA2 := r.Probe(t.Context(), cA2)

	if len(gotA.Models) != 1 || gotA.Models[0].Name != "Origin A" || gotA.Models[0].ContextWindow != 100000 {
		t.Fatalf("origin A models = %+v", gotA.Models)
	}
	if len(gotB.Models) != 1 || gotB.Models[0].Name != "Origin B" || gotB.Models[0].ContextWindow != 200000 {
		t.Fatalf("origin B models = %+v (cache leaked across origin)", gotB.Models)
	}
	if len(gotA2.Models) != 1 || gotA2.Models[0].Name != "Alt Path" || gotA2.Models[0].ContextWindow != 300000 {
		t.Fatalf("alt path models = %+v (cache leaked across catalog path)", gotA2.Models)
	}
}

func TestProbeAnthropicListBrowserDirectAccessHeader(t *testing.T) {
	t.Parallel()
	const listBody = `{"data":[{"type":"model","id":"claude-sonnet-4-5","display_name":"Claude Sonnet 4.5"}]}`

	uBrowser := newUpstream(t, map[string]reply{"/v1/models?limit=1000": {200, listBody}})
	cBrowser := withFormats(t, channel(t, uBrowser, "", "sk-ant-test"), domain.FormatAnthropic)
	cBrowser.Channel = testChannel(t, uBrowser.URL, []domain.Format{domain.FormatAnthropic}, domain.Endpoints{})
	cBrowser.Target = egress.Target{Location: egress.LocationBrowser, Owner: "o"}
	got := newReader(&sender{}).Probe(t.Context(), cBrowser)
	if got.Auth != domain.AuthOK || ids(got.Models) != "claude-sonnet-4-5" {
		t.Fatalf("browser list probe = %+v", got)
	}
	h, ok := uBrowser.got("/v1/models?limit=1000")
	if !ok {
		t.Fatal("missing request")
	}
	if h.Get("Anthropic-Dangerous-Direct-Browser-Access") != "true" {
		t.Fatalf("browser list header = %q, want true", h.Get("Anthropic-Dangerous-Direct-Browser-Access"))
	}

	uServer := newUpstream(t, map[string]reply{"/v1/models?limit=1000": {200, listBody}})
	cServer := withFormats(t, channel(t, uServer, "", "sk-ant-test"), domain.FormatAnthropic)
	cServer.Channel = testChannel(t, uServer.URL, []domain.Format{domain.FormatAnthropic}, domain.Endpoints{})
	cServer.Target = egress.Target{Location: egress.LocationServer, Owner: "o"}
	newReader(&sender{}).Probe(t.Context(), cServer)
	hServer, ok := uServer.got("/v1/models?limit=1000")
	if !ok {
		t.Fatal("missing server request")
	}
	if hServer.Get("Anthropic-Dangerous-Direct-Browser-Access") != "" {
		t.Fatalf("server list should not send browser header, got %q", hServer.Get("Anthropic-Dangerous-Direct-Browser-Access"))
	}
}
