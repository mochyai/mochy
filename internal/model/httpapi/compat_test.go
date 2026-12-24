package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

// GET /request-formats answers the old /v1/request-formats list.
func TestRequestFormats(t *testing.T) {
	t.Parallel()
	w := do(t, newFakes().handler(), alice, "GET", "/request-formats", "")
	var got formatsJSON
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
	want := []domain.Format{"openai", "openairesponses", "anthropic", "google", "ollama", "newapi", "openrouter"}
	if !slices.Equal(got.Formats, want) {
		t.Fatalf("formats = %v", got.Formats)
	}
}

// The compat validation errors answer 400 (code:model#74).
func TestCompatErrors(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		err  error
		code string
	}{
		{domain.ErrInvalidWindow, "invalid_context_window"},
		{fmt.Errorf("%w: %w", app.ErrInvalid, domain.ErrInvalidWindow), "invalid_context_window"},
		{domain.ErrNameRequired, "name_required"},
		{domain.ErrInvalidClientKey, "invalid_id"},
		{domain.ErrInvalidFormats, "invalid_formats"},
		{domain.ErrBindingFormatsNotSubset, "invalid_binding_formats"},
		{app.ErrInvalid, "invalid"},
	} {
		f := newFakes()
		f.channels.err = tt.err
		w := do(t, f.handler(), alice, "GET", "/channels", "")
		if w.Code != http.StatusBadRequest || errorOf(t, w).Code != tt.code {
			t.Errorf("%v: %d %s, want 400 %s", tt.err, w.Code, w.Body.String(), tt.code)
		}
	}
}
