package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

// TestScopes: user routes act on Owner(principal), admin routes on System.
func TestScopes(t *testing.T) {
	t.Parallel()
	userScope := domain.OwnerScope("own_alice")
	sysScope := domain.SystemScope()

	tests := []struct {
		name   string
		setup  func(e *testEnv)
		p      *kernel.Principal
		method string
		path   string
		body   string
		status int
		want   domain.Scope
		last   func(e *testEnv) call
	}{
		{
			name:   "user create channel",
			p:      alice,
			method: "POST",
			path:   "/channels",
			body:   `{"name":"n","base_url":"https://api.example.com","format":"openai","location":{"kind":"server"},"key":{"plain":"sk-user-1234"}}`,
			status: http.StatusCreated,
			want:   userScope,
			last:   func(e *testEnv) call { return e.channels.last() },
		},
		{
			name:   "admin create channel",
			p:      admin,
			method: "POST",
			path:   "/admin/channels",
			body:   `{"name":"n","base_url":"https://api.example.com","format":"openai","location":{"kind":"server"},"key":{"env":"OPENAI_API_KEY"}}`,
			status: http.StatusCreated,
			want:   sysScope,
			last:   func(e *testEnv) call { return e.channels.last() },
		},
		{
			name: "user bind",
			setup: func(e *testEnv) {
				e.seedChannel(t, userScope, "ch_1", 1, domain.StateEnabled)
				e.seedModel("mdl_1", userScope, 2)
			},
			p:      alice,
			method: "POST",
			path:   "/catalog/mdl_1/bind",
			body:   `{"version":2,"channel":"ch_1","upstream":"u"}`,
			status: http.StatusOK,
			want:   userScope,
			last:   func(e *testEnv) call { return e.catalog.last() },
		},
		{
			name: "admin reorder",
			setup: func(e *testEnv) {
				e.seedChannel(t, sysScope, "ch_1", 1, domain.StateEnabled)
				e.seedModel("mdl_1", sysScope, 1, domain.ModelBinding{Channel: "ch_1", Upstream: "u"})
			},
			p:      admin,
			method: "POST",
			path:   "/admin/catalog/mdl_1/reorder",
			body:   `{"version":1,"order":["ch_1"]}`,
			status: http.StatusOK,
			want:   sysScope,
			last:   func(e *testEnv) call { return e.catalog.last() },
		},
		{
			name: "admin remote models",
			setup: func(e *testEnv) {
				e.seedChannel(t, sysScope, "ch_1", 1, domain.StateEnabled)
			},
			p:      admin,
			method: "GET",
			path:   "/admin/channels/ch_1/remote-models",
			body:   "",
			status: http.StatusOK,
			want:   sysScope,
			last:   func(e *testEnv) call { return e.reader.last() },
		},
		{
			name: "user delete model",
			setup: func(e *testEnv) {
				e.seedModel("mdl_1", userScope, 4)
			},
			p:      alice,
			method: "DELETE",
			path:   "/catalog/mdl_1?version=4",
			body:   "",
			status: http.StatusNoContent,
			want:   userScope,
			last:   func(e *testEnv) call { return e.catalog.last() },
		},
	}
	for _, tt := range tests {
		f := newFakes()
		if tt.setup != nil {
			tt.setup(f)
		}
		w := do(t, f.handler(), tt.p, tt.method, tt.path, tt.body)
		if w.Code != tt.status {
			t.Errorf("%s: status %d, want %d (%s)", tt.name, w.Code, tt.status, w.Body.String())
			continue
		}
		if got := tt.last(f).scope; got != tt.want {
			t.Errorf("%s: scope %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestRequestParsing(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, method, path, body string
		status                   int
	}{
		{"malformed JSON", "POST", "/channels", `{"name":`, http.StatusBadRequest},
		{"unknown field", "POST", "/catalog", `{"nmae":"x"}`, http.StatusBadRequest},
		{"delete without version", "DELETE", "/channels/ch_1", "", http.StatusBadRequest},
		{"delete with bad version", "DELETE", "/catalog/mdl_1?version=x", "", http.StatusBadRequest},
		{"unknown route", "GET", "/catalog/mdl_1/nope", "", http.StatusNotFound},
		{"wrong method", "PUT", "/models", "", http.StatusMethodNotAllowed},
	}
	for _, tt := range tests {
		f := newFakes()
		w := do(t, f.handler(), alice, tt.method, tt.path, tt.body)
		if w.Code != tt.status {
			t.Errorf("%s: status %d, want %d", tt.name, w.Code, tt.status)
		}
		if f.channels.count()+f.catalog.count() != 0 {
			t.Errorf("%s: a rejected request reached storage", tt.name)
		}
	}
	f := newFakes()
	f.seedChannel(t, domain.OwnerScope("own_alice"), "ch_9", 3, domain.StateEnabled)
	w := do(t, f.handler(), alice, "DELETE", "/channels/ch_9?version=3", "")
	if w.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204", w.Code)
	}
	if got := fmt.Sprint(f.channels.last().arg); got != "[ch_9 3]" {
		t.Errorf("delete args %s, want [ch_9 3]", got)
	}
}

func TestKeyNeverEchoed(t *testing.T) {
	t.Parallel()
	f := newFakes()
	scope := domain.OwnerScope("own_alice")
	f.seedChannel(t, scope, "ch_1", 1, domain.StateEnabled)
	w := do(t, f.handler(), alice, "PUT", "/channels/ch_1/key", `{"version":1,"key":{"plain":"sk-secret-abcd"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("rotate: %d %s", w.Code, w.Body.String())
	}
	ch, err := f.channels.Get(context.Background(), scope, "ch_1")
	if err != nil {
		t.Fatal(err)
	}
	sec, err := f.sealed.Resolve(context.Background(), ch.CredBinding(), ch.Ref())
	if err != nil || sec.Reveal() != "sk-secret-abcd" {
		t.Fatalf("stored key = %q, err = %v", sec.Reveal(), err)
	}
	if strings.Contains(w.Body.String(), "sk-secret") || !strings.Contains(w.Body.String(), `"key_hint":"abcd"`) {
		t.Fatalf("response %s must carry the hint only", w.Body.String())
	}
}
