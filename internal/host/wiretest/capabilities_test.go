package wiretest

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// /capabilities answers without a credential, so it names what this
// deployment can do and nothing that opens it: the document has exactly the
// documented keys, holds neither the bearer the stack accepts nor the root
// key, sets no cookie, and is the same bytes every time.
func TestCapabilitiesCarryNoCredential(t *testing.T) {
	t.Parallel()
	rt := assemble(t, sqliteDB(t))
	get := func() (*httptest.ResponseRecorder, string) {
		rec := httptest.NewRecorder()
		rt.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/capabilities", nil))
		return rec, rec.Body.String()
	}
	first, body := get()
	if first.Code != http.StatusOK {
		t.Fatalf("GET /capabilities without a credential = %d %s", first.Code, body)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatal(err)
	}
	keys := slices.Sorted(maps.Keys(doc))
	if want := []string{
		"blob_public_url", "client_executor", "cloud_space", "form", "identity", "isolation_available",
		"machines_enabled", "memory", "preview_mode", "sandbox_profiles", "sandbox_tiers", "sandboxes",
		"strong_isolation", "web_search",
	}; !slices.Equal(keys, want) {
		t.Fatalf("capability keys %v, want %v", keys, want)
	}
	for _, secret := range []string{token, "test-root"} {
		if strings.Contains(body, secret) {
			t.Fatalf("/capabilities holds %q: %s", secret, body)
		}
	}
	if c := first.Header().Get("Set-Cookie"); c != "" {
		t.Fatalf("/capabilities sets a cookie: %s", c)
	}
	if _, again := get(); again != body {
		t.Fatalf("/capabilities changed between calls:\n%s\n%s", body, again)
	}
}
