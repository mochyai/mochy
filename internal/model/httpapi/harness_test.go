package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/app/credtest"
	"github.com/mochyai/mochy/internal/model/domain"
)

type testEnv struct {
	channels *memChannels
	catalog  *memCatalog
	routes   *memRoutes
	settings *memSettings
	reader   *memReader
	sealed   *credtest.Memory
	creds    *app.Credentials
	services Services
}

func newFakes() *testEnv {
	channels := newMemChannels()
	catalog := newMemCatalog()
	settings := newMemSettings()
	sealed := credtest.NewMemory()
	creds := app.NewCredentials(sealed, envCreds{}, nil, sealed)
	routes := &memRoutes{channels: channels, catalog: catalog}
	reader := &memReader{models: []domain.ChannelModel{{ID: "gpt-x", ContextWindow: 128000}}}
	cat := app.NewCatalog(catalog, channels, catalog)
	return &testEnv{
		channels: channels,
		catalog:  catalog,
		routes:   routes,
		settings: settings,
		reader:   reader,
		sealed:   sealed,
		creds:    creds,
		services: Services{
			Channels: app.NewChannels(channels, creds, nil),
			Catalog:  cat,
			Router:   app.NewRouter(routes, nil, readySender{}, nil, creds, nil, app.UsageLog{}, true, app.WithClock(wallclock.Clock{})),
			Remote:   app.NewProbe(channels, creds, reader, nil),
			Keyring:  app.NewKeyringCheck(channels, creds),
			Settings: app.NewSettings(settings, app.WithCatalog(cat), app.WithClock(wallclock.Clock{})),
		},
	}
}

func newTestMux(s Services) http.Handler {
	mux := http.NewServeMux()
	Register(mux, s)
	return mux
}

func (e *testEnv) handler() http.Handler {
	return newTestMux(e.services)
}

func (e *testEnv) seedChannel(t *testing.T, scope domain.Scope, id domain.ChannelID, version int, state domain.ChannelState) {
	t.Helper()
	var cred domain.Credential
	if scope.IsSystem() {
		cred = domain.Credential{Ref: domain.CredentialRef{Kind: domain.RefEnv, Payload: []byte("OPENAI_API_KEY")}}
	} else {
		ref, err := e.sealed.Seal(context.Background(), domain.Binding{ChannelID: id, Owner: scope.Owner()},
			kernel.NewSecret("sk-seed-1234"))
		if err != nil {
			t.Fatal(err)
		}
		cred = domain.Credential{Ref: ref, Hint: "1234"}
	}
	e.channels.seed(domain.ChannelSnapshot{
		ID:       id,
		Scope:    scope,
		Name:     string(id),
		BaseURL:  "https://api.example.com/v1",
		Format:   domain.FormatOpenAI,
		Formats:  []domain.Format{domain.FormatOpenAI},
		Location: domain.Location{Kind: egressdomain.LocationServer},
		Cred:     cred,
		State:    state,
		Version:  version,
	})
}

func (e *testEnv) seedModel(id domain.ModelID, scope domain.Scope, version int, bindings ...domain.ModelBinding) {
	e.catalog.seed(domain.CatalogModelSnapshot{
		ID:       id,
		Scope:    scope,
		Name:     string(id),
		Bindings: bindings,
		Caps: domain.Capabilities{
			Modalities: domain.Modalities{In: []domain.Modality{domain.ModalityText}, Out: []domain.Modality{domain.ModalityText}},
			Thinking: domain.ThinkingSupport{
				Levels:  []kernel.ThinkingLevel{kernel.ThinkingOff, kernel.ThinkingLow, kernel.ThinkingHigh},
				Default: kernel.ThinkingLow,
			},
			Limits: domain.Limits{ContextWindow: 128000, MaxOutput: 8192},
		},
		Version: version,
	})
}

var (
	alice = &kernel.Principal{Owner: "own_alice", Subject: "alice"}
	admin = &kernel.Principal{Owner: "own_root", Subject: "root", Admin: true}
)

// do sends one request as p; a nil p carries no principal.
func do(t *testing.T, h http.Handler, p *kernel.Principal, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if p != nil {
		r = r.WithContext(identity.WithPrincipal(r.Context(), *p))
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func errorOf(t *testing.T, w *httptest.ResponseRecorder) httpkit.ErrorBody {
	t.Helper()
	var e httpkit.ErrorBody
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatalf("error body %q: %v", w.Body.String(), err)
	}
	return e
}
