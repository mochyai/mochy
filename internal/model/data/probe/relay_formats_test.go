package probe

import (
	"context"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/model/domain"
)

func TestProbeRelayFormatsMultiProtocolAndSubPaths(t *testing.T) {
	t.Parallel()
	rs := newRelayServer(t, func(method, path string, h http.Header, body string) relayReply {
		switch method + " " + path {
		case "GET /v1/models":
			return relayReply{status: 200, body: `{"data":[{"id":"gpt-5"}]}`}
		case "POST /v1/chat/completions":
			if h.Get("Authorization") != "Bearer sk-relay" || body != "{}" {
				t.Errorf("chat probe: auth=%q body=%q", h.Get("Authorization"), body)
			}
			return relayReply{status: 400, body: `{"error":{"message":"model is required"}}`}
		case "POST /v1/responses":
			if h.Get("Authorization") != "Bearer sk-relay" || body != "{}" {
				t.Errorf("responses probe: auth=%q body=%q", h.Get("Authorization"), body)
			}
			return relayReply{status: 422, body: `{"detail":"missing input"}`}
		case "POST /v1/messages":
			if h.Get("x-api-key") != "sk-relay" || h.Get("anthropic-version") != "2023-06-01" || body != "{}" {
				t.Errorf("anthropic probe: key=%q ver=%q body=%q", h.Get("x-api-key"), h.Get("anthropic-version"), body)
			}
			return relayReply{status: 400, body: `{"type":"error","error":{"type":"invalid_request_error","message":"model required"}}`}
		case "GET /v1beta/models?pageSize=20":
			return relayReply{status: 404, body: `{"error":"not found"}`}
		case "GET /gemini/v1beta/models?pageSize=20":
			if h.Get("x-goog-api-key") != "sk-relay" {
				t.Errorf("gemini probe: key=%q", h.Get("x-goog-api-key"))
			}
			return relayReply{status: 200, body: `{"models":[{"name":"models/gemini-2.5-pro","supportedGenerationMethods":["generateContent"]}]}`}
		}
		return relayReply{}
	})

	c := customChannel(t, rs.URL+"/v1", "sk-relay", domain.BalanceAdapterNone)
	c.DetectFormats = true
	res := newReader(&sender{}).Probe(context.Background(), c)

	wantFormats := []domain.Format{
		domain.FormatOpenAI,
		domain.FormatOpenAIResponses,
		domain.FormatAnthropic,
		domain.FormatGoogle,
	}
	if !slices.Equal(res.DetectedFormats, wantFormats) {
		t.Fatalf("DetectedFormats = %v, want %v", res.DetectedFormats, wantFormats)
	}
	wantEndpoints := domain.Endpoints{
		domain.FormatAnthropic: {Mode: domain.EndpointBase, URL: rs.URL},
		domain.FormatGoogle:    {Mode: domain.EndpointBase, URL: rs.URL + "/gemini"},
	}
	if !reflect.DeepEqual(res.DetectedEndpoints, wantEndpoints) {
		t.Fatalf("DetectedEndpoints = %+v, want %+v", res.DetectedEndpoints, wantEndpoints)
	}
}

func TestProbeRelayFormatsResponsesOnlyWhenModels404(t *testing.T) {
	t.Parallel()
	rs := newRelayServer(t, func(method, path string, _ http.Header, _ string) relayReply {
		switch method + " " + path {
		case "GET /v1/models":
			return relayReply{status: 404, body: `{"error":"no models endpoint"}`}
		case "POST /v1/responses":
			return relayReply{status: 400, body: `{"error":{"message":"input required"}}`}
		}
		return relayReply{}
	})

	c := customChannel(t, rs.URL+"/v1", "sk-relay", domain.BalanceAdapterNone)
	c.DetectFormats = true
	res := newReader(&sender{}).Probe(context.Background(), c)

	if res.Auth != domain.AuthUnknown {
		t.Fatalf("Auth = %q, want %q (unkeyed probes must not alter auth)", res.Auth, domain.AuthUnknown)
	}
	wantFormats := []domain.Format{domain.FormatOpenAIResponses}
	if !slices.Equal(res.DetectedFormats, wantFormats) {
		t.Fatalf("DetectedFormats = %v, want %v", res.DetectedFormats, wantFormats)
	}
	if len(res.DetectedEndpoints) != 0 {
		t.Fatalf("DetectedEndpoints = %+v, want empty", res.DetectedEndpoints)
	}
}

func TestProbeRelayFormatsFetchesNativeListInSameProbe(t *testing.T) {
	t.Parallel()
	// Anthropic-only proxy: OpenAI GET /v1/models returns 404, while x-api-key works on
	// POST /v1/messages and GET /v1/models?limit=1000. One Probe() detects anthropic and
	// retries the native model list automatically.
	rs := newRelayServer(t, func(method, path string, h http.Header, _ string) relayReply {
		switch {
		case method == "GET" && path == "/v1/models":
			return relayReply{status: 404, body: `{"error":"not found"}`}
		case method == "GET" && path == "/v1/models?limit=1000":
			if h.Get("x-api-key") == "sk-generic" {
				return relayReply{status: 200, body: `{"data":[{"id":"claude-sonnet-4-5","display_name":"Claude Sonnet 4.5"}]}`}
			}
			return relayReply{status: 401, body: `{"error":"invalid key"}`}
		case method == "POST" && path == "/v1/messages":
			if h.Get("x-api-key") == "sk-generic" {
				return relayReply{status: 400, body: `{"type":"error","error":{"type":"invalid_request_error","message":"model required"}}`}
			}
			return relayReply{status: 401, body: `{"error":"invalid key"}`}
		}
		return relayReply{}
	})

	c := customChannel(t, rs.URL+"/v1", "sk-generic", domain.BalanceAdapterNone)
	c.DetectFormats = true
	res := newReader(&sender{}).Probe(context.Background(), c)

	if res.Auth != domain.AuthOK || res.ModelsError != nil || ids(res.Models) != "claude-sonnet-4-5" {
		t.Fatalf("native retry result: auth=%q modelsErr=%v models=%v", res.Auth, res.ModelsError, res.Models)
	}
	if !slices.Equal(res.DetectedFormats, []domain.Format{domain.FormatAnthropic}) {
		t.Fatalf("DetectedFormats = %v, want [anthropic]", res.DetectedFormats)
	}
	wantEp := domain.Endpoints{domain.FormatAnthropic: {Mode: domain.EndpointBase, URL: rs.URL}}
	if !reflect.DeepEqual(res.DetectedEndpoints, wantEp) {
		t.Fatalf("DetectedEndpoints = %+v, want %+v", res.DetectedEndpoints, wantEp)
	}

	// Same-format sub-base recovery: draft already switched to anthropic (e.g. sk-ant- key)
	// with /v1 Base URL; initial /v1/v1/models 404s, backend retries at detected root base.
	cAnth := withFormats(t, customChannel(t, rs.URL+"/v1", "sk-generic", domain.BalanceAdapterNone), domain.FormatAnthropic)
	cAnth.DetectFormats = true
	resAnth := newReader(&sender{}).Probe(context.Background(), cAnth)
	if resAnth.Auth != domain.AuthOK || resAnth.ModelsError != nil || ids(resAnth.Models) != "claude-sonnet-4-5" {
		t.Fatalf("same-format sub-base retry: auth=%q modelsErr=%v models=%v", resAnth.Auth, resAnth.ModelsError, resAnth.Models)
	}
}

func TestProbeRelayFormatsRejectsHTMLUnsupportedRouteAndNonGeminiJSON(t *testing.T) {
	t.Parallel()
	rs := newRelayServer(t, func(method, path string, _ http.Header, _ string) relayReply {
		switch method + " " + path {
		case "GET /v1/models":
			return relayReply{status: 200, body: `{"data":[{"id":"m1"}]}`}
		case "POST /v1/chat/completions":
			return relayReply{status: 400, body: `{"error":"model required"}`}
		case "POST /v1/responses":
			return relayReply{status: 400, body: `{"error":"unsupported endpoint"}`}
		case "POST /v1/messages":
			return relayReply{status: 400, body: `<html><body>400 Bad Request</body></html>`}
		case "GET /v1beta/models?pageSize=20":
			return relayReply{status: 200, body: `{"models":[{"name":"llama3"}]}`}
		case "GET /gemini/v1beta/models?pageSize=20":
			return relayReply{status: 200, body: `{"data":[{"id":"not-gemini-shape"}]}`}
		}
		return relayReply{}
	})

	c := customChannel(t, rs.URL+"/v1", "sk-relay", domain.BalanceAdapterNone)
	c.DetectFormats = true
	res := newReader(&sender{}).Probe(context.Background(), c)

	wantFormats := []domain.Format{domain.FormatOpenAI}
	if !slices.Equal(res.DetectedFormats, wantFormats) {
		t.Fatalf("DetectedFormats = %v, want %v", res.DetectedFormats, wantFormats)
	}
	if len(res.DetectedEndpoints) != 0 {
		t.Fatalf("DetectedEndpoints = %+v, want empty", res.DetectedEndpoints)
	}
}

func TestProbeRelayFormatsDiscardsOnInvalidKeyAndSkipsWhenDisabled(t *testing.T) {
	t.Parallel()
	rs := newRelayServer(t, func(method, path string, _ http.Header, _ string) relayReply {
		if method == "GET" && path == "/v1/models" {
			return relayReply{status: 401, body: `{"error":"invalid api key"}`}
		}
		// Even if an unauthenticated validation error came back on chat/completions,
		// AuthInvalid on the primary auth check must discard detected formats.
		if method == "POST" && path == "/v1/chat/completions" {
			return relayReply{status: 400, body: `{"error":"model required"}`}
		}
		return relayReply{status: 401, body: `{"error":"invalid api key"}`}
	})

	c := customChannel(t, rs.URL+"/v1", "sk-bad", domain.BalanceAdapterNone)
	c.DetectFormats = true
	res := newReader(&sender{}).Probe(context.Background(), c)
	if res.Auth != domain.AuthInvalid || len(res.DetectedFormats) != 0 {
		t.Fatalf("invalid key: auth=%q detected=%v", res.Auth, res.DetectedFormats)
	}
	if got := rs.paths(); !slices.Equal(got, []string{"GET /v1/models"}) {
		t.Fatalf("invalid key sent extra probes: %v", got)
	}

	// DetectFormats=false sends zero protocol probes even when /v1/models returns 200.
	rs2 := newRelayServer(t, func(method, path string, _ http.Header, _ string) relayReply {
		if method == "GET" && path == "/v1/models" {
			return relayReply{status: 200, body: `{"data":[{"id":"m1"}]}`}
		}
		return relayReply{status: 400, body: `{"error":"should not be called"}`}
	})
	c2 := customChannel(t, rs2.URL+"/v1", "sk-ok", domain.BalanceAdapterNone)
	c2.DetectFormats = false
	res2 := newReader(&sender{}).Probe(context.Background(), c2)
	if res2.Auth != domain.AuthOK || len(res2.DetectedFormats) != 0 {
		t.Fatalf("disabled detect: auth=%q detected=%v", res2.Auth, res2.DetectedFormats)
	}
	if got := rs2.paths(); !slices.Equal(got, []string{"GET /v1/models"}) {
		t.Fatalf("disabled detect sent extra probes: %v", got)
	}
}

func TestProbeRelayFormatsTrailingNativeSubPathAndKeyless(t *testing.T) {
	t.Parallel()
	rsAnth := newRelayServer(t, func(method, path string, _ http.Header, _ string) relayReply {
		switch method + " " + path {
		case "GET /anthropic/models":
			return relayReply{status: 404, body: `{"error":"not found"}`}
		case "POST /anthropic/v1/messages":
			return relayReply{status: 400, body: `{"error":{"message":"missing model"}}`}
		}
		return relayReply{}
	})
	cAnth := customChannel(t, rsAnth.URL+"/anthropic", "sk-ant", domain.BalanceAdapterNone)
	cAnth.DetectFormats = true
	resAnth := newReader(&sender{}).Probe(context.Background(), cAnth)
	if !slices.Equal(resAnth.DetectedFormats, []domain.Format{domain.FormatAnthropic}) || len(resAnth.DetectedEndpoints) != 0 {
		t.Fatalf("trailing /anthropic: formats=%v endpoints=%+v", resAnth.DetectedFormats, resAnth.DetectedEndpoints)
	}

	rsGem := newRelayServer(t, func(method, path string, _ http.Header, _ string) relayReply {
		switch method + " " + path {
		case "GET /gemini/models":
			return relayReply{status: 404, body: `{"error":"not found"}`}
		case "GET /gemini/v1beta/models?pageSize=20":
			return relayReply{status: 200, body: `{"models":[{"name":"models/gemini-2.5-flash","supportedGenerationMethods":["generateContent"]}]}`}
		}
		return relayReply{}
	})
	cGem := customChannel(t, rsGem.URL+"/gemini", "", domain.BalanceAdapterNone)
	cGem.DetectFormats = true
	resGem := newReader(&sender{}).Probe(context.Background(), cGem)
	if !slices.Equal(resGem.DetectedFormats, []domain.Format{domain.FormatGoogle}) || len(resGem.DetectedEndpoints) != 0 {
		t.Fatalf("trailing /gemini: formats=%v endpoints=%+v", resGem.DetectedFormats, resGem.DetectedEndpoints)
	}
	for _, p := range rsGem.paths() {
		if strings.Contains(p, "/gemini/gemini/") {
			t.Fatalf("double /gemini path probed: %v", rsGem.paths())
		}
	}
}

func TestProbeRelayFormatsAnthropicBrowserDirectAccessHeader(t *testing.T) {
	t.Parallel()
	checkLocation := func(t *testing.T, loc egress.Location, wantHeader string) {
		t.Helper()
		var gotDirect atomic.Value
		rs := newRelayServer(t, func(method, path string, h http.Header, _ string) relayReply {
			switch method + " " + path {
			case "GET /v1/models":
				return relayReply{status: 404, body: `{"error":"not found"}`}
			case "POST /v1/messages":
				gotDirect.Store(h.Get("Anthropic-Dangerous-Direct-Browser-Access"))
				return relayReply{status: 400, body: `{"type":"error","error":{"type":"invalid_request_error","message":"model required"}}`}
			}
			return relayReply{}
		})
		c := customChannel(t, rs.URL+"/v1", "sk-relay", domain.BalanceAdapterNone)
		c.DetectFormats = true
		c.Target = egress.Target{Location: loc, Owner: "o"}
		res := newReader(&sender{}).Probe(t.Context(), c)
		if !slices.Equal(res.DetectedFormats, []domain.Format{domain.FormatAnthropic}) {
			t.Fatalf("loc %s: DetectedFormats = %v, want [anthropic]", loc, res.DetectedFormats)
		}
		got, _ := gotDirect.Load().(string)
		if got != wantHeader {
			t.Fatalf("loc %s: Anthropic-Dangerous-Direct-Browser-Access = %q, want %q", loc, got, wantHeader)
		}
	}

	checkLocation(t, egress.LocationBrowser, "true")
	checkLocation(t, egress.LocationServer, "")
}
