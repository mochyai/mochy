package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/app/credtest"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	usagedata "github.com/mochyai/mochy/internal/usage/data"
)

type customReader struct {
	probeRes       domain.ProbeResult
	balance        *domain.ChannelBalance
	balanceAdapter string
	balanceErr     error
	lastTarget     app.ProbeChannel
}

func (r *customReader) Probe(_ context.Context, c app.ProbeChannel) domain.ProbeResult {
	r.lastTarget = c
	return r.probeRes
}

func (r *customReader) Balance(_ context.Context, c app.ProbeChannel) (*domain.ChannelBalance, string, error) {
	r.lastTarget = c
	return r.balance, r.balanceAdapter, r.balanceErr
}

func TestExtendedErrorMappings(t *testing.T) {
	t.Parallel()
	f := newFakes()
	f.channels.err = domain.ErrInvalidEndpoints
	w := do(t, f.handler(), alice, "GET", "/channels", "")
	if w.Code != http.StatusUnprocessableEntity || errorOf(t, w).Code != "invalid_endpoints" {
		t.Fatalf("ErrInvalidEndpoints: %d %s", w.Code, w.Body)
	}

	f.channels.err = domain.ErrNoBalance
	w = do(t, f.handler(), alice, "GET", "/channels", "")
	if w.Code != http.StatusNotFound || errorOf(t, w).Code != "no_balance" {
		t.Fatalf("ErrNoBalance: %d %s", w.Code, w.Body)
	}

	f.channels.err = &domain.ProbeError{Kind: domain.ProbeAuth, Status: 401}
	w = do(t, f.handler(), alice, "GET", "/channels", "")
	if w.Code != http.StatusBadGateway {
		t.Fatalf("ProbeError status = %d", w.Code)
	}
	var pb probeErrorBody
	if err := json.Unmarshal(w.Body.Bytes(), &pb); err != nil {
		t.Fatal(err)
	}
	if pb.Code != "upstream_auth" || pb.Kind != domain.ProbeAuth || pb.Status != 401 {
		t.Fatalf("ProbeError body = %+v", pb)
	}
}

func TestModelSettingsAndLargeBody(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{modelsql.Migrations()}, func(t *testing.T, db store.DB) {
		chans, cat, routes := modelsql.NewChannels(db), modelsql.NewCatalog(db), modelsql.NewRoutes(db)
		settingsRepo := modelsql.NewSettings(db)
		sealed := credtest.NewMemory()
		creds := app.NewCredentials(sealed, envCreds{}, nil, sealed)
		catalogSvc := app.NewCatalog(cat, chans, routes)
		h := newTestMux(Services{
			Channels: app.NewChannels(chans, creds, nil),
			Catalog:  catalogSvc,
			Router:   app.NewRouter(routes, routes, readySender{}, nil, creds, nil, app.UsageLog{}, true, app.WithClock(wallclock.Clock{})),
			Settings: app.NewSettings(settingsRepo, app.WithCatalog(catalogSvc), app.WithClock(wallclock.Clock{})),
		})

		w := do(t, h, nil, "GET", "/model/settings", "")
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("unauth GET /model/settings = %d", w.Code)
		}
		w = do(t, h, alice, "GET", "/model/settings", "")
		if w.Code != http.StatusOK || jsonOf[modelSettingsJSON](t, w).ManualChannelSwitch {
			t.Fatalf("default GET /model/settings = %d %s", w.Code, w.Body)
		}
		w = do(t, h, alice, "PUT", "/model/settings", `{}`)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("empty PUT /model/settings = %d", w.Code)
		}
		w = do(t, h, alice, "PUT", "/model/settings", `{"manual_channel_switch":true,"extra":1}`)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("unknown field PUT /model/settings = %d", w.Code)
		}
		w = do(t, h, alice, "PUT", "/model/settings", `{"manual_channel_switch":true}`)
		if w.Code != http.StatusOK || !jsonOf[modelSettingsJSON](t, w).ManualChannelSwitch {
			t.Fatalf("PUT /model/settings = %d %s", w.Code, w.Body)
		}
		w = do(t, h, alice, "GET", "/model/settings", "")
		if w.Code != http.StatusOK || !jsonOf[modelSettingsJSON](t, w).ManualChannelSwitch {
			t.Fatalf("re-read GET /model/settings = %d %s", w.Code, w.Body)
		}

		// Create an image-capable model and a text-only model to verify default_image_model validation and partial updates.
		w = do(t, h, alice, "POST", "/catalog", `{"key":"gemini-3-pro-image","name":"Nano Banana Pro"}`)
		if w.Code != http.StatusCreated {
			t.Fatalf("POST /catalog image = %d %s", w.Code, w.Body)
		}
		imgID := jsonOf[struct {
			ID string `json:"id"`
		}](t, w).ID
		w = do(t, h, alice, "POST", "/catalog", `{"key":"txt-one","name":"Txt One"}`)
		if w.Code != http.StatusCreated {
			t.Fatalf("POST /catalog text = %d %s", w.Code, w.Body)
		}
		w = do(t, h, alice, "PUT", "/model/settings", `{"default_image_model":"txt-one"}`)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("non-image default_image_model = %d %s", w.Code, w.Body)
		}
		w = do(t, h, alice, "PUT", "/model/settings", `{"default_image_model":"missing-model"}`)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("missing default_image_model = %d %s", w.Code, w.Body)
		}
		// Setting by catalog ID canonicalizes to client key and preserves manual_channel_switch=true.
		w = do(t, h, alice, "PUT", "/model/settings", fmt.Sprintf(`{"default_image_model":%q}`, imgID))
		if w.Code != http.StatusOK {
			t.Fatalf("PUT default_image_model = %d %s", w.Code, w.Body)
		}
		got := jsonOf[modelSettingsJSON](t, w)
		if !got.ManualChannelSwitch || got.DefaultImageModel != "gemini-3-pro-image" {
			t.Fatalf("PUT default_image_model got %+v, want manual=true default_image_model=gemini-3-pro-image", got)
		}
		// Updating manual_channel_switch alone preserves default_image_model.
		w = do(t, h, alice, "PUT", "/model/settings", `{"manual_channel_switch":false}`)
		if w.Code != http.StatusOK {
			t.Fatalf("PUT manual_channel_switch = %d %s", w.Code, w.Body)
		}
		got = jsonOf[modelSettingsJSON](t, w)
		if got.ManualChannelSwitch || got.DefaultImageModel != "gemini-3-pro-image" {
			t.Fatalf("PUT manual_channel_switch got %+v, want manual=false default_image_model=gemini-3-pro-image", got)
		}
		// Clearing with empty string succeeds.
		w = do(t, h, alice, "PUT", "/model/settings", `{"default_image_model":""}`)
		if w.Code != http.StatusOK || jsonOf[modelSettingsJSON](t, w).DefaultImageModel != "" {
			t.Fatalf("clear default_image_model = %d %s", w.Code, w.Body)
		}

		// Large body > 1 MiB accepted under 16 MiB write cap.
		bigDesc := strings.Repeat("x", 2<<20)
		payload, err := json.Marshal(map[string]any{"key": "big-model", "name": "Big", "description": bigDesc})
		if err != nil {
			t.Fatal(err)
		}
		w = do(t, h, alice, "POST", "/catalog", string(payload))
		if w.Code != http.StatusCreated {
			t.Fatalf("2 MiB POST /catalog = %d %s", w.Code, w.Body)
		}
	})
}

func TestCatalogChannelsBindingsAndOfficialFlow(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{modelsql.Migrations(), usagedata.Migrations()}, func(t *testing.T, db store.DB) {
		chans, cat, routes := modelsql.NewChannels(db), modelsql.NewCatalog(db), modelsql.NewRoutes(db)
		settingsRepo := modelsql.NewSettings(db)
		sealed := credtest.NewMemory()
		creds := app.NewCredentials(sealed, envCreds{}, nil, sealed)

		grant := 5.0
		deploy := app.NewDeployment("", nil, nil, []app.SystemChannel{
			{
				ID: "official", Name: "Official", Label: "官方", Grant: &grant,
				BaseURL: "https://official.example/v1", Format: domain.FormatOpenAI,
				Key:    kernel.NewSecret("sk-official-1234"),
				Models: []app.SystemListing{{Model: "official-only-model", Upstream: "official-only-model"}},
			},
		})
		sysChans, err := app.NewSystemChannels(deploy.Channels, []byte("test-hash-key"))
		if err != nil {
			t.Fatal(err)
		}
		opts := []app.Option{
			app.WithDefaults(app.NewDefaults(deploy.Defaults, settingsRepo)),
			app.WithSystem(sysChans),
			app.WithClock(wallclock.Clock{}),
		}
		reader := &customReader{
			probeRes: domain.ProbeResult{
				Auth:   domain.ProbeAuthResult("ok"),
				Models: []domain.ChannelModel{{ID: "gpt-6", Name: "GPT 6"}},
				Balance: &domain.ChannelBalance{
					Kind: domain.BalanceAccount, Amount: "12.50", Currency: "USD",
				},
			},
			balance: &domain.ChannelBalance{Kind: domain.BalanceAccount, Amount: "12.50", Currency: "USD"},
		}
		h := newTestMux(Services{
			Channels:       app.NewChannels(chans, creds, nil, opts...),
			Catalog:        app.NewCatalog(cat, chans, routes, opts...),
			Router:         app.NewRouter(routes, routes, readySender{}, nil, creds, nil, app.UsageLog{}, true, opts...),
			Remote:         app.NewProbe(chans, creds, reader, nil, opts...),
			Settings:       app.NewSettings(settingsRepo, opts...),
			Balance:        usageapp.NewBalance(db, usagedata.Bind),
			OfficialModels: deploy.OfficialModels,
		})

		// Reserved channel client key -> 409.
		w := do(t, h, alice, "POST", "/channels",
			`{"client_key":"managed:official","name":"Fake","base_url":"https://api.deepseek.com","formats":["openai"],"location":{"kind":"server"},"no_key":true}`)
		if w.Code != http.StatusConflict || errorOf(t, w).Code != "reserved_key" {
			t.Fatalf("reserved key = %d %s", w.Code, w.Body)
		}

		// Keyless channel with canonical openairesponses + endpoints + preset_id.
		w = do(t, h, alice, "POST", "/channels",
			`{"client_key":"ds-1","name":"DeepSeek","base_url":"https://api.deepseek.com","formats":["openai","openairesponses"],"endpoints":{"openai":{"mode":"base","url":"https://api.deepseek.com/v1"}},"location":{"kind":"server"},"no_key":true,"inline_images":true,"enabled":false}`)
		if w.Code != http.StatusCreated {
			t.Fatalf("create keyless channel = %d %s", w.Code, w.Body)
		}
		ch := jsonOf[channelJSON](t, w)
		if ch.Key != "ds-1" || ch.HasKey || ch.State != domain.StateDisabled || !ch.InlineImages || ch.PresetID != "deepseek" {
			t.Fatalf("created channel = %+v", ch)
		}

		// Atomic PATCH: rename, enable, set key, then clear key.
		w = do(t, h, alice, "PATCH", "/channels/"+string(ch.ID),
			fmt.Sprintf(`{"version":%d,"name":"DeepSeek Pro","enabled":true,"key":{"plain":"sk-live-1234"}}`, ch.Version))
		if w.Code != http.StatusOK {
			t.Fatalf("PATCH channel = %d %s", w.Code, w.Body)
		}
		ch = jsonOf[channelJSON](t, w)
		if ch.Name != "DeepSeek Pro" || ch.State != domain.StateEnabled || !ch.HasKey {
			t.Fatalf("patched channel = %+v", ch)
		}

		// Extended POST /catalog + PATCH /catalog/{id} with tri-state thinking_levels and priority.
		w = do(t, h, alice, "POST", "/catalog",
			`{"key":"custom-1","name":"Custom One","description":"desc","context_window":64000,"thinking_levels":["low","high"]}`)
		if w.Code != http.StatusCreated {
			t.Fatalf("POST /catalog extended = %d %s", w.Code, w.Body)
		}
		m := jsonOf[modelJSON](t, w)
		if m.Key != "custom-1" || m.Description != "desc" || m.ContextWindow != 64000 || len(m.ThinkingLevels) != 2 {
			t.Fatalf("created model = %+v", m)
		}

		// Bind with formats subset, update binding formats, then unbind specific upstream.
		w = do(t, h, alice, "POST", "/catalog/"+string(m.ID)+"/bind",
			fmt.Sprintf(`{"version":%d,"channel":%q,"upstream":"custom-up","formats":["openai"]}`, m.Version, ch.ID))
		if w.Code != http.StatusOK {
			t.Fatalf("bind upstream = %d %s", w.Code, w.Body)
		}
		m = jsonOf[modelJSON](t, w)
		w = do(t, h, alice, "PUT", "/catalog/"+string(m.ID)+"/bindings",
			fmt.Sprintf(`{"version":%d,"channel":%q,"upstream":"custom-up","formats":["openai","openairesponses"]}`, m.Version, ch.ID))
		if w.Code != http.StatusOK {
			t.Fatalf("set binding formats = %d %s", w.Code, w.Body)
		}
		m = jsonOf[modelJSON](t, w)

		// PATCH model: priority + revert thinking_levels to null + clear context_window.
		w = do(t, h, alice, "PATCH", "/catalog/"+string(m.ID),
			fmt.Sprintf(`{"version":%d,"name":"Custom Renamed","context_window":0,"thinking_levels":null,"priority":{"enabled":true,"order":[{"channel":"ds-1","upstream":"custom-up"}]}}`, m.Version))
		if w.Code != http.StatusOK {
			t.Fatalf("PATCH /catalog = %d %s", w.Code, w.Body)
		}
		m = jsonOf[modelJSON](t, w)
		if m.Name != "Custom Renamed" || m.ContextWindow != 0 || m.ThinkingLevels != nil || !m.Priority.Enabled || len(m.Priority.Order) != 1 || m.Priority.Order[0].Key != "ds-1" {
			t.Fatalf("patched model = %+v", m)
		}

		// GET /models lists full ModelView including official_only flag.
		w = do(t, h, alice, "GET", "/models", "")
		if w.Code != http.StatusOK {
			t.Fatalf("GET /models = %d %s", w.Code, w.Body)
		}
		listed := jsonOf[[]modelEntryJSON](t, w)
		foundCustom, foundOfficial := false, false
		for _, e := range listed {
			if e.Key == "custom-1" {
				foundCustom = e.Description == "desc" && e.Priority.Enabled && e.Version == m.Version && !e.OfficialOnly
			}
			if e.Key == "official-only-model" {
				foundOfficial = e.OfficialOnly
			}
		}
		if !foundCustom || !foundOfficial {
			t.Fatalf("GET /models flags custom=%v official=%v", foundCustom, foundOfficial)
		}

		// Route preview by client key.
		w = do(t, h, alice, "GET", "/models/custom-1/route-preview", "")
		if w.Code != http.StatusOK {
			t.Fatalf("route-preview by key = %d %s", w.Code, w.Body)
		}
		if len(jsonOf[previewJSON](t, w).Hops) == 0 {
			t.Fatalf("expected hops on route-preview")
		}

		// Unlinked bindings CRUD on channel.
		w = do(t, h, alice, "POST", "/channels/"+string(ch.ID)+"/unlinked",
			fmt.Sprintf(`{"version":%d,"upstream":"orphan-1","formats":["openai"]}`, ch.Version))
		if w.Code != http.StatusCreated {
			t.Fatalf("POST unlinked = %d %s", w.Code, w.Body)
		}
		ch = jsonOf[channelJSON](t, w)
		if len(ch.Unlinked) != 1 || len(ch.Bindings) != 1 {
			t.Fatalf("channel unlinked/bindings = %+v / %+v", ch.Unlinked, ch.Bindings)
		}
		w = do(t, h, alice, "PUT", "/channels/"+string(ch.ID)+"/unlinked",
			fmt.Sprintf(`{"version":%d,"upstream":"orphan-1","formats":["openai","openairesponses"]}`, ch.Version))
		if w.Code != http.StatusOK {
			t.Fatalf("PUT unlinked = %d %s", w.Code, w.Body)
		}
		ch = jsonOf[channelJSON](t, w)
		w = do(t, h, alice, "DELETE", fmt.Sprintf("/channels/%s/unlinked?version=%d&upstream=orphan-1", ch.ID, ch.Version), "")
		if w.Code != http.StatusOK {
			t.Fatalf("DELETE unlinked = %d %s", w.Code, w.Body)
		}
		ch = jsonOf[channelJSON](t, w)
		if len(ch.Unlinked) != 0 {
			t.Fatalf("expected unlinked removed, got %+v", ch.Unlinked)
		}

		// Clear key via PATCH.
		w = do(t, h, alice, "PATCH", "/channels/"+string(ch.ID),
			fmt.Sprintf(`{"version":%d,"clear_key":true}`, ch.Version))
		if w.Code != http.StatusOK || jsonOf[channelJSON](t, w).HasKey {
			t.Fatalf("clear_key = %d %s", w.Code, w.Body)
		}

		// Official channels grant initial credits + reorder channels + presets.
		w = do(t, h, alice, "GET", "/channels/official", "")
		if w.Code != http.StatusOK {
			t.Fatalf("GET /channels/official = %d %s", w.Code, w.Body)
		}
		off := jsonOf[struct {
			Channels []officialChannelJSON `json:"channels"`
		}](t, w)
		if len(off.Channels) != 1 || off.Channels[0].Balance == nil || *off.Channels[0].Balance != 5 {
			t.Fatalf("official channels = %+v", off.Channels)
		}

		w = do(t, h, alice, "POST", "/channels/reorder", `{"ids":["managed:official","ds-1"]}`)
		if w.Code != http.StatusNoContent {
			t.Fatalf("POST /channels/reorder = %d %s", w.Code, w.Body)
		}
		w = do(t, h, alice, "GET", "/channels", "")
		chList := jsonOf[[]channelJSON](t, w)
		if len(chList) != 1 || chList[0].Position != 1 {
			t.Fatalf("reordered channel position = %+v", chList)
		}

		w = do(t, h, alice, "GET", "/channels/presets", "")
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "private, max-age=3600" {
			t.Fatalf("GET /channels/presets = %d cc=%q", w.Code, w.Header().Get("Cache-Control"))
		}
		if strings.Contains(w.Body.String(), `"openai-response"`) {
			t.Fatalf("presets emitted legacy openai-response format")
		}

		w = do(t, h, alice, "GET", "/models/presets", "")
		if w.Code != http.StatusOK {
			t.Fatalf("GET /models/presets = %d %s", w.Code, w.Body)
		}
		if len(jsonOf[[]modelPresetJSON](t, w)) == 0 {
			t.Fatalf("expected non-empty model presets")
		}

		reader.probeRes.Models = []domain.ChannelModel{{ID: "vendor/Custom1-latest"}}
		// Probe saved channel, override key, draft probe, browser draft 422, and balance.
		w = do(t, h, alice, "POST", "/channels/probe", fmt.Sprintf(`{"channel":%q,"api_key":"sk-override"}`, ch.ID))
		if w.Code != http.StatusOK {
			t.Fatalf("probe saved = %d %s", w.Code, w.Body)
		}
		pr := jsonOf[probeResultJSON](t, w)
		if pr.Auth != domain.ProbeAuthResult("ok") || len(pr.Models) != 1 || pr.Balance == nil || reader.lastTarget.Key.Reveal() != "sk-override" {
			t.Fatalf("probe result = %+v, key=%q", pr, reader.lastTarget.Key.Reveal())
		}
		if pr.Models[0].Match == nil || *pr.Models[0].Match != "custom-1" {
			t.Fatalf("probe did not suggest the user key: %+v", pr.Models)
		}
		for id, want := range map[string]string{"Vendor/CUSTOM1:free": "custom-1", "custom-1-mini": "", "official-only-model": ""} {
			w = do(t, h, alice, "POST", "/models/match", fmt.Sprintf(`{"upstream":%q}`, id))
			if w.Code != http.StatusOK || jsonOf[map[string]string](t, w)["match"] != want {
				t.Fatalf("match %q = %d %s", id, w.Code, w.Body)
			}
		}
		w = do(t, h, alice, "POST", "/channels/probe", `{"base_url":"https://api.openai.com/v1","formats":["openai","openairesponses"],"api_key":"sk-draft","location":{"kind":"server"}}`)
		if w.Code != http.StatusOK {
			t.Fatalf("probe draft = %d %s", w.Code, w.Body)
		}
		w = do(t, h, alice, "POST", "/channels/probe", `{"base_url":"https://api.openai.com/v1","location":{"kind":"browser"}}`)
		if w.Code != http.StatusUnprocessableEntity || errorOf(t, w).Code != "client_executor_disabled" {
			t.Fatalf("probe browser draft = %d %s", w.Code, w.Body)
		}

		// Set key back so balance succeeds, then test balance & 502 ProbeError.
		ch = jsonOf[channelJSON](t, do(t, h, alice, "PUT", "/channels/"+string(ch.ID)+"/key",
			fmt.Sprintf(`{"version":%d,"key":{"plain":"sk-bal-1234"}}`, ch.Version+1)))
		w = do(t, h, alice, "GET", "/channels/"+string(ch.ID)+"/balance", "")
		if w.Code != http.StatusOK || jsonOf[balanceJSON](t, w).Amount != "12.50" {
			t.Fatalf("GET balance = %d %s", w.Code, w.Body)
		}
		reader.balanceErr = &domain.ProbeError{Kind: domain.ProbeQuota, Status: 402}
		w = do(t, h, alice, "GET", "/channels/"+string(ch.ID)+"/balance", "")
		if w.Code != http.StatusBadGateway || jsonOf[probeErrorBody](t, w).Kind != domain.ProbeQuota {
			t.Fatalf("GET balance 502 = %d %s", w.Code, w.Body)
		}

		edit := fmt.Sprintf(`{"from":{"model":%q,"version":%d,"upstream":"custom-up"},"to":{"model":%q,"version":%d,"upstream":"vendor/mod"},"formats":["openai"]}`, m.ID, m.Version, m.ID, m.Version)
		path := "/channels/" + string(ch.ID) + "/binding"
		if w = do(t, h, admin, "PUT", path, edit); w.Code != http.StatusNotFound {
			t.Fatalf("foreign channel: %d %s", w.Code, w.Body)
		}
		w = do(t, h, alice, "PUT", path, edit)
		versions := jsonOf[map[string]int](t, w)
		if w.Code != http.StatusOK || versions["from_version"] != m.Version+1 || versions["to_version"] != m.Version+1 {
			t.Fatalf("edit: %d %s", w.Code, w.Body)
		}
		if w = do(t, h, alice, "PUT", path, edit); w.Code != http.StatusConflict {
			t.Fatalf("stale edit: %d %s", w.Code, w.Body)
		}
		w = do(t, h, alice, "GET", "/models/custom-1/route-preview", "")
		hops := jsonOf[previewJSON](t, w).Hops
		if len(hops) != 1 || hops[0].Upstream != "vendor/mod" {
			t.Fatalf("renamed route: %d %s", w.Code, w.Body)
		}
		// Unbind upstream, reorder catalog, reset catalog & reset channels.
		w = do(t, h, alice, "POST", "/catalog/"+string(m.ID)+"/unbind",
			fmt.Sprintf(`{"version":%d,"channel":%q,"upstream":"vendor/mod"}`, versions["to_version"], ch.ID))
		if w.Code != http.StatusOK || len(jsonOf[modelJSON](t, w).Bindings) != 0 {
			t.Fatalf("unbind upstream = %d %s", w.Code, w.Body)
		}

		var keys []string
		for _, e := range listed {
			if !e.OfficialOnly {
				keys = append(keys, e.Key)
			}
		}
		slices.Reverse(keys)
		reorderPayload, _ := json.Marshal(map[string]any{"ids": keys})
		w = do(t, h, alice, "POST", "/catalog/reorder", string(reorderPayload))
		if w.Code != http.StatusNoContent {
			t.Fatalf("POST /catalog/reorder = %d %s", w.Code, w.Body)
		}
		w = do(t, h, alice, "POST", "/catalog/reset", "")
		if w.Code != http.StatusOK || len(jsonOf[[]modelEntryJSON](t, w)) == 0 {
			t.Fatalf("POST /catalog/reset = %d %s", w.Code, w.Body)
		}
		w = do(t, h, alice, "POST", "/channels/reset", "")
		if w.Code != http.StatusOK {
			t.Fatalf("POST /channels/reset = %d %s", w.Code, w.Body)
		}
	})
}

func TestAdminCatalogPartialPriorityPatchPreservesUnsetFields(t *testing.T) {
	t.Parallel()
	e := newFakes()
	h := e.handler()
	e.seedChannel(t, domain.SystemScope(), "sys-ch-1", 1, domain.StateEnabled)
	e.seedChannel(t, domain.SystemScope(), "sys-ch-2", 1, domain.StateEnabled)

	w := do(t, h, admin, "POST", "/admin/catalog",
		`{"key":"sys-m1","name":"System Model","description":"system desc","priority":{"enabled":true,"order":[{"channel":"sys-ch-1","upstream":"up-1"}]}}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("POST /admin/catalog = %d %s", w.Code, w.Body)
	}
	m := jsonOf[modelJSON](t, w)
	if !m.Priority.Enabled || len(m.Priority.Order) != 1 || m.Priority.Order[0].Channel != "sys-ch-1" {
		t.Fatalf("created system model = %+v", m)
	}

	// Bind one channel to the system model and verify GET /models preserves
	// full system-scope metadata (description, priority, bindings, version).
	w = do(t, h, admin, "POST", "/admin/catalog/"+string(m.ID)+"/bind",
		fmt.Sprintf(`{"version":%d,"channel":"sys-ch-1","upstream":"up-1"}`, m.Version))
	if w.Code != http.StatusOK {
		t.Fatalf("bind system model = %d %s", w.Code, w.Body)
	}
	m = jsonOf[modelJSON](t, w)
	w = do(t, h, alice, "GET", "/models", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /models = %d %s", w.Code, w.Body)
	}
	var sysEntry *modelEntryJSON
	for _, entry := range jsonOf[[]modelEntryJSON](t, w) {
		if entry.ID == m.ID {
			e := entry
			sysEntry = &e
			break
		}
	}
	if sysEntry == nil || sysEntry.Description != "system desc" || !sysEntry.Priority.Enabled ||
		len(sysEntry.Bindings) != 1 || sysEntry.Version != m.Version {
		t.Fatalf("GET /models system entry = %+v, want full metadata/bindings/version=%d", sysEntry, m.Version)
	}

	// Patch only priority.enabled -> existing priority.order must survive.
	w = do(t, h, admin, "PATCH", "/admin/catalog/"+string(m.ID),
		fmt.Sprintf(`{"version":%d,"priority":{"enabled":false}}`, m.Version))
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH enabled only = %d %s", w.Code, w.Body)
	}
	m = jsonOf[modelJSON](t, w)
	if m.Priority.Enabled || len(m.Priority.Order) != 1 || m.Priority.Order[0].Channel != "sys-ch-1" || m.Priority.Order[0].Upstream != "up-1" {
		t.Fatalf("after enabled-only patch: priority = %+v", m.Priority)
	}

	// Enable again and then patch only priority.order -> enabled=true must survive.
	w = do(t, h, admin, "PATCH", "/admin/catalog/"+string(m.ID),
		fmt.Sprintf(`{"version":%d,"priority":{"enabled":true}}`, m.Version))
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH re-enable = %d %s", w.Code, w.Body)
	}
	m = jsonOf[modelJSON](t, w)

	listCallsBefore := len(e.channels.calls)
	w = do(t, h, admin, "PATCH", "/admin/catalog/"+string(m.ID),
		fmt.Sprintf(`{"version":%d,"priority":{"order":[{"channel":"sys-ch-2","upstream":"up-2"}]}}`, m.Version))
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH order only = %d %s", w.Code, w.Body)
	}
	if gotCalls := len(e.channels.calls) - listCallsBefore; gotCalls != 1 {
		t.Fatalf("PATCH priority.order loaded channels %d times, want 1", gotCalls)
	}
	m = jsonOf[modelJSON](t, w)
	if !m.Priority.Enabled || len(m.Priority.Order) != 1 || m.Priority.Order[0].Channel != "sys-ch-2" || m.Priority.Order[0].Upstream != "up-2" {
		t.Fatalf("after order-only patch: priority = %+v", m.Priority)
	}
}
