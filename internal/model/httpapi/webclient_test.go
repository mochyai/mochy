package httpapi

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"testing"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/model/domain"
)

var updateWebProvider = flag.Bool("update-web-provider", false, "rewrite the web client's model and channel list responses")

// webProviderFile is what the model list, the built-in catalog and the
// channel list answer. The web client's tests read it and map these bodies,
// so a renamed or dropped field fails there; it lives here so that a change
// to it from either side runs this test too.
var webProviderFile = filepath.Join("testdata", "web-provider.json")

// The model list covers a text model with its own ladder, limits,
// compaction, a binding and a priority order; an image model whose
// capabilities come from the built-in catalog; and a model only the
// deployment's official channels serve. Of the built-in catalog it keeps
// the first text and the first image preset, so adding a built-in model
// leaves the file alone. The channel list covers a server channel with a
// key and a bound model, a disabled channel on a machine with an endpoint
// override, a routing override and an upstream no model uses, and a channel
// the browser calls with inline images.
func TestModelResponsesForTheWebClient(t *testing.T) {
	t.Parallel()
	f := newFakes()
	f.services.OfficialModels = []string{"official-model"}
	h := f.handler()
	owner := domain.OwnerScope(alice.Owner)
	f.seedChannel(t, owner, "ch_1", 1, domain.StateEnabled)
	f.seedModel("mdl_1", owner, 3, domain.ModelBinding{Channel: "ch_1", Upstream: "model-a-2026"})
	f.seedModel("mdl_2", owner, 1)
	f.seedModel("mdl_3", owner, 1)
	slow := 20
	f.channels.seed(domain.ChannelSnapshot{
		ID: "ch_2", Scope: owner, Name: "on-machine", BaseURL: "http://localhost:11434/v1",
		Format: domain.FormatOpenAI, Formats: []domain.Format{domain.FormatOpenAI},
		Location:  domain.Location{Kind: egressdomain.LocationMachine, Machine: "m_1"},
		Endpoints: domain.Endpoints{domain.FormatOpenAI: {Mode: domain.EndpointFull, URL: "http://localhost:11434/v1/chat/completions"}},
		Routing:   domain.RoutingOverrides{SlowTTFTSec: &slow},
		Unlinked:  []domain.UnlinkedBinding{{Upstream: "local-model"}},
		Cred:      domain.Credential{Ref: domain.CredentialRef{Kind: domain.RefNone}},
		State:     domain.StateDisabled, Version: 2,
	})
	f.channels.seed(domain.ChannelSnapshot{
		ID: "ch_3", Scope: owner, Name: "in-browser", BaseURL: "http://localhost:8080/v1",
		Format: domain.FormatOpenAI, Formats: []domain.Format{domain.FormatOpenAI}, InlineImages: true,
		Location: domain.Location{Kind: egressdomain.LocationBrowser},
		Cred:     domain.Credential{Ref: domain.CredentialRef{Kind: domain.RefNone}},
		State:    domain.StateEnabled, Version: 1,
	})
	f.catalog.mu.Lock()
	for id, key := range map[domain.ModelID]string{"mdl_1": "model-a", "mdl_2": "gemini-nano-banana-2.1", "mdl_3": "official-model"} {
		row := f.catalog.rows[id]
		row.ClientKey, row.Name = key, key
		if id == "mdl_1" {
			row.Description, row.CompactionThreshold = "The text model", 90000
			row.Priority = domain.Priority{Enabled: true, Order: []domain.BindingRef{{Channel: "ch_1", Upstream: "model-a-2026"}}}
		}
		f.catalog.rows[id] = row
	}
	f.catalog.mu.Unlock()

	responses := map[string]json.RawMessage{}
	for name, path := range map[string]string{"models": "/models", "presets": "/models/presets", "channels": "/channels"} {
		w := do(t, h, alice, "GET", path, "")
		if w.Code != 200 {
			t.Fatalf("%s = %d %s", path, w.Code, w.Body)
		}
		responses[name] = json.RawMessage(w.Body.Bytes())
	}
	responses["presets"] = firstTextAndImagePreset(t, responses["presets"])
	got, err := json.MarshalIndent(responses, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	if *updateWebProvider {
		if err := os.WriteFile(webProviderFile, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(webProviderFile)
	if err != nil {
		t.Fatalf("%v; rerun with -update-web-provider", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s is out of date; rerun with -update-web-provider and run the web tests\ngot:\n%s", webProviderFile, got)
	}
}

func firstTextAndImagePreset(t *testing.T, raw json.RawMessage) json.RawMessage {
	t.Helper()
	var all []json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	var text, image json.RawMessage
	for _, p := range all {
		var m struct {
			Modalities struct {
				Out []domain.Modality `json:"out"`
			} `json:"modalities"`
		}
		if err := json.Unmarshal(p, &m); err != nil {
			t.Fatal(err)
		}
		isImage := slices.Contains(m.Modalities.Out, domain.ModalityImage)
		if isImage && image == nil {
			image = p
		} else if !isImage && text == nil {
			text = p
		}
	}
	if text == nil || image == nil {
		t.Fatalf("presets hold no text or no image model: %s", raw)
	}
	out, err := json.Marshal([]json.RawMessage{text, image})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
