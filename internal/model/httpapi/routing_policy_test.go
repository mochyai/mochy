package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestRoutingPolicyRoutes(t *testing.T) {
	t.Parallel()
	f := newFakes()
	h := f.handler()

	// Unauthenticated requests are rejected before touching storage.
	if w := do(t, h, nil, "GET", "/routing-policy", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET = %d, want 401", w.Code)
	}
	if w := do(t, h, nil, "PUT", "/routing-policy", `{"sticky_ttl_sec":600}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauth PUT = %d, want 401", w.Code)
	}

	// Default policy always carries all four fields.
	w := do(t, h, alice, "GET", "/routing-policy", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET default = %d %s", w.Code, w.Body.String())
	}
	if got := strings.TrimSpace(w.Body.String()); got != `{"sticky_ttl_sec":300,"slow_ttft_sec":20,"slow_ttft_auto":false,"first_frame_timeout_sec":120}` {
		t.Fatalf("default body = %s", got)
	}

	// Partial patch merges with defaults and returns full 4-field object.
	w = do(t, h, alice, "PUT", "/routing-policy", `{"sticky_ttl_sec":1800,"slow_ttft_auto":true}`)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT patch = %d %s", w.Code, w.Body.String())
	}
	if got := strings.TrimSpace(w.Body.String()); got != `{"sticky_ttl_sec":1800,"slow_ttft_sec":20,"slow_ttft_auto":true,"first_frame_timeout_sec":120}` {
		t.Fatalf("patched body = %s", got)
	}

	// Explicit zeros and false remain present in response JSON.
	w = do(t, h, alice, "PUT", "/routing-policy", `{"sticky_ttl_sec":0,"slow_ttft_sec":0,"slow_ttft_auto":false,"first_frame_timeout_sec":0}`)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT zeros = %d %s", w.Code, w.Body.String())
	}
	if got := strings.TrimSpace(w.Body.String()); got != `{"sticky_ttl_sec":0,"slow_ttft_sec":0,"slow_ttft_auto":false,"first_frame_timeout_sec":0}` {
		t.Fatalf("zeros body = %s", got)
	}

	// Validation errors return 400.
	bad := []struct {
		name, body string
	}{
		{"empty patch", `{}`},
		{"unknown field", `{"sticky_ttl_sec":600,"extra":1}`},
		{"sticky too low", `{"sticky_ttl_sec":29}`},
		{"slow too high", `{"slow_ttft_sec":601}`},
		{"hard <= slow", `{"slow_ttft_sec":30,"first_frame_timeout_sec":30}`},
	}
	for _, tt := range bad {
		t.Run(tt.name, func(t *testing.T) {
			w := do(t, h, alice, "PUT", "/routing-policy", tt.body)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("%s: status %d %s, want 400", tt.name, w.Code, w.Body.String())
			}
		})
	}
}

func TestChannelRoutingPolicyOverrides(t *testing.T) {
	t.Parallel()
	f := newFakes()
	h := f.handler()

	// Create without routing_policy omits it from JSON.
	w := do(t, h, alice, "POST", "/channels",
		`{"name":"plain","base_url":"https://api.example.com/v1","format":"openai","location":{"kind":"server"},"key":{"plain":"sk-test-1234"}}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("create plain = %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), `"routing_policy"`) {
		t.Fatalf("plain channel should omit routing_policy: %s", w.Body.String())
	}
	var ch channelJSON
	if err := json.Unmarshal(w.Body.Bytes(), &ch); err != nil {
		t.Fatal(err)
	}

	// PATCH with overrides sets them.
	w = do(t, h, alice, "PATCH", "/channels/"+string(ch.ID),
		`{"version":1,"routing_policy":{"sticky_ttl_sec":1800,"slow_ttft_auto":true}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("patch set = %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"routing_policy":{"sticky_ttl_sec":1800,"slow_ttft_auto":true}`) {
		t.Fatalf("patch set body = %s", w.Body.String())
	}

	// PATCH omitting routing_policy preserves existing overrides.
	w = do(t, h, alice, "PATCH", "/channels/"+string(ch.ID),
		`{"version":2,"location":{"kind":"server"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("patch omit = %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"routing_policy":{"sticky_ttl_sec":1800,"slow_ttft_auto":true}`) {
		t.Fatalf("patch omit dropped overrides: %s", w.Body.String())
	}

	// PATCH with {} clears overrides and omits the field.
	w = do(t, h, alice, "PATCH", "/channels/"+string(ch.ID),
		`{"version":3,"routing_policy":{}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("patch clear = %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), `"routing_policy"`) {
		t.Fatalf("patch clear should omit routing_policy: %s", w.Body.String())
	}

	// Invalid bounds and unknown fields return 400.
	if w := do(t, h, alice, "PATCH", "/channels/"+string(ch.ID),
		`{"version":4,"routing_policy":{"sticky_ttl_sec":5}}`); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid bounds = %d %s, want 400", w.Code, w.Body.String())
	}
	if w := do(t, h, alice, "PATCH", "/channels/"+string(ch.ID),
		`{"version":4,"routing_policy":{"unknown":1}}`); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown field = %d %s, want 400", w.Code, w.Body.String())
	}
}
