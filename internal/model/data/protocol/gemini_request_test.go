package protocol_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/url"
	"strings"
	"testing"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	"github.com/mochyai/mochy/internal/model/domain"
)

// geminiRequest is the one request a Gemini call of cfg sends for msgs.
func geminiRequest(t *testing.T, cfg app.ModelConfig, msgs []*schema.Message, opts ...einomodel.Option) (wireReq, error) {
	t.Helper()
	n := newNative(t, geminiJSON(geminiOK))
	_, err := n.attempt(domain.FormatGoogle, cfg).client.Generate(t.Context(), msgs, opts...)
	reqs := n.requests()
	if len(reqs) == 0 {
		return wireReq{}, err
	}
	return reqs[0], err
}

// raw is the JSON of v, as compared with the wire.
func raw(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// toolTurnWith is a call of get_weather with arguments args and its result.
func toolTurnWith(args, result string) []*schema.Message {
	return []*schema.Message{schema.UserMessage("go"),
		{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{ID: "c1", Function: schema.FunctionCall{Name: "get_weather", Arguments: args}}}},
		{Role: schema.Tool, ToolCallID: "c1", ToolName: "get_weather", Content: result}}
}

// A reply goes back as it came: its reasoning as a thought first, then its
// output parts, or else its text, never both, then its calls.
func TestGeminiAssistantSentOnce(t *testing.T) {
	reply := &schema.Message{Role: schema.Assistant, Content: "x", ReasoningContent: "r",
		AssistantGenMultiContent: []schema.MessageOutputPart{{Type: schema.ChatMessagePartTypeReasoning,
			Reasoning: &schema.MessageOutputReasoning{Text: "rr"}}, {Type: schema.ChatMessagePartTypeText, Text: "x"}},
		ToolCalls: []schema.ToolCall{{ID: "c1", Function: schema.FunctionCall{Name: "get_weather", Arguments: `{"city":"P"}`}}}}
	req, err := geminiRequest(t, nativeCfg(domain.FormatGoogle), []*schema.Message{schema.UserMessage("go"), reply,
		{Role: schema.Tool, ToolCallID: "c1", ToolName: "get_weather", Content: `{"t":1}`}})
	if err != nil {
		t.Fatal(err)
	}
	if got := raw(t, at(req.Body, "contents").([]any)[1]); got != `{"parts":[{"text":"r","thought":true},{"text":"x"},`+
		`{"functionCall":{"args":{"city":"P"},"name":"get_weather"},"thoughtSignature":"c2tpcF90aG91Z2h0X3NpZ25hdHVyZV92YWxpZGF0b3I="}],"role":"model"}` {
		t.Fatalf("model content %s", got)
	}
}

// Every number in the request keeps its spelling and precision: a call's
// arguments and a tool's result, on the wire and through the call the
// tool is given and history, a tool's declared schema and the output
// schema.
func TestGeminiNumbersKeepTheirSpelling(t *testing.T) {
	args := `{"big":9007199254740993,"e":1e2,"f":1.0}`
	n := newNative(t, geminiSSE(`{"candidates":[{"content":{"role":"model","parts":[`+
		`{"functionCall":{"name":"get_weather","args":`+args+`}}]},"finishReason":"STOP"}]}`), geminiJSON(geminiOK))
	cfg := geminiCfg("gemini-3.8-flash", "", false)
	cfg.Origin = "ch-1/gemini-3.8-flash"
	reply, err := call(t, n.attempt(domain.FormatGoogle, cfg), true, hi())
	if err != nil || reply.ToolCalls[0].Function.Arguments != args {
		t.Fatalf("reply %+v, err %v", reply, err)
	}
	back := storedAgain(t, reply)
	if back.ToolCalls[0].Function.Arguments != args {
		t.Fatalf("history read back %q", back.ToolCalls[0].Function.Arguments)
	}
	next := append(hi(), back, &schema.Message{Role: schema.Tool, ToolCallID: back.ToolCalls[0].ID, ToolName: "get_weather",
		Content: `{"v":12345678901234567890,"w":0.10}`})
	if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, next); err != nil {
		t.Fatal(err)
	}
	body := string(n.requests()[1].Raw)
	if !strings.Contains(body, `"args":{"big":9007199254740993,"e":1e2,"f":1.0}`) ||
		!strings.Contains(body, `"response":{"v":12345678901234567890,"w":0.10}`) {
		t.Fatalf("second request %s", body)
	}
	js, err := schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{}).ToJSONSchema()
	if err != nil {
		t.Fatal(err)
	}
	js.Maximum, js.MultipleOf = json.Number("9007199254740993"), json.Number("1.0")
	tool := &schema.ToolInfo{Name: "count", Desc: "Count.", ParamsOneOf: schema.NewParamsOneOfByJSONSchema(js)}
	req, err := geminiRequest(t, nativeCfg(domain.FormatGoogle), hi(), einomodel.WithTools([]*schema.ToolInfo{tool}))
	if err != nil || !strings.Contains(string(req.Raw), `"maximum":9007199254740993,"multipleOf":1.0,`) {
		t.Fatalf("tool schema: %v %s", err, req.Raw)
	}
	cfg = geminiCfg("gemini-3.8-flash", "", false)
	cfg.Output = &app.OutputSchema{Name: "o", Schema: json.RawMessage(`{"type":"integer","maximum":9007199254740993,"multipleOf":1.0}`)}
	req, err = geminiRequest(t, cfg, hi())
	if err != nil || !strings.Contains(string(req.Raw), `"responseJsonSchema":{"maximum":9007199254740993,"multipleOf":1.0,"type":"integer"}`) {
		t.Fatalf("output schema: %v %s", err, req.Raw)
	}
}

// A call's arguments must be one JSON object (or null, or nothing, which
// send no args); a tool's text is its response when it is one object, none
// when null or empty, else {"output": text}. Media in a result keep the
// name the part gives them.
func TestGeminiArgumentsAndToolResults(t *testing.T) {
	for _, tt := range []struct{ args, want string }{{"", "null"}, {"null", "null"}, {"{}", "null"}, {` {"a":1} `, `{"a":1}`}} {
		req, err := geminiRequest(t, nativeCfg(domain.FormatGoogle), toolTurnWith(tt.args, "ok"))
		if err != nil || raw(t, at(req.Body, "contents").([]any)[1].(map[string]any)["parts"].([]any)[0].(map[string]any)["functionCall"].(map[string]any)["args"]) != tt.want {
			t.Fatalf("args %q: %v %s", tt.args, err, req.Raw)
		}
	}
	for _, args := range []string{`{"a":1} x`, `[1]`, `3`} {
		if _, err := geminiRequest(t, nativeCfg(domain.FormatGoogle), toolTurnWith(args, "ok")); err == nil {
			t.Fatalf("args %q passed", args)
		}
	}
	for _, tt := range []struct{ result, want string }{
		{"null", "null"}, {"{}", "null"}, {` {"a":1} `, `{"a":1}`}, {"[1,2]", `{"output":"[1,2]"}`},
		{`"s"`, `{"output":"\"s\""}`}, {"3", `{"output":"3"}`}, {"", `{"output":""}`},
		{`{"a":1} x`, `{"output":"{\"a\":1} x"}`}, {"sunny", `{"output":"sunny"}`},
	} {
		req, err := geminiRequest(t, nativeCfg(domain.FormatGoogle), toolTurnWith(`{}`, tt.result))
		resp := at(req.Body, "contents").([]any)[2].(map[string]any)["parts"].([]any)[0].(map[string]any)["functionResponse"].(map[string]any)["response"]
		if err != nil || raw(t, resp) != tt.want {
			t.Fatalf("result %q: %v %s", tt.result, err, req.Raw)
		}
	}
	b64, url := "aGVsbG8=", "https://x.test/a.pdf"
	result := &schema.Message{Role: schema.Tool, ToolCallID: "c1", ToolName: "Read", UserInputMultiContent: []schema.MessageInputPart{
		{Type: schema.ChatMessagePartTypeText, Text: `{"r":`}, {Type: schema.ChatMessagePartTypeText, Text: `1}`},
		{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{
			Base64Data: &b64, MIMEType: "image/png"}}, Extra: map[string]any{"gemini_display_name": "pic"}},
		{Type: schema.ChatMessagePartTypeFileURL, File: &schema.MessageInputFile{MessagePartCommon: schema.MessagePartCommon{
			URL: &url, MIMEType: "application/pdf"}}}}}
	msgs := toolTurnWith(`{}`, "")
	req, err := geminiRequest(t, nativeCfg(domain.FormatGoogle), append(msgs[:2], result))
	if err != nil {
		t.Fatal(err)
	}
	if got := raw(t, at(req.Body, "contents").([]any)[2]); got != `{"parts":[{"functionResponse":{"name":"Read","parts":[`+
		`{"inlineData":{"data":"aGVsbG8=","displayName":"pic","mimeType":"image/png"}},`+
		`{"fileData":{"fileUri":"https://x.test/a.pdf","mimeType":"application/pdf"}}],"response":{"r":1}}}],"role":"user"}` {
		t.Fatalf("multimodal result %s", got)
	}
}

// An empty user image part (nil Image, nil URL/data, or empty-string URL/data)
// fails before sending so incomplete image turns never reach upstream. Unknown
// part types and empty non-image media parts are still skipped for forward
// compatibility, and a request left with no contents fails before sending.
func TestGeminiRejectsEmptyImageAndSkipsUnknown(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	emptyStr := ""
	for _, tc := range []struct {
		name string
		part schema.MessageInputPart
	}{
		{"nil image", schema.MessageInputPart{Type: schema.ChatMessagePartTypeImageURL}},
		{"nil url and data", schema.MessageInputPart{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
			MessagePartCommon: schema.MessagePartCommon{MIMEType: "image/png"}}}},
		{"empty url", schema.MessageInputPart{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
			MessagePartCommon: schema.MessagePartCommon{URL: &emptyStr, MIMEType: "image/png"}}}},
		{"empty base64", schema.MessageInputPart{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
			MessagePartCommon: schema.MessagePartCommon{Base64Data: &emptyStr, MIMEType: "image/png"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			user := &schema.Message{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
				{Type: schema.ChatMessagePartTypeText, Text: "see"}, tc.part}}
			if _, err := geminiRequest(t, nativeCfg(domain.FormatGoogle), []*schema.Message{user}); err == nil {
				t.Fatalf("empty image (%s) was accepted instead of failing", tc.name)
			}
		})
	}

	emptyFile := schema.MessageInputPart{Type: schema.ChatMessagePartTypeFileURL, File: &schema.MessageInputFile{
		MessagePartCommon: schema.MessagePartCommon{MIMEType: "application/pdf"}}}
	user := &schema.Message{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
		{Type: schema.ChatMessagePartTypeText, Text: "see"}, emptyFile, {Type: "future"}}}
	req, err := geminiRequest(t, nativeCfg(domain.FormatGoogle), []*schema.Message{user})
	if err != nil || raw(t, at(req.Body, "contents")) != `[{"parts":[{"text":"see"}],"role":"user"}]` {
		t.Fatalf("%v %s", err, req.Raw)
	}
	if !strings.Contains(logs.String(), "neither data nor an address") || !strings.Contains(logs.String(), "type=future") {
		t.Fatalf("logs %s", logs.String())
	}
	only := &schema.Message{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{{Type: "future"}}}
	req, err = geminiRequest(t, nativeCfg(domain.FormatGoogle), []*schema.Message{only, schema.UserMessage("x")})
	if err != nil || raw(t, at(req.Body, "contents")) != `[{"parts":[{"text":"x"}],"role":"user"}]` {
		t.Fatalf("%v %s", err, req.Raw)
	}
	if _, err := geminiRequest(t, nativeCfg(domain.FormatGoogle), []*schema.Message{only}); err == nil ||
		!strings.Contains(err.Error(), "no contents") {
		t.Fatalf("a request of nothing: %v", err)
	}
}

// Media data is base64, a data URL's after its comma; a web address in
// its place fails.
func TestGeminiMediaData(t *testing.T) {
	image := func(data string) []*schema.Message {
		return []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{{Type: schema.ChatMessagePartTypeImageURL,
			Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{Base64Data: &data, MIMEType: "image/png"}}}}}}
	}
	req, err := geminiRequest(t, nativeCfg(domain.FormatGoogle), image("data:image/png;base64,aGVsbG8="))
	if err != nil || raw(t, at(req.Body, "contents")) != `[{"parts":[{"inlineData":{"data":"aGVsbG8=","mimeType":"image/png"}}],"role":"user"}]` {
		t.Fatalf("a data URL: %v %s", err, req.Raw)
	}
	if _, err := geminiRequest(t, nativeCfg(domain.FormatGoogle), image("https://x.test/a.png")); err == nil {
		t.Fatal("a web address went as data")
	}
}

// A call's options: temperature, top-p (zero too), max tokens, and stop
// sequences go in the generation config.
func TestGeminiCallOptions(t *testing.T) {
	req, err := geminiRequest(t, nativeCfg(domain.FormatGoogle), hi(), einomodel.WithTemperature(0.7),
		einomodel.WithTopP(0), einomodel.WithMaxTokens(100), einomodel.WithStop([]string{"x"}))
	if err != nil || raw(t, req.Body["generationConfig"]) != `{"maxOutputTokens":100,"stopSequences":["x"],"temperature":0.7,"topP":0}` {
		t.Fatalf("%v %s", err, req.Raw)
	}
}

// The tools: every function declaration in one tool, each with its whole
// schema, null for a tool without parameters; a search is a tool of its
// own.
func TestGeminiToolDeclarations(t *testing.T) {
	cfg := nativeCfg(domain.FormatGoogle)
	cfg.Search = &app.SearchRequest{}
	now := &schema.ToolInfo{Name: "now", Desc: "Now."}
	req, err := geminiRequest(t, cfg, hi(), einomodel.WithTools([]*schema.ToolInfo{now, weatherTool}))
	if err != nil {
		t.Fatal(err)
	}
	tools := at(req.Body, "tools").([]any)
	decls, _ := tools[0].(map[string]any)["functionDeclarations"].([]any)
	if len(tools) != 2 || len(decls) != 2 || raw(t, decls[0]) != `{"description":"Now.","name":"now","parametersJsonSchema":null}` ||
		decls[1].(map[string]any)["name"] != "get_weather" || raw(t, tools[1]) != `{"googleSearch":{}}` {
		t.Fatalf("tools %s", req.Raw)
	}
}

// A reply's output schema goes as the reply's JSON schema; one that is no
// object, or has more after it, fails when the client is built.
func TestGeminiOutputSchemaMustBeAnObject(t *testing.T) {
	for _, s := range []string{`null`, `[1]`, `"x"`, `3`, `{`, `{} {}`} {
		cfg := app.ModelConfig{Upstream: "gemini-3.8-flash", Output: &app.OutputSchema{Name: "o", Schema: json.RawMessage(s)}}
		if _, err := (protocol.Models{}).New(t.Context(), domain.FormatGoogle, cfg, &urlSeen{}); err == nil {
			t.Fatalf("output schema %s was built", s)
		}
	}
}

// A call's tool choice goes only with function declarations: forbidden is
// NONE, allowed AUTO or, with names, VALIDATED, forced ANY with its names.
// A name must be a request tool; an unknown choice fails.
func TestGeminiToolChoice(t *testing.T) {
	tools := einomodel.WithTools([]*schema.ToolInfo{weatherTool})
	for _, tt := range []struct {
		choice schema.ToolChoice
		names  []string
		want   string
	}{
		{schema.ToolChoiceForbidden, nil, `{"functionCallingConfig":{"mode":"NONE"}}`},
		{schema.ToolChoiceForbidden, []string{"nope"}, `{"functionCallingConfig":{"mode":"NONE"}}`},
		{schema.ToolChoiceAllowed, nil, `{"functionCallingConfig":{"mode":"AUTO"}}`},
		{schema.ToolChoiceAllowed, []string{"get_weather"}, `{"functionCallingConfig":{"allowedFunctionNames":["get_weather"],"mode":"VALIDATED"}}`},
		{schema.ToolChoiceForced, nil, `{"functionCallingConfig":{"mode":"ANY"}}`},
		{schema.ToolChoiceForced, []string{"get_weather"}, `{"functionCallingConfig":{"allowedFunctionNames":["get_weather"],"mode":"ANY"}}`},
	} {
		req, err := geminiRequest(t, nativeCfg(domain.FormatGoogle), hi(), tools, einomodel.WithToolChoice(tt.choice, tt.names...))
		if err != nil || raw(t, req.Body["toolConfig"]) != tt.want {
			t.Fatalf("%s %v: %v %s", tt.choice, tt.names, err, req.Raw)
		}
	}
	for _, tt := range []struct {
		choice schema.ToolChoice
		names  []string
	}{{schema.ToolChoiceAllowed, []string{"nope"}}, {schema.ToolChoiceForced, []string{"nope"}}, {"weird", nil}} {
		if _, err := geminiRequest(t, nativeCfg(domain.FormatGoogle), hi(), tools, einomodel.WithToolChoice(tt.choice, tt.names...)); err == nil {
			t.Fatalf("%s %v passed", tt.choice, tt.names)
		}
	}
	for _, c := range []schema.ToolChoice{schema.ToolChoiceForced, schema.ToolChoiceForbidden} {
		req, err := geminiRequest(t, nativeCfg(domain.FormatGoogle), hi(), einomodel.WithToolChoice(c))
		if err != nil || req.Body["toolConfig"] != nil {
			t.Fatalf("%s without tools: %v %s", c, err, req.Raw)
		}
	}
	bound, err := newNative(t, geminiJSON(geminiOK)).attempt(domain.FormatGoogle, nativeCfg(domain.FormatGoogle)).client.WithTools(nil)
	if err != nil || bound == nil {
		t.Fatalf("binding no tools: %v", err)
	}
	if _, err := newNative(t, geminiJSON(geminiOK)).attempt(domain.FormatGoogle, nativeCfg(domain.FormatGoogle)).client.WithTools(
		[]*schema.ToolInfo{nil}); err == nil {
		t.Fatal("a nil tool was bound")
	}
}

// A 2.x image model has no function calling: its requests carry no
// function declarations or tool config, however the tools came, its name
// read in lower case without its path or surrounding space; any other
// model keeps them. The request goes to the model's name as given.
func TestGeminiImageModelsOfTwoTakeNoFunctions(t *testing.T) {
	tools := einomodel.WithTools([]*schema.ToolInfo{weatherTool})
	for _, tt := range []struct {
		model string
		tools bool
	}{
		{"gemini-2.0-flash-preview-image-generation", false}, {"gemini-2.5-flash-image", false},
		{"Gemini-2.5-Flash-Image", false}, {"models/gemini-2.5-flash-image", false},
		{"google/gemini-2.5-flash-image", false}, {" gemini-2.5-flash-image ", false},
		{"gemini-3-pro-image-preview", true}, {"gemini-2.5-flash", true},
	} {
		n := newNative(t, geminiJSON(geminiOK))
		a := n.attempt(domain.FormatGoogle, app.ModelConfig{Upstream: tt.model})
		if _, err := a.client.Generate(t.Context(), hi(), tools, einomodel.WithToolChoice(schema.ToolChoiceAllowed)); err != nil {
			t.Fatal(err)
		}
		req := n.requests()[0]
		if got := req.Body["tools"] != nil; got != tt.tools || (req.Body["toolConfig"] != nil) != tt.tools {
			t.Fatalf("%s: tools sent %t: %s", tt.model, got, req.Raw)
		}
		if as := (&url.URL{Path: strings.TrimPrefix(tt.model, "models/")}).EscapedPath(); !strings.Contains(req.Path, as+":") {
			t.Fatalf("%s reached %s", tt.model, req.Path)
		}
	}
	search := geminiCfg("gemini-2.5-flash-image", "", false)
	search.Search = &app.SearchRequest{}
	req, err := geminiRequest(t, search, hi(), tools)
	if err != nil || raw(t, req.Body["tools"]) != `[{"googleSearch":{}}]` {
		t.Fatalf("a 2.x image model's search: %v %s", err, req.Raw)
	}
}

// The address: the model's resource name (models/ before a bare name)
// under the API version, after the base's own path; the base's query is
// the method's. A full endpoint template is the address as it is written,
// its own query over the method's.
// A model name that would leave its path segment, or no model, fails when
// the client is built.
func TestGeminiAddress(t *testing.T) {
	for _, tt := range []struct {
		model, base, endpoint string
		stream                bool
		want                  string
	}{
		{"models/gemini-3.8-flash", "", "", false, "/v1beta/models/gemini-3.8-flash:generateContent"},
		{"tunedModels/abc", "", "", false, "/v1beta/tunedModels/abc:generateContent"},
		{"google/gemini-3.8-flash", "", "", false, "/v1beta/models/google/gemini-3.8-flash:generateContent"},
		{"gemini-3.8-flash", "/g?key=1", "", false, "/g/v1beta/models/gemini-3.8-flash:generateContent"},
		{"gemini-3.8-flash", "/g?key=1", "", true, "/g/v1beta/models/gemini-3.8-flash:streamGenerateContent?alt=sse"},
		{"gemini-3.8-flash", "/g/", "", false, "/g/v1beta/models/gemini-3.8-flash:generateContent"},
		{"gemini-3.8-flash", "", "{srv}/e/{model}:{method}?alt=json&x=1", false, "/e/gemini-3.8-flash:generateContent?alt=json&x=1"},
		{"gemini-3.8-flash", "", "{srv}/e/{model}:{method}?alt=json&x=1", true, "/e/gemini-3.8-flash:streamGenerateContent?alt=json&x=1"},
		{"gemini-3.8-flash", "", "{srv}/e/{model}:{method}?x=1", true, "/e/gemini-3.8-flash:streamGenerateContent?alt=sse&x=1"},
	} {
		reply := geminiJSON(geminiOK)
		if tt.stream {
			reply = geminiSSE(geminiOK)
		}
		n := newNative(t, reply)
		cfg := app.ModelConfig{Upstream: tt.model, BaseURL: n.srv.URL + tt.base, Endpoint: strings.ReplaceAll(tt.endpoint, "{srv}", n.srv.URL)}
		if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), tt.stream, hi()); err != nil {
			t.Fatal(err)
		}
		if got := n.requests()[0].Path; got != tt.want {
			t.Fatalf("%s %s: reached %s, want %s", tt.model, tt.base, got, tt.want)
		}
	}
	for _, model := range []string{"", "a?b", "a&b", "a/../b"} {
		if _, err := (protocol.Models{}).New(t.Context(), domain.FormatGoogle, app.ModelConfig{Upstream: model}, &urlSeen{}); err == nil {
			t.Fatalf("model %q was built", model)
		}
	}
	if _, err := (protocol.Models{}).New(t.Context(), domain.FormatGoogle, app.ModelConfig{Upstream: "m", BaseURL: "http://a b/%zz"}, &urlSeen{}); err == nil {
		t.Fatal("a broken base was built")
	}
}

// Safe channel params are added as top-level fields, while protocol-managed
// fields (contents, systemInstruction, tools, toolConfig, generationConfig)
// are rejected at client construction.
func TestGeminiChannelParams(t *testing.T) {
	for _, k := range []string{"contents", "systemInstruction", "tools", "toolConfig", "generationConfig"} {
		cfg := nativeCfg(domain.FormatGoogle)
		cfg.Params = domain.DialectParams{k: "{}"}
		if _, err := (protocol.Models{}).New(t.Context(), domain.FormatGoogle, cfg, nil); err == nil {
			t.Fatalf("gemini managed param %q was not refused", k)
		}
	}
	cfg := nativeCfg(domain.FormatGoogle)
	cfg.Params = domain.DialectParams{"cachedContent": "cachedContents/1"}
	req, err := geminiRequest(t, cfg, hi())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(req.Raw), `{"cachedContent":"cachedContents/1","contents":[`) {
		t.Fatalf("body %s", req.Raw)
	}
}

// The body is encoded as the SDK encoded it: keys sorted, HTML escaped, a
// trailing newline.
func TestGeminiBodyEncoding(t *testing.T) {
	req, err := geminiRequest(t, nativeCfg(domain.FormatGoogle), []*schema.Message{schema.UserMessage("<a>&\u2028")})
	if err != nil || string(req.Raw) != `{"contents":[{"parts":[{"text":"\u003ca\u003e\u0026\u2028"}],"role":"user"}],"generationConfig":{}}`+"\n" {
		t.Fatalf("%v %q", err, req.Raw)
	}
}
