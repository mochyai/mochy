package protocol_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// field is a request body path and its value; nil is absent.
type field struct {
	path []string
	want any
}

func at(body map[string]any, path ...string) any {
	var v any = body
	for _, k := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// chatBody is the body a Chat Completions channel of format f sends for
// the catalog model id at level, its levels the user's when custom.
func chatBody(t *testing.T, f domain.Format, id string, level kernel.ThinkingLevel, custom bool, params domain.DialectParams) map[string]any {
	t.Helper()
	fam, _ := domain.EmbeddedModelBundle().FamilyOf(id)
	srv := fakeoai.New(t, fakeoai.Text("ok"))
	a := newFormatAttempt(t, srv, newUpstream(srv), f, app.ModelConfig{Upstream: "gateway-id", Thinking: level,
		Family: fam, CustomThinking: custom, Params: params})
	if _, err := a.client.Generate(t.Context(), history()); err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(srv.Requests()[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	return body
}

// Old TestOpenAIAdapter_ReasoningEffortPerLevel, VendorSwitches and
// TestOpenAIAdapter_NoReasoningForUnsupportedModel (code:model#47, #48,
// commits-1#10, main-910e189#10, #11): each family's official encoding on
// Chat Completions, by the catalog model's family, whatever upstream id.
func TestChatThinkingPerFamily(t *testing.T) {
	t.Parallel()
	effort := []string{"reasoning_effort"}
	thinkingType := []string{"thinking", "type"}
	enable := []string{"enable_thinking"}
	for _, c := range []struct {
		name, id string
		level    kernel.ThinkingLevel
		fields   []field
	}{
		{"unset sends nothing", "deepseek-v4-pro", "", []field{{effort, nil}, {[]string{"thinking"}, nil}}},
		{"deepseek off", "deepseek-v4-pro", "off", []field{{thinkingType, "disabled"}, {effort, nil}}},
		{"deepseek high", "deepseek-v4-pro", "high", []field{{thinkingType, "enabled"}, {effort, "high"}}},
		{"deepseek max", "deepseek-v4-pro", "max", []field{{thinkingType, "enabled"}, {effort, "max"}}},
		{"glm medium to high", "glm-5.3", "medium", []field{{effort, "high"}, {[]string{"thinking"}, nil}}},
		{"kimi low", "kimi-k3", "low", []field{{effort, "low"}, {[]string{"thinking"}, nil}}},
		{"grok xhigh", "grok-4.7", "xhigh", []field{{effort, "xhigh"}}},
		{"qwen off", "qwen3.8-max", "off", []field{{enable, false}, {effort, nil}}},
		{"qwen high", "qwen3.8-max", "high", []field{{enable, true}, {effort, nil}}},
		{"minimax off", "minimax-m3", "off", []field{{thinkingType, "disabled"}, {effort, nil}}},
		{"minimax high", "minimax-m3", "high", []field{{thinkingType, "adaptive"}, {effort, nil}}},
		{"doubao medium", "doubao-seed-2-1-pro", "medium", []field{{thinkingType, "enabled"}, {effort, "medium"}}},
		{"doubao off", "doubao-seed-2-1-pro", "off", []field{{thinkingType, "disabled"}, {effort, nil}}},
		{"mimo high", "mimo-v2.6-pro", "high", []field{{thinkingType, "enabled"}, {effort, nil}}},
		{"muse low", "muse-spark-1.3", "low", []field{{effort, "low"}}},
		{"luna off is none", "gpt-6-luna", "off", []field{{effort, "none"}}},
		{"luna max is xhigh on chat", "gpt-6-luna", "max", []field{{effort, "xhigh"}}},
		{"terra off is none", "gpt-5.6-terra", "off", []field{{effort, "none"}}},
		{"sol max", "gpt-6.1-sol", "max", []field{{effort, "max"}}},
		{"claude over chat", "claude-opus-5-5", "high", []field{{effort, "high"}, {[]string{"thinking"}, nil}}},
		{"gemini over chat", "gemini-4-argon", "medium", []field{{effort, "medium"}}},
		{"no family, off", "ernie-5", "off", []field{{effort, nil}}},
		{"gpt-4o is no family", "gpt-4o", "off", []field{{effort, nil}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			body := chatBody(t, domain.FormatOpenAI, c.id, c.level, false, nil)
			check(t, body, c.fields)
		})
	}
}

// Old TestUserLadderEncodingPerProtocol, Chat Completions rows: on a user's
// ladder every word but off goes as reasoning_effort beside the family's
// switch on; off is the family's switch off, else effort none.
func TestChatThinkingUserLadder(t *testing.T) {
	t.Parallel()
	effort := []string{"reasoning_effort"}
	for _, c := range []struct {
		name, id string
		format   domain.Format
		level    kernel.ThinkingLevel
		fields   []field
	}{
		{"word", "my-model", domain.FormatOpenAI, "low", []field{{effort, "low"}}},
		{"off", "my-model", domain.FormatOpenAI, "off", []field{{effort, "none"}}},
		{"switch family word", "qwen3.8-max", domain.FormatOpenAI, "low", []field{{effort, "low"}, {[]string{"enable_thinking"}, true}}},
		{"switch family off", "qwen3.8-max", domain.FormatOpenAI, "off", []field{{effort, nil}, {[]string{"enable_thinking"}, false}}},
		{"deepseek off on newapi", "deepseek-v4-pro", domain.FormatNewAPI, "off", []field{{effort, nil}, {[]string{"thinking", "type"}, "disabled"}}},
		{"luna max on user ladder", "gpt-6-luna", domain.FormatOpenAI, "max", []field{{effort, "max"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			check(t, chatBody(t, c.format, c.id, c.level, true, nil), c.fields)
		})
	}
}

// main-910e189#19: ollama, newapi and deepseek channels speak Chat
// Completions and encode thinking by family as openai does.
func TestChatFormatsEncodeByFamily(t *testing.T) {
	t.Parallel()
	for _, f := range []domain.Format{domain.FormatOpenAI, domain.FormatNewAPI, domain.FormatOllama, domain.FormatDeepSeek} {
		check(t, chatBody(t, f, "deepseek-v4-pro", "off", false, nil), []field{{[]string{"thinking", "type"}, "disabled"}})
		check(t, chatBody(t, f, "qwen3.8-max", "high", false, nil), []field{{[]string{"enable_thinking"}, true}})
	}
}

// The ladder the model list shows for a Chat Completions channel is the one
// its requests are encoded on: each level of it goes out as itself, and max
// goes as the ladder's top.
func TestChatLaddersMatchRequests(t *testing.T) {
	t.Parallel()
	effort := []string{"reasoning_effort"}
	fam, _ := domain.EmbeddedModelBundle().FamilyOf("gpt-6-luna")
	for _, f := range []domain.Format{domain.FormatOpenAI, domain.FormatNewAPI, domain.FormatOllama, domain.FormatDeepSeek} {
		levels := fam.Levels(f)
		for _, l := range levels {
			want := string(l)
			if l == kernel.ThinkingOff {
				want = "none"
			}
			check(t, chatBody(t, f, "gpt-6-luna", l, false, nil), []field{{effort, want}})
		}
		top := levels[len(levels)-1]
		check(t, chatBody(t, f, "gpt-6-luna", kernel.ThinkingMax, false, nil), []field{{effort, string(top)}})
	}
}

// A channel's own dialect params are the operator's: they win over the
// family's fields.
func TestChannelParamsOverFamilyFields(t *testing.T) {
	t.Parallel()
	body := chatBody(t, domain.FormatOpenAI, "qwen3.8-max", "off", false, domain.DialectParams{"enable_thinking": "on", "service_tier": "flex"})
	check(t, body, []field{{[]string{"enable_thinking"}, "on"}, {[]string{"service_tier"}, "flex"}})
}

// Auto is a choice distinct from unset and from every custom ladder word.
// Only a family with an explicit automatic mode sends a switch for it.
func TestAutoThinkingFields(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		format domain.Format
		model  string
		mode   any
	}{
		{domain.FormatOpenAI, "minimax-m3", "adaptive"},
		{domain.FormatNewAPI, "minimax-m3", "adaptive"},
		{domain.FormatOllama, "minimax-m3", "adaptive"},
		{domain.FormatDeepSeek, "minimax-m3", "adaptive"},
		{domain.FormatOpenAI, "claude-sonnet-5-5", nil},
		{domain.FormatOpenAI, "deepseek-v4-pro", nil},
		{domain.FormatOpenAI, "glm-5.3", nil},
		{domain.FormatOpenAI, "kimi-k3", nil},
		{domain.FormatOpenAI, "grok-4.7", nil},
		{domain.FormatOpenAI, "qwen3.8-max", nil},
		{domain.FormatOpenAI, "doubao-seed-2-1-pro", nil},
		{domain.FormatOpenAI, "mimo-v2.6-pro", nil},
		{domain.FormatOpenAI, "muse-spark-1.3", nil},
		{domain.FormatOpenAI, "gpt-6-luna", nil},
		{domain.FormatOpenAI, "my-model", nil},
		{domain.FormatOpenRouter, "minimax/minimax-m3", nil},
		{domain.FormatOpenRouter, "anthropic/claude-opus-5-5", nil},
	} {
		for _, custom := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/%s/custom=%t", c.format, c.model, custom), func(t *testing.T) {
				declared := domain.ThinkingSupport{}
				if custom {
					declared.Levels = []kernel.ThinkingLevel{kernel.ThinkingOff, "deep"}
				}
				for _, want := range []kernel.ThinkingLevel{kernel.ThinkingAuto, ""} {
					level := domain.ResolveThinking(want, domain.EmbeddedModelBundle().EffectiveThinking(c.model, declared))
					body := chatBody(t, c.format, c.model, level, custom, nil)
					var mode any
					if want == kernel.ThinkingAuto {
						mode = c.mode
					}
					check(t, body, []field{{[]string{"thinking", "type"}, mode},
						{[]string{"reasoning_effort"}, nil}, {[]string{"reasoning"}, nil}, {[]string{"enable_thinking"}, nil}})
				}
			})
		}
	}
}

func check(t *testing.T, body map[string]any, fields []field) {
	t.Helper()
	for _, f := range fields {
		if got := at(body, f.path...); !reflect.DeepEqual(got, f.want) {
			encoded, _ := json.Marshal(body)
			t.Errorf("%v = %v, want %v: %s", f.path, got, f.want, encoded)
		}
	}
}
