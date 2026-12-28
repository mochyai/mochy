package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

func TestErrorMapping(t *testing.T) {
	t.Parallel()
	tests := []struct {
		err    error
		status int
		code   string
	}{
		{app.ErrNotFound, http.StatusNotFound, "not_found"},
		{domain.ErrBindingNotFound, http.StatusNotFound, "binding_not_found"},
		{app.ErrConflict, http.StatusConflict, "version_conflict"},
		{domain.ErrChannelDeleted, http.StatusConflict, "channel_deleted"},
		{domain.ErrDuplicateBinding, http.StatusConflict, "duplicate_binding"},
		{domain.ErrNoCandidate, http.StatusConflict, "no_candidate"},
		{&domain.NoReadyError{}, http.StatusConflict, "no_ready_candidate"},
		{domain.ErrUnsupportedFormat, http.StatusBadRequest, "unsupported_format"},
		{domain.ErrInvalidFormat, http.StatusBadRequest, "invalid_format"},
		{domain.ErrInvalidBaseURL, http.StatusBadRequest, "invalid_base_url"},
		{domain.ErrMachineRequired, http.StatusBadRequest, "machine_required"},
		{domain.ErrInvalidLocation, http.StatusBadRequest, "invalid_location"},
		{domain.ErrSystemLocation, http.StatusBadRequest, "system_location"},
		{domain.ErrEnvKeyScope, http.StatusBadRequest, "env_key_scope"},
		{domain.ErrInvalidCredential, http.StatusBadRequest, "invalid_credential"},
		{domain.ErrScopeMismatch, http.StatusBadRequest, "scope_mismatch"},
		{domain.ErrBadOrder, http.StatusBadRequest, "bad_order"},
		{domain.ErrInvalidUpstream, http.StatusBadRequest, "invalid_upstream"},
		{domain.ErrInvalidCapabilities, http.StatusBadRequest, "invalid_capabilities"},
		{domain.ErrBindingFormatsNotSubset, http.StatusBadRequest, "invalid_binding_formats"},
		{domain.ErrInvalidRoutingPolicy, http.StatusBadRequest, "invalid_routing_policy"},
		{&domain.ProbeError{Kind: domain.ProbeAuth, Status: 401}, http.StatusBadGateway, "upstream_auth"},
		{&domain.ProbeError{Kind: domain.ProbeNetwork}, http.StatusBadGateway, "upstream_network"},
		{errors.New("pg: connection refused at 10.0.0.1"), http.StatusInternalServerError, "internal"},
	}
	for _, tt := range tests {
		f := newFakes()
		f.channels.err = fmt.Errorf("wrapped: %w", tt.err)
		w := do(t, f.handler(), alice, "GET", "/channels", "")
		if w.Code != tt.status {
			t.Errorf("%v: status %d, want %d", tt.err, w.Code, tt.status)
			continue
		}
		e := errorOf(t, w)
		if e.Code != tt.code {
			t.Errorf("%v: code %q, want %q", tt.err, e.Code, tt.code)
		}
		if tt.status == http.StatusInternalServerError && strings.Contains(e.Message, "10.0.0.1") {
			t.Errorf("internal error leaked its detail: %q", e.Message)
		}
	}
}

func TestAuthGuards(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		p      bool
		admin  bool
		method string
		path   string
		status int
	}{
		{"user route without principal", false, false, "GET", "/channels", http.StatusUnauthorized},
		{"listing without principal", false, false, "GET", "/models", http.StatusUnauthorized},
		{"admin route without principal", false, false, "GET", "/admin/channels", http.StatusUnauthorized},
		{"admin channels as user", true, false, "GET", "/admin/channels", http.StatusForbidden},
		{"admin catalog as user", true, false, "POST", "/admin/catalog", http.StatusForbidden},
		{"keyring as user", true, false, "POST", "/admin/keyring-check", http.StatusForbidden},
		{"admin channels as admin", true, true, "GET", "/admin/channels", http.StatusOK},
		{"user channels as user", true, false, "GET", "/channels", http.StatusOK},
	}
	for _, tt := range tests {
		f := newFakes()
		p := alice
		switch {
		case !tt.p:
			p = nil
		case tt.admin:
			p = admin
		}
		w := do(t, f.handler(), p, tt.method, tt.path, "{}")
		if w.Code != tt.status {
			t.Errorf("%s: status %d, want %d (%s)", tt.name, w.Code, tt.status, w.Body.String())
		}
		if tt.status >= 400 && f.channels.count()+f.catalog.count() != 0 {
			t.Errorf("%s: a rejected request reached storage", tt.name)
		}
	}
}

func TestProbeErrorEnvelope(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		err        *domain.ProbeError
		wantCode   string
		wantMsg    string
		wantStatus int
	}{
		{
			name:       "upstream auth with status",
			err:        &domain.ProbeError{Kind: domain.ProbeAuth, Status: 401},
			wantCode:   "upstream_auth",
			wantMsg:    "channel read failed: auth",
			wantStatus: 401,
		},
		{
			name:       "upstream network without status",
			err:        &domain.ProbeError{Kind: domain.ProbeNetwork},
			wantCode:   "upstream_network",
			wantMsg:    "channel read failed: network",
			wantStatus: 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakes()
			f.channels.err = tc.err
			w := do(t, f.handler(), alice, "GET", "/channels", "")
			if w.Code != http.StatusBadGateway {
				t.Fatalf("status = %d, want 502", w.Code)
			}
			var got struct {
				Error   string           `json:"error"`
				Message string           `json:"message"`
				Kind    domain.ProbeKind `json:"kind"`
				Status  int              `json:"status"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode %s: %v", w.Body, err)
			}
			if got.Error != tc.wantCode || got.Message != tc.wantMsg || got.Kind != tc.err.Kind || got.Status != tc.wantStatus {
				t.Fatalf("got %+v, want error=%q message=%q kind=%q status=%d", got, tc.wantCode, tc.wantMsg, tc.err.Kind, tc.wantStatus)
			}
		})
	}
}
