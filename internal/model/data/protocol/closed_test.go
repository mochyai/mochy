package protocol_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// closedSchema is a tool's parameters closed at every object level, as
// toolrt builds every tool's.
const closedSchema = `{"type":"object","additionalProperties":false,"required":["items"],"properties":{` +
	`"items":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["label"],` +
	`"properties":{"label":{"type":"string"}}}}}}`

func closedTool(t *testing.T) *schema.ToolInfo {
	t.Helper()
	js, err := schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{}).ToJSONSchema()
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(closedSchema), js); err != nil {
		t.Fatal(err)
	}
	return &schema.ToolInfo{Name: "pick", Desc: "Pick items.", ParamsOneOf: schema.NewParamsOneOfByJSONSchema(js)}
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
			bound, err := n.attempt(tt.f, tt.cfg).client.WithTools([]*schema.ToolInfo{closedTool(t)})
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
			bound, err := a.client.WithTools([]*schema.ToolInfo{closedTool(t)})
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
