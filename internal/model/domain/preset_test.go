package domain

import (
	"net/url"
	"regexp"
	"slices"
	"testing"
)

// Ports of the old internal/channelpreset tests (main #161).

// Every host a channel is known by, and addresses that are none of them.
func TestMatch(t *testing.T) {
	for _, tt := range []struct{ baseURL, want string }{
		{"https://openrouter.ai/api/v1", "openrouter"},
		{"https://aihubmix.com/v1", "aihubmix"},
		{"https://api.aihubmix.com/v1", "aihubmix"},
		{"https://api.inferera.com/v1", "aihubmix"},
		{"https://api.siliconflow.cn/v1", "siliconflow-cn"},
		{"https://api.deepseek.com", "deepseek"},
		{"https://api.moonshot.cn/v1", "moonshotai-cn"},
		{"https://open.bigmodel.cn/api/paas/v4", "zhipuai"},
		{"https://dashscope.aliyuncs.com/compatible-mode/v1", "alibaba-cn"},
		{"https://api.minimax.cn/v1", "minimax-cn"},
		{"https://api.minimaxi.com/v1", "minimax-cn"},
		{"https://api.openai.com/v1", "openai"},
		{"https://api.anthropic.com", "anthropic"},
		{"https://generativelanguage.googleapis.com", "google"},
		{"https://api.x.ai/v1", "xai"},
		{"https://us.api.x.ai/v1", "xai"},
		// The host decides, whatever the path, port or case.
		{"https://API.DeepSeek.com/anthropic", "deepseek"},
		{"https://aihubmix.com:443/v1/v1", "aihubmix"},
		{"http://api.deepseek.com/v1", "deepseek"},
		// Not one of them: a proxy, a subdomain, a lookalike, no address.
		{"https://my-proxy.example.com/openrouter.ai", ""},
		{"https://eu.openrouter.ai/api/v1", ""},
		{"https://api.deepseek.com.evil.test", ""},
		{"https://api.moonshot.ai/v1", ""},
		{"api.deepseek.com", ""},
		{"", ""},
		{"://bad", ""},
	} {
		p, ok := MatchPreset(tt.baseURL)
		got := ""
		if ok {
			got = p.ID
		}
		if got != tt.want {
			t.Errorf("MatchPreset(%q) = %q, want %q", tt.baseURL, got, tt.want)
		}
	}
}

// Each channel's own address is known as it.
func TestMatchOwnBaseURL(t *testing.T) {
	for _, p := range Presets() {
		if got, ok := MatchPreset(p.BaseURL); !ok || got.ID != p.ID {
			t.Errorf("%s: its base_url is not known as it", p.ID)
		}
	}
}

var (
	date    = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	lists   = []string{ListOpenAI, ListOpenRouter, ListAnthropic, ListGemini, ListNone}
	bals    = []string{"", "deepseek", "moonshot", "openrouter_key", "siliconflow"}
	schemas = []string{"", BalanceSchemaWalletInfos, BalanceSchemaAvailableBalance, BalanceSchemaKeyQuota, BalanceSchemaUserInfoTotal}
)

// The file holds what the channel creation and the readers rely on; every
// format is one a channel stores, and the endpoints are valid for them.
func TestChannelsAreWellFormed(t *testing.T) {
	all := Presets()
	if len(all) != 12 {
		t.Fatalf("%d channels, want 12", len(all))
	}
	ids, hosts := map[string]bool{}, map[string]string{}
	for _, p := range all {
		if p.ID == "" || ids[p.ID] {
			t.Errorf("id %q empty or repeated", p.ID)
		}
		ids[p.ID] = true
		if p.Name == "" || !slices.Contains([]string{"relay", "cn", "intl"}, p.Group) {
			t.Errorf("%s: name %q, group %q", p.ID, p.Name, p.Group)
		}
		for _, h := range p.Match {
			if other, dup := hosts[h]; dup {
				t.Errorf("host %s in %s and %s", h, other, p.ID)
			}
			hosts[h] = p.ID
		}
		if _, err := ParseBaseURL(p.BaseURL); err != nil || len(p.Formats) == 0 {
			t.Errorf("%s: base_url %v, formats %v", p.ID, err, p.Formats)
		}
		fs, err := p.ChannelFormats()
		if err != nil || len(fs) != len(p.Formats) {
			t.Errorf("%s: formats %v: %v", p.ID, p.Formats, err)
		}
		if err := p.ChannelEndpoints().validate(fs); err != nil {
			t.Errorf("%s: endpoints: %v", p.ID, err)
		}
		if !slices.Contains(lists, p.ModelList) || !slices.Contains(bals, p.Balance) || !slices.Contains(schemas, p.BalanceSchema) {
			t.Errorf("%s: model_list %q, balance %q, balance_schema %q", p.ID, p.ModelList, p.Balance, p.BalanceSchema)
		}
		hasBalance := p.Balance != ""
		if hasBalance != (p.BalancePath != "") || hasBalance != (p.BalanceSchema != "") {
			t.Errorf("%s: balance=%q, balance_path=%q, balance_schema=%q must be all set or all empty", p.ID, p.Balance, p.BalancePath, p.BalanceSchema)
		}
		if p.BalancePath != "" && p.BalancePath[0] != '/' {
			t.Errorf("%s: balance_path %q must start with /", p.ID, p.BalancePath)
		}
		if p.CatalogPath != "" && p.CatalogPath[0] != '/' {
			t.Errorf("%s: catalog_path %q must start with /", p.ID, p.CatalogPath)
		}
		if !date.MatchString(p.VerifiedAt) {
			t.Errorf("%s: verified_at %q", p.ID, p.VerifiedAt)
		}
		for _, l := range []string{p.Links.APIKey, p.Links.Console, p.Links.Docs, p.Links.Models, p.Links.Billing} {
			if u, err := url.Parse(l); l != "" && (err != nil || u.Scheme != "https") {
				t.Errorf("%s: link %q", p.ID, l)
			}
		}
		for _, h := range p.KeyHints {
			if h.Prefix == "" || h.Text == "" || !slices.Contains([]string{"info", "warn"}, h.Level) {
				t.Errorf("%s: key hint %+v", p.ID, h)
			}
		}
	}
}

// OpenRouter's attribution: the site address when there is one, the title
// always; AiHubMix's APP-Code is not sent while it is empty.
func TestRequestHeaders(t *testing.T) {
	for _, tt := range []struct {
		name, baseURL, site string
		want                map[string]string
	}{
		{"openrouter with site", "https://openrouter.ai/api/v1", "https://chat.example.com", map[string]string{"HTTP-Referer": "https://chat.example.com", "X-OpenRouter-Title": "Mochy"}},
		{"openrouter without site", "https://openrouter.ai/api/v1", "", map[string]string{"X-OpenRouter-Title": "Mochy"}},
		{"aihubmix empty app code", "https://aihubmix.com/v1", "https://chat.example.com", nil},
		{"channel without headers", "https://api.deepseek.com", "https://chat.example.com", nil},
	} {
		p, ok := MatchPreset(tt.baseURL)
		if !ok {
			t.Fatalf("%s: %s is no known channel", tt.name, tt.baseURL)
		}
		got := p.RequestHeaders(tt.site)
		if len(got) != len(tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
			continue
		}
		for k, v := range tt.want {
			if got[k] != v {
				t.Errorf("%s: %s = %q, want %q", tt.name, k, got[k], v)
			}
		}
	}
}

// Presets hands out copies: a caller changing one does not change the file.
func TestListIsACopy(t *testing.T) {
	a := Presets()
	a[0].Name = "changed"
	if Presets()[0].Name == "changed" {
		t.Fatal("Presets shares its backing array")
	}
}
