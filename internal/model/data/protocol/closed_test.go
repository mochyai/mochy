package protocol_test

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/llm"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// closedSchema is a tool's parameters closed at every object level, as
// toolrt builds every tool's.
const closedSchema = `{"type":"object","additionalProperties":false,"required":["items"],"properties":{` +
	`"items":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["label"],` +
	`"properties":{"label":{"type":"string"}}}}}}`

func closedTool(t *testing.T) *llm.ToolInfo {
	t.Helper()
	js, err := llm.NewParamsOneOfByParams(map[string]*llm.ParameterInfo{}).ToJSONSchema()
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(closedSchema), js); err != nil {
		t.Fatal(err)
	}
	return &llm.ToolInfo{Name: "pick", Desc: "Pick items.", ParamsOneOf: llm.NewParamsOneOfByJSONSchema(js)}
}

func decoded(t *testing.T, s string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// Every format sends a closed schema whole, where it carries the
// parameters: Chat Completions and OpenRouter as function.parameters,
// Gemini as parametersJsonSchema (the full JSON Schema field, which takes
// additionalProperties). Anthropic's input_schema carries the top level's
// properties and required, so the nested objects stay closed and the top
// level's flag is not sent, as in the old system.
func TestClosedToolSchemaOnTheWire(t *testing.T) {
	t.Parallel()
	whole := decoded(t, closedSchema)
	props := decoded(t, closedSchema).(map[string]any)["properties"]
	for _, tt := range []struct {
		name  string
		f     domain.Format
		cfg   app.ModelConfig
		reply wireReply
		got   func(tool map[string]any) any
		want  any
	}{
		{"anthropic properties", domain.FormatAnthropic, claudeCfg("claude-opus-5-5", "", false), claudeText("ok"),
			func(tl map[string]any) any { return tl["input_schema"].(map[string]any)["properties"] }, props},
		{"anthropic top level", domain.FormatAnthropic, claudeCfg("claude-opus-5-5", "", false), claudeText("ok"),
			func(tl map[string]any) any { return tl["input_schema"].(map[string]any)["additionalProperties"] }, nil},
		{"google", domain.FormatGoogle, geminiCfg("gemini-3.8-flash", "", false), geminiJSON(geminiOK),
			func(tl map[string]any) any {
				return tl["functionDeclarations"].([]any)[0].(map[string]any)["parametersJsonSchema"]
			}, whole},
		{"responses", domain.FormatOpenAIResponses, app.ModelConfig{}, respReply(false, "ok"),
			func(tl map[string]any) any { return tl["parameters"] }, whole},
	} {
		t.Run(tt.name, func(t *testing.T) {
			n := newNative(t, tt.reply)
			bound, err := n.attempt(tt.f, tt.cfg).client.WithTools([]*llm.ToolInfo{closedTool(t)})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := bound.Generate(t.Context(), hi()); err != nil {
				t.Fatal(err)
			}
			tools, _ := n.requests()[0].Body["tools"].([]any)
			if len(tools) != 1 {
				t.Fatalf("tools %s", n.requests()[0].Raw)
			}
			if got := tt.got(tools[0].(map[string]any)); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("sent %v, want %v", got, tt.want)
			}
		})
	}
	for _, f := range []domain.Format{domain.FormatOpenAI, domain.FormatOpenRouter} {
		t.Run(string(f), func(t *testing.T) {
			srv := fakeoai.New(t, fakeoai.Text("ok"))
			a := newFormatAttempt(t, srv, newUpstream(srv), f, app.ModelConfig{Upstream: "gpt-6-luna"})
			bound, err := a.client.WithTools([]*llm.ToolInfo{closedTool(t)})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := bound.Generate(t.Context(), hi()); err != nil {
				t.Fatal(err)
			}
			var body struct {
				Tools []struct {
					Function struct {
						Parameters any `json:"parameters"`
					} `json:"function"`
				} `json:"tools"`
			}
			if err := json.Unmarshal(srv.Requests()[0].Body, &body); err != nil || len(body.Tools) != 1 {
				t.Fatalf("body %s: %v", srv.Requests()[0].Body, err)
			}
			if got := body.Tools[0].Function.Parameters; !reflect.DeepEqual(got, whole) {
				t.Fatalf("sent %v, want %v", got, whole)
			}
		})
	}
}

// Ordered tool properties and required names survive Anthropic's
// input_schema (*llm.OrderedSchemas) and Chat Completions' raw parameters,
// while Responses and Gemini keep every property and required entry.
func TestToolSchemaOrderOnTheWire(t *testing.T) {
	t.Parallel()
	const orderedSchema = `{"type":"object","additionalProperties":false,"required":["z_first","m_third"],` +
		`"properties":{"z_first":{"type":"string"},"a_second":{"type":"integer"},"m_third":{"type":"boolean"}}}`
	props := llm.NewOrderedSchemas()
	props.Set("z_first", &llm.JSONSchema{Type: "string"})
	props.Set("a_second", &llm.JSONSchema{Type: "integer"})
	props.Set("m_third", &llm.JSONSchema{Type: "boolean"})
	js := &llm.JSONSchema{
		Type:                 "object",
		AdditionalProperties: llm.FalseSchema,
		Required:             []string{"z_first", "m_third"},
		Properties:           props,
	}
	tool := &llm.ToolInfo{Name: "ordered", Desc: "Ordered.", ParamsOneOf: llm.NewParamsOneOfByJSONSchema(js)}
	wantProps := `{"z_first":{"type":"string"},"a_second":{"type":"integer"},"m_third":{"type":"boolean"}}`
	wantReq := `["z_first","m_third"]`
	checkOrder := func(t *testing.T, raw []byte) {
		t.Helper()
		zi := bytes.Index(raw, []byte(`"z_first"`))
		ai := bytes.Index(raw, []byte(`"a_second"`))
		mi := bytes.Index(raw, []byte(`"m_third"`))
		if !(zi >= 0 && zi < ai && ai < mi) {
			t.Fatalf("property order changed in %s", raw)
		}
	}

	t.Run("anthropic", func(t *testing.T) {
		n := newNative(t, claudeText("ok"))
		bound, err := n.attempt(domain.FormatAnthropic, claudeCfg("claude-opus-5-5", "", false)).client.WithTools([]*llm.ToolInfo{tool})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := bound.Generate(t.Context(), hi()); err != nil {
			t.Fatal(err)
		}
		var body struct {
			Tools []struct {
				InputSchema struct {
					Properties json.RawMessage `json:"properties"`
					Required   json.RawMessage `json:"required"`
				} `json:"input_schema"`
			} `json:"tools"`
		}
		if err := json.Unmarshal(n.requests()[0].Raw, &body); err != nil || len(body.Tools) != 1 {
			t.Fatalf("raw=%s err=%v", n.requests()[0].Raw, err)
		}
		if string(body.Tools[0].InputSchema.Properties) != wantProps {
			t.Fatalf("properties=%s, want %s", body.Tools[0].InputSchema.Properties, wantProps)
		}
		if string(body.Tools[0].InputSchema.Required) != wantReq {
			t.Fatalf("required=%s, want %s", body.Tools[0].InputSchema.Required, wantReq)
		}
	})

	t.Run("chat raw", func(t *testing.T) {
		srv := fakeoai.New(t, fakeoai.Text("ok"))
		a := newFormatAttempt(t, srv, newUpstream(srv), domain.FormatOpenAI, app.ModelConfig{Upstream: "gpt-6-luna"})
		bound, err := a.client.WithTools([]*llm.ToolInfo{tool})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := bound.Generate(t.Context(), hi()); err != nil {
			t.Fatal(err)
		}
		var body struct {
			Tools []struct {
				Function struct {
					Parameters json.RawMessage `json:"parameters"`
				} `json:"function"`
			} `json:"tools"`
		}
		if err := json.Unmarshal(srv.Requests()[0].Body, &body); err != nil || len(body.Tools) != 1 {
			t.Fatalf("body=%s err=%v", srv.Requests()[0].Body, err)
		}
		raw := string(body.Tools[0].Function.Parameters)
		if !strings.Contains(raw, `"properties":`+wantProps) || !strings.Contains(raw, `"required":`+wantReq) {
			t.Fatalf("parameters=%s", raw)
		}
		checkOrder(t, body.Tools[0].Function.Parameters)
	})

	t.Run("responses map", func(t *testing.T) {
		n := newNative(t, respReply(false, "ok"))
		bound, err := n.attempt(domain.FormatOpenAIResponses, app.ModelConfig{}).client.WithTools([]*llm.ToolInfo{tool})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := bound.Generate(t.Context(), hi()); err != nil {
			t.Fatal(err)
		}
		got := n.requests()[0].Body["tools"].([]any)[0].(map[string]any)["parameters"]
		if !reflect.DeepEqual(got, decoded(t, orderedSchema)) {
			t.Fatalf("parameters=%v, want %v", got, decoded(t, orderedSchema))
		}
	})

	t.Run("gemini whole", func(t *testing.T) {
		n := newNative(t, geminiJSON(geminiOK))
		bound, err := n.attempt(domain.FormatGoogle, geminiCfg("gemini-3.8-flash", "", false)).client.WithTools([]*llm.ToolInfo{tool})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := bound.Generate(t.Context(), hi()); err != nil {
			t.Fatal(err)
		}
		got := n.requests()[0].Body["tools"].([]any)[0].(map[string]any)["functionDeclarations"].([]any)[0].(map[string]any)["parametersJsonSchema"]
		if !reflect.DeepEqual(got, decoded(t, orderedSchema)) {
			t.Fatalf("parametersJsonSchema=%v, want %v", got, decoded(t, orderedSchema))
		}
	})
}
