package domain

import (
	"errors"
	"maps"
	"strings"
	"testing"
)

func endpointChannel(t *testing.T, fs ...Format) *Channel {
	t.Helper()
	c, err := NewChannel("ch1", alice, "n", "https://channel.test/v1", FormatOpenAI, server, sealed, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetFormats(fs); err != nil {
		t.Fatal(err)
	}
	return c
}

// Old TestValidateEndpoints; the server also refuses every link-local address and,
// for a base endpoint, what base_url refuses.
func TestValidateEndpoints(t *testing.T) {
	full := func(u string) Endpoint { return Endpoint{Mode: EndpointFull, URL: u} }
	base := func(u string) Endpoint { return Endpoint{Mode: EndpointBase, URL: u} }
	for _, tt := range []struct {
		name      string
		endpoints Endpoints
		wantErr   string // "" accepts
	}{
		{"none", nil, ""},
		{"empty", Endpoints{}, ""},
		{"base", Endpoints{FormatAnthropic: base("https://relay.test/claude")}, ""},
		{"full", Endpoints{FormatOpenAI: full("https://relay.test/v2/chat?x=1")}, ""},
		{"full with model", Endpoints{FormatOpenAI: full("https://relay.test/{model}/chat")}, ""},
		{"gemini full", Endpoints{FormatGoogle: full("https://relay.test/gemini/{model}:{method}")}, ""},
		{"loopback http", Endpoints{FormatOpenAI: base("http://127.0.0.1:11434/v1")}, ""},
		{"unknown format", Endpoints{"soap": base("https://relay.test")}, "unknown request format"},
		{"format not the channel's", Endpoints{FormatOpenRouter: base("https://relay.test")}, "not one of the channel's formats"},
		{"unknown mode", Endpoints{FormatOpenAI: {Mode: "path", URL: "https://relay.test"}}, "mode must be"},
		{"no mode", Endpoints{FormatOpenAI: {URL: "https://relay.test"}}, "mode must be"},
		{"no url", Endpoints{FormatOpenAI: base("")}, "url must be set"},
		{"spaces", Endpoints{FormatOpenAI: base(" https://relay.test")}, "url must be set"},
		{"relative", Endpoints{FormatOpenAI: full("/v1/chat")}, "scheme"},
		{"no host", Endpoints{FormatOpenAI: full("https:///v1/chat")}, "hostname"},
		{"other scheme", Endpoints{FormatOpenAI: full("ftp://relay.test/chat")}, "scheme"},
		{"metadata address", Endpoints{FormatOpenAI: full("http://169.254.169.254/latest")}, "metadata"},
		{"metadata base", Endpoints{FormatOpenAI: base("http://169.254.169.254/latest")}, "link-local"},
		{"nul", Endpoints{FormatOpenAI: full("https://relay.test/a\x00b")}, "invalid"},
		{"placeholder in host", Endpoints{FormatOpenAI: full("https://{model}.relay.test/chat")}, "invalid"},
		{"placeholder in base", Endpoints{FormatOpenAI: base("https://relay.test/{model}")}, "no placeholders"},
		{"gemini without method", Endpoints{FormatGoogle: full("https://relay.test/{model}:generateContent")}, "{model} and {method}"},
		{"gemini without model", Endpoints{FormatGoogle: full("https://relay.test/m:{method}")}, "{model} and {method}"},
		{"method outside gemini", Endpoints{FormatOpenAI: full("https://relay.test/{model}:{method}")}, "only for Gemini"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := endpointChannel(t, FormatOpenAI, FormatAnthropic, FormatGoogle)
			before := c.Endpoints()
			err := c.SetEndpoints(tt.endpoints)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("rejected: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrInvalidEndpoints) || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want ErrInvalidEndpoints containing %q", err, tt.wantErr)
			}
			if !maps.Equal(c.Endpoints(), before) {
				t.Fatalf("endpoints changed on error: %v", c.Endpoints())
			}
		})
	}
}

// Old TestPruneEndpointsKeepsOnlyTheChannelsFormats, through SetFormats.
func TestSetFormatsPrunesEndpoints(t *testing.T) {
	c := endpointChannel(t, FormatOpenAI, FormatAnthropic, FormatGoogle)
	e := Endpoint{Mode: EndpointBase, URL: "https://relay.test"}
	if err := c.SetEndpoints(Endpoints{FormatOpenAI: e, FormatGoogle: e}); err != nil {
		t.Fatal(err)
	}
	if err := c.SetFormats([]Format{FormatOpenAI, FormatAnthropic}); err != nil {
		t.Fatal(err)
	}
	if got := c.Endpoints(); !maps.Equal(got, Endpoints{FormatOpenAI: e}) {
		t.Fatalf("pruned = %v", got)
	}
	if got := RestoreChannel(ChannelSnapshot{ID: "x", Scope: alice, Format: FormatOpenAI}).Endpoints(); got == nil || len(got) != 0 {
		t.Fatalf("restored without endpoints = %#v, want empty", got)
	}
}

// Old TestProviderAddress: a format without an endpoint follows the
// channel; a base endpoint replaces its base URL; a full one keeps the
// base URL for the SDK and adds the address replacing its URL.
func TestChannelAddress(t *testing.T) {
	c := endpointChannel(t, FormatOpenAI, FormatAnthropic, FormatGoogle)
	if err := c.SetEndpoints(Endpoints{
		FormatAnthropic: {Mode: EndpointBase, URL: "https://relay.test/claude/"},
		FormatGoogle:    {Mode: EndpointFull, URL: "https://relay.test/g/{model}:{method}?key=x"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		format         Format
		base, endpoint string
	}{
		{FormatOpenAI, "https://channel.test/v1", ""},
		{FormatAnthropic, "https://relay.test/claude", ""},
		{FormatGoogle, "https://channel.test/v1", "https://relay.test/g/{model}:{method}?key=x"},
	} {
		base, endpoint := c.Address(tt.format)
		if base != tt.base || endpoint != tt.endpoint {
			t.Errorf("%s: %q %q, want %q %q", tt.format, base, endpoint, tt.base, tt.endpoint)
		}
	}
}

// Old TestProviderEndpointsResolvePerFormat: a candidate carries the
// address of the format its binding calls through.
func TestCandidateAddressPerFormat(t *testing.T) {
	m, err := NewCatalogModel("m", alice, "n", thinkingCaps)
	if err != nil {
		t.Fatal(err)
	}
	c := endpointChannel(t, FormatOpenAI, FormatAnthropic)
	if err := c.SetEndpoints(Endpoints{FormatAnthropic: {Mode: EndpointFull, URL: "https://relay.test/claude/messages"}}); err != nil {
		t.Fatal(err)
	}
	for _, f := range []Format{FormatOpenAI, FormatAnthropic} {
		if err := m.Bind(ModelBinding{Channel: c.ID(), Upstream: "up-" + string(f), Formats: set(t, f)}, alice); err != nil {
			t.Fatal(err)
		}
	}
	r, err := resolveCandidates(m, map[ChannelID]*Channel{c.ID(): c},
		map[Location]Readiness{server: {Ready: true}}, "alice", "")
	if err != nil || len(r.Candidates) != 2 {
		t.Fatalf("route %+v %v", r, err)
	}
	want := []struct {
		f        Format
		base, ep string
	}{
		{FormatOpenAI, "https://channel.test/v1", ""},
		{FormatAnthropic, "https://channel.test/v1", "https://relay.test/claude/messages"},
	}
	for i, w := range want {
		if got := r.Candidates[i]; got.Format != w.f || got.BaseURL != w.base || got.Endpoint != w.ep {
			t.Errorf("candidate %d = %s %q %q, want %s %q %q", i, got.Format, got.BaseURL, got.Endpoint, w.f, w.base, w.ep)
		}
	}
}

// Old TestModelTransport_SendsWithinAFullEndpointsBound (biz.RequestBound):
// a full endpoint is bounded by its path up to the model, its query
// dropped; without one the base URL is the bound.
func TestCandidateBound(t *testing.T) {
	for _, tc := range []struct{ base, endpoint, want string }{
		{"https://channel.example/v1", "", "https://channel.example/v1"},
		{"https://channel.example/v1", "https://relay.example/g/models/{model}:{method}?tenant=a", "https://relay.example/g/models/"},
		{"https://channel.example/v1", "https://relay.example/v1/chat/completions?api-version=1", "https://relay.example/v1/chat/completions"},
	} {
		if got := (Candidate{BaseURL: tc.base, Endpoint: tc.endpoint}).Bound(); got != tc.want {
			t.Errorf("Bound(%q, %q) = %q, want %q", tc.base, tc.endpoint, got, tc.want)
		}
	}
}
