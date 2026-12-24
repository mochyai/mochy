package protocol_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	"github.com/mochyai/mochy/internal/model/domain"
)

// presetURLs is the request each known channel's format sends, as its
// vendor documents it (old data/provider/channelpreset_test.go presetURLs).
// A channel created from the list copies its base URL, formats and
// endpoints, so these are what its first chat reaches.
var presetURLs = map[string]string{
	"openrouter/openrouter":    "https://openrouter.ai/api/v1/chat/completions",
	"aihubmix/openai":          "https://aihubmix.com/v1/chat/completions",
	"aihubmix/openai-response": "https://aihubmix.com/v1/responses",
	"aihubmix/anthropic":       "https://aihubmix.com/v1/messages",
	"aihubmix/google":          "https://aihubmix.com/gemini/v1beta/models/gemini-3.8-flash:generateContent",
	"siliconflow-cn/openai":    "https://api.siliconflow.cn/v1/chat/completions",
	"deepseek/openai":          "https://api.deepseek.com/chat/completions",
	"moonshotai-cn/openai":     "https://api.moonshot.cn/v1/chat/completions",
	"zhipuai/openai":           "https://open.bigmodel.cn/api/paas/v4/chat/completions",
	"alibaba-cn/openai":        "https://dashscope.aliyuncs.com/compatible-mode/v1/chat/completions",
	"minimax-cn/openai":        "https://api.minimax.cn/v1/chat/completions",
	"openai/openai-response":   "https://api.openai.com/v1/responses",
	"openai/openai":            "https://api.openai.com/v1/chat/completions",
	"anthropic/anthropic":      "https://api.anthropic.com/v1/messages",
	"google/google":            "https://generativelanguage.googleapis.com/v1beta/models/gemini-3.8-flash:generateContent",
	"xai/openai-response":      "https://api.x.ai/v1/responses",
	"xai/openai":               "https://api.x.ai/v1/chat/completions",
}

const chatReply = `{"id":"c","object":"chat.completion","created":1,"model":"m",` +
	`"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`

// urlSender records the URL of each request and answers one chat reply.
type urlSender struct{ urls []string }

func (*urlSender) Ready(context.Context, egress.Target) egress.Readiness {
	return egress.Readiness{OK: true}
}

func (s *urlSender) Send(_ context.Context, _ egress.Target, r egress.Request) (*egress.Response, error) {
	s.urls = append(s.urls, r.URL)
	return &egress.Response{Status: 200, Header: http.Header{"Content-Type": {"application/json"}},
		Body: func(yield func([]byte, error) bool) { yield([]byte(chatReply), nil) }}, nil
}

// Port of TestPresetRequestURLs (main #161): every format of every known
// channel reaches its documented address through the SDK, endpoints
// applied as a call applies them.
func TestPresetRequestURLs(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for _, p := range domain.Presets() {
		fs, err := p.ChannelFormats()
		if err != nil {
			t.Fatal(err)
		}
		c, err := domain.NewChannel("ch", domain.OwnerScope("o"), p.Name, p.BaseURL, domain.FormatOpenAI,
			domain.Location{Kind: egress.LocationServer}, domain.NoCredential(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.SetFormats(fs); err != nil {
			t.Fatal(err)
		}
		if err := c.SetEndpoints(p.ChannelEndpoints()); err != nil {
			t.Fatal(err)
		}
		for i, f := range fs {
			name := p.ID + "/" + p.Formats[i]
			seen[name] = true
			t.Run(name, func(t *testing.T) {
				want, ok := presetURLs[name]
				if !ok {
					t.Fatalf("no expected URL for %s", name)
				}
				got, err := presetRequestURL(t, c, f)
				if err != nil {
					t.Fatal(err)
				}
				if got != want {
					t.Fatalf("request reached %s, want %s", got, want)
				}
			})
		}
	}
	for name := range presetURLs {
		if !seen[name] {
			t.Errorf("%s is expected but no channel has it", name)
		}
	}
}

// presetRequestURL is the URL the first request of c's format f goes to.
func presetRequestURL(t *testing.T, c *domain.Channel, f domain.Format) (string, error) {
	t.Helper()
	m := protocol.Models{}
	s := &urlSender{}
	slot, h := m.Slot(f, egress.LocationServer)
	rt := egress.RoundTripper(s, egress.Target{Location: egress.LocationServer}, egress.RequestTemplate{
		ID: kernel.RequestID("req-1"), Slot: slot, Header: h,
		Auth: egress.Auth{Header: slot.Header, Prefix: slot.Prefix, Value: kernel.NewSecret("k")}}, nil)
	base, full := c.Address(f)
	model := "m"
	if strings.Contains(full, domain.PlaceholderMethod) || f == domain.FormatGoogle {
		model = "gemini-3.8-flash"
	}
	client, err := m.New(t.Context(), f, app.ModelConfig{BaseURL: base, Endpoint: full, Upstream: model}, rt)
	if err != nil {
		return "", err
	}
	// The answer is a chat completion, which only Chat Completions clients
	// read; only the address matters here.
	_, _ = client.Generate(t.Context(), []*schema.Message{schema.UserMessage("hi")})
	if len(s.urls) == 0 {
		t.Fatal("nothing sent")
	}
	return s.urls[0], nil
}
