package protocol

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type recordRT struct{ got []string }

func (r *recordRT) RoundTrip(req *http.Request) (*http.Response, error) {
	r.got = append(r.got, req.URL.String())
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Request: req}, nil
}

// Old TestEndpointQueryTemplateWins and the Gemini rows of
// TestEndpointAddressPerProtocol: {method} is what follows the SDK path's
// last ':', the SDK's query is kept, and a template's own value wins.
func TestEndpointRewrite(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, endpoint, model, sdk, want string
	}{
		{"gemini", "https://relay.test/g/{model}/{method}", "gemini-3.8-flash",
			"https://sdk.invalid/v1beta/models/gemini-3.8-flash:generateContent",
			"https://relay.test/g/gemini-3.8-flash/generateContent"},
		{"gemini stream", "https://relay.test/g/{model}/{method}", "gemini-3.8-flash",
			"https://sdk.invalid/v1beta/models/gemini-3.8-flash:streamGenerateContent?alt=sse",
			"https://relay.test/g/gemini-3.8-flash/streamGenerateContent?alt=sse"},
		{"own query kept", "https://relay.test/g/{model}:{method}?tenant=a", "gemini-3.8-flash",
			"https://sdk.invalid/v1beta/models/gemini-3.8-flash:streamGenerateContent?alt=sse",
			"https://relay.test/g/gemini-3.8-flash:streamGenerateContent?alt=sse&tenant=a"},
		{"template wins", "https://relay.test/{model}:{method}?alt=json", "vendor/m",
			"https://sdk.invalid/v1beta/models/m:streamGenerateContent?alt=sse&b=2",
			"https://relay.test/vendor/m:streamGenerateContent?alt=json&b=2"},
		{"no endpoint", "", "m", "https://sdk.invalid/v1/chat/completions", "https://sdk.invalid/v1/chat/completions"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := &recordRT{}
			req, err := http.NewRequest(http.MethodPost, tt.sdk, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := withEndpoint(rec, tt.endpoint, tt.model).RoundTrip(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if len(rec.got) != 1 || rec.got[0] != tt.want {
				t.Fatalf("rewritten to %v, want %s", rec.got, tt.want)
			}
		})
	}
}
