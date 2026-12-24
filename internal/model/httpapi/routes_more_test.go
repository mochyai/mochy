package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

// unreachedRepo panics if the use case reaches storage.
type unreachedRepo struct{ app.ChannelRepo }

type staticSealer struct{}

func (staticSealer) Seal(context.Context, domain.Binding, kernel.Secret) (domain.CredentialRef, error) {
	return domain.CredentialRef{Kind: domain.RefSealed, KeyID: "k", Payload: []byte("c")}, nil
}

// TestUnregisteredFormat runs the real use case: the domain's closed format
// set decides, and the API answers 400.
func TestUnregisteredFormat(t *testing.T) {
	t.Parallel()
	s := Services{Channels: app.NewChannels(unreachedRepo{}, staticSealer{}, nil)}
	tests := []struct{ format, code string }{
		{"bogus", "invalid_format"},
		{"", "invalid_format"},
	}
	for _, tt := range tests {
		body := `{"name":"n","base_url":"https://api.example.com","format":"` + tt.format +
			`","location":{"kind":"browser"},"key":{"plain":"sk-123456"}}`
		w := do(t, newTestMux(s), alice, "POST", "/channels", body)
		if w.Code != http.StatusBadRequest || errorOf(t, w).Code != tt.code {
			t.Errorf("format %q: %d %s, want 400 %s", tt.format, w.Code, w.Body.String(), tt.code)
		}
	}
}

func TestPreviewQuery(t *testing.T) {
	t.Parallel()
	f := newFakes()
	scope := domain.OwnerScope("own_alice")
	f.seedChannel(t, scope, "ch_1", 1, domain.StateDisabled)
	f.seedModel("mdl_1", scope, 1, domain.ModelBinding{Channel: "ch_1", Upstream: "gpt-4"})

	w := do(t, f.handler(), alice, "GET", "/models/mdl_1/route-preview?thinking=high", "")
	if w.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", w.Code, w.Body.String())
	}
	c := f.routes.last()
	if c.owner != "own_alice" || c.arg != [2]any{domain.ModelID("mdl_1"), kernel.BranchID("")} {
		t.Fatalf("preview load %+v", c)
	}
	var p previewJSON
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || p.Candidates == nil || p.Skipped == nil {
		t.Fatalf("empty preview must list [] not null: %s", w.Body.String())
	}
	if p.Thinking != kernel.ThinkingHigh || len(p.Skipped) != 1 || p.Skipped[0].Channel != "ch_1" {
		t.Fatalf("preview = %+v", p)
	}
}

func TestPreviewBranchQuerySticky(t *testing.T) {
	t.Parallel()
	f := newFakes()
	scope := domain.OwnerScope("own_alice")
	f.seedChannel(t, scope, "ch_1", 1, domain.StateEnabled)
	f.seedChannel(t, scope, "ch_2", 1, domain.StateEnabled)
	f.seedModel("mdl_1", scope, 1,
		domain.ModelBinding{Channel: "ch_1", Upstream: "u1"},
		domain.ModelBinding{Channel: "ch_2", Upstream: "u2"})
	f.routes.routes = map[kernel.BranchID]*domain.RouteState{
		"br_1": {
			Model:    "mdl_1",
			Run:      "run_prev",
			Channel:  domain.ChannelRef{ID: "ch_2", Upstream: "u2"},
			ServedAt: time.Now(),
		},
	}

	// Without branch: original order, sticky and sticky_expires_in_ms omitted.
	w := do(t, f.handler(), alice, "GET", "/models/mdl_1/route-preview", "")
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"sticky"`) || strings.Contains(w.Body.String(), `"sticky_expires_in_ms"`) {
		t.Fatalf("without branch: %d %s", w.Code, w.Body.String())
	}
	var plain previewJSON
	if err := json.Unmarshal(w.Body.Bytes(), &plain); err != nil || len(plain.Hops) != 2 || plain.Hops[0].Channel != "ch_1" {
		t.Fatalf("without branch parsed = %+v, err = %v", plain, err)
	}

	// With branch: sticky fallback channel promoted to front with sticky=true and positive sticky_expires_in_ms.
	w = do(t, f.handler(), alice, "GET", "/models/mdl_1/route-preview?branch=br_1", "")
	if w.Code != http.StatusOK {
		t.Fatalf("with branch: %d %s", w.Code, w.Body.String())
	}
	c := f.routes.last()
	if c.arg != [2]any{domain.ModelID("mdl_1"), kernel.BranchID("br_1")} {
		t.Fatalf("load arg = %+v", c.arg)
	}
	var sticky previewJSON
	if err := json.Unmarshal(w.Body.Bytes(), &sticky); err != nil || len(sticky.Hops) != 2 ||
		sticky.Hops[0].Channel != "ch_2" || !sticky.Hops[0].Sticky ||
		sticky.Hops[0].StickyExpiresInMs <= 0 || sticky.Hops[0].StickyExpiresInMs > 300000 ||
		sticky.Hops[1].Channel != "ch_1" || sticky.Hops[1].Sticky || sticky.Hops[1].StickyExpiresInMs != 0 {
		t.Fatalf("with branch parsed = %+v, body = %s", sticky, w.Body.String())
	}
}

func TestAdminKeyringCheckRoute(t *testing.T) {
	t.Parallel()
	scope := domain.OwnerScope("own_alice")
	tests := []struct {
		name   string
		setup  func(e *testEnv)
		status int
		ok     bool
	}{
		{
			name: "all readable",
			setup: func(e *testEnv) {
				for i := 1; i <= 4; i++ {
					e.seedChannel(t, scope, domain.ChannelID(fmt.Sprintf("ch_%d", i)), 1, domain.StateEnabled)
				}
			},
			status: http.StatusOK,
			ok:     true,
		},
		{
			name: "mismatch is a result",
			setup: func(e *testEnv) {
				for i := 1; i <= 3; i++ {
					e.seedChannel(t, scope, domain.ChannelID(fmt.Sprintf("ch_%d", i)), 1, domain.StateEnabled)
				}
				e.channels.seed(domain.ChannelSnapshot{
					ID:       "ch_4",
					Scope:    scope,
					Name:     "ch_4",
					BaseURL:  "https://api.example.com/v1",
					Format:   domain.FormatOpenAI,
					Formats:  []domain.Format{domain.FormatOpenAI},
					Location: domain.Location{Kind: egressdomain.LocationServer},
					Cred:     domain.Credential{Ref: domain.CredentialRef{Kind: domain.RefSealed, KeyID: "old", Payload: []byte("stale")}},
					State:    domain.StateEnabled,
					Version:  1,
				})
			},
			status: http.StatusOK,
			ok:     false,
		},
		{
			name: "store failure",
			setup: func(e *testEnv) {
				e.channels.err = context.DeadlineExceeded
			},
			status: http.StatusInternalServerError,
			ok:     false,
		},
	}
	for _, tt := range tests {
		f := newFakes()
		tt.setup(f)
		w := do(t, f.handler(), admin, "POST", "/admin/keyring-check", "")
		if w.Code != tt.status {
			t.Errorf("%s: status %d, want %d", tt.name, w.Code, tt.status)
			continue
		}
		if tt.status != http.StatusOK {
			continue
		}
		var k keyringJSON
		if err := json.Unmarshal(w.Body.Bytes(), &k); err != nil || k.OK != tt.ok || k.Checked != 4 {
			t.Errorf("%s: body %s", tt.name, w.Body.String())
		}
	}
}

// The native remote-models list is the channel probe's list (main #161): each
// model keeps id and name and gains what the upstream says of it.
func TestRemoteModelsShape(t *testing.T) {
	t.Parallel()
	f := newFakes()
	scope := domain.OwnerScope("own_alice")
	f.seedChannel(t, scope, "ch_1", 1, domain.StateEnabled)
	w := do(t, f.handler(), alice, "GET", "/channels/ch_1/remote-models", "")
	if w.Code != http.StatusOK || w.Body.String() != `[{"id":"gpt-x","context_window":128000}]`+"\n" {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if c := f.reader.last(); c.method != "Probe" || c.scope != scope || c.arg != domain.ChannelID("ch_1") {
		t.Fatalf("call %+v", c)
	}
}
