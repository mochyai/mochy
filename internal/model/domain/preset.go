package domain

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// preset/channels.json holds the well-known channel presets: formats keep
// the stored names and optional probe metadata (catalog_path, balance_path,
// balance_schema) drives generic readers without channel-specific code.
//
//go:embed preset/channels.json
var presetsJSON []byte

// PresetEndpoint is where a known channel sends one format.
type PresetEndpoint struct {
	Mode string `json:"mode"`
	URL  string `json:"url"`
}

// PresetKeyHint is what is said of one kind of key: what it is, or a risk of
// using it here.
type PresetKeyHint struct {
	Prefix string `json:"prefix"`
	Level  string `json:"level"`
	Text   string `json:"text"`
}

// PresetLinks are a known channel's pages, only those verified.
type PresetLinks struct {
	APIKey  string `json:"api_key,omitempty"`
	Console string `json:"console,omitempty"`
	Docs    string `json:"docs,omitempty"`
	Models  string `json:"models,omitempty"`
	Billing string `json:"billing,omitempty"`
}

// Preset is one well-known channel (main #161). BaseURL, Formats and
// Endpoints are what a new channel copies; the rest is read through
// MatchPreset when the channel is used, so nothing of it is stored. A
// channel is known as a preset by its base URL's host alone.
type Preset struct {
	ID          string                    `json:"id"`
	Name        string                    `json:"name"`
	Group       string                    `json:"group"`
	Match       []string                  `json:"match"`
	BaseURL     string                    `json:"base_url"`
	Formats     []string                  `json:"formats"`
	Endpoints   map[string]PresetEndpoint `json:"endpoints,omitempty"`
	ModelList   string                    `json:"model_list"`
	CatalogPath string                    `json:"catalog_path,omitempty"`
	// Check is a GET path, relative to the base URL, that tells whether the
	// key works when the model list cannot.
	Check         string          `json:"check,omitempty"`
	Balance       string          `json:"balance,omitempty"`
	BalancePath   string          `json:"balance_path,omitempty"`
	BalanceSchema string          `json:"balance_schema,omitempty"`
	Currency      string          `json:"currency,omitempty"`
	KeyPrefixes   []string        `json:"key_prefixes,omitempty"`
	KeyHints      []PresetKeyHint `json:"key_hints,omitempty"`
	Links         PresetLinks     `json:"links"`
	// Headers go on every request to the channel; see RequestHeaders.
	Headers    map[string]string `json:"headers,omitempty"`
	VerifiedAt string            `json:"verified_at"`
}

// Protocol-level model list readers.
const (
	ListOpenAI     = "openai"
	ListOpenRouter = "openrouter"
	ListAnthropic  = "anthropic"
	ListGemini     = "gemini"
	ListNone       = "none"
)

// Schema-based balance response readers configured by preset data.
const (
	BalanceSchemaWalletInfos      = "wallet_infos"
	BalanceSchemaAvailableBalance = "available_balance"
	BalanceSchemaKeyQuota         = "key_quota"
	BalanceSchemaUserInfoTotal    = "user_info_total"
)

// SiteURL is the placeholder a header value takes for this deployment's
// site address.
const SiteURL = "{site_url}"

// oldResponses is the old name of FormatOpenAIResponses, which the file
// keeps.
const oldResponses = "openai-response"

var presets = mustLoadPresets()

func mustLoadPresets() []Preset {
	var out []Preset
	if err := json.Unmarshal(presetsJSON, &out); err != nil {
		panic("model/domain: preset/channels.json: " + err.Error())
	}
	return out
}

// Presets returns the known channels in the order they are shown.
func Presets() []Preset { return append([]Preset(nil), presets...) }

// MatchPreset returns the known channel whose hosts include baseURL's
// host, whole and lowercased.
func MatchPreset(baseURL string) (Preset, bool) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return Preset{}, false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return Preset{}, false
	}
	for _, p := range presets {
		for _, h := range p.Match {
			if h == host {
				return p, true
			}
		}
	}
	return Preset{}, false
}

// RequestHeaders are p's headers, siteURL put for SiteURL; a header whose
// value comes out empty is not sent.
func (p Preset) RequestHeaders(siteURL string) map[string]string {
	var out map[string]string
	for name, value := range p.Headers {
		value = strings.TrimSpace(strings.ReplaceAll(value, SiteURL, siteURL))
		if value == "" {
			continue
		}
		if out == nil {
			out = make(map[string]string, len(p.Headers))
		}
		out[name] = value
	}
	return out
}

// ChannelFormats are p's formats as a channel stores them.
func (p Preset) ChannelFormats() ([]Format, error) {
	out := make([]Format, len(p.Formats))
	for i, s := range p.Formats {
		f, err := ParseStoredFormat(presetFormat(s))
		if err != nil {
			return nil, fmt.Errorf("preset %s: %w", p.ID, err)
		}
		out[i] = f
	}
	return out, nil
}

// ChannelEndpoints are p's endpoints as a channel stores them.
func (p Preset) ChannelEndpoints() Endpoints {
	out := make(Endpoints, len(p.Endpoints))
	for f, e := range p.Endpoints {
		out[Format(presetFormat(f))] = Endpoint{Mode: EndpointMode(e.Mode), URL: e.URL}
	}
	return out
}

func presetFormat(s string) string {
	if s == oldResponses {
		return string(FormatOpenAIResponses)
	}
	return s
}
