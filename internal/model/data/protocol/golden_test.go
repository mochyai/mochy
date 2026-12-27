package protocol_test

import (
	"bytes"
	"context"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/mochyai/mochy/internal/llm"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// Upgrading eino or an SDK must pass these unchanged: they are the
// requests the upstreams take.
var update = flag.Bool("update", false, "rewrite testdata golden files")

// checkGolden compares got byte for byte with testdata/name.
func checkGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create)", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("request body differs from %s\n got: %s\nwant: %s", path, got, want)
	}
}

func history() []*llm.Message {
	return []*llm.Message{
		llm.SystemMessage("You are terse."),
		llm.UserMessage("What is 2+2?"),
		{Role: llm.Assistant, Content: "4", ReasoningContent: "add"},
		llm.UserMessage("Weather in Paris?"),
	}
}

var weatherTool = &llm.ToolInfo{
	Name: "get_weather",
	Desc: "Current weather for a city.",
	ParamsOneOf: llm.NewParamsOneOfByParams(map[string]*llm.ParameterInfo{
		"city": {Type: llm.String, Desc: "City name", Required: true},
	}),
}

// requestBody runs one call against a fresh server and returns the body
// fakeoai received.
func requestBody(t *testing.T, cfg app.ModelConfig, stream bool, tools []*llm.ToolInfo, msgs []*llm.Message) []byte {
	t.Helper()
	srv := fakeoai.New(t, fakeoai.Text("ok"))
	a := newAttempt(t, srv, newUpstream(srv), cfg)
	ctx := context.Background()
	client := a.client
	if tools != nil {
		var err error
		if client, err = client.WithTools(tools); err != nil {
			t.Fatal(err)
		}
	}
	if stream {
		sr, err := client.Stream(ctx, msgs)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := concat(sr); err != nil {
			t.Fatal(err)
		}
	} else if _, err := client.Generate(ctx, msgs); err != nil {
		t.Fatal(err)
	}
	reqs := srv.Requests()
	if len(reqs) != 1 {
		t.Fatalf("server saw %d requests", len(reqs))
	}
	return reqs[0].Body
}

// luna is a family whose levels go as reasoning_effort unchanged.
var luna, _ = domain.EmbeddedModelBundle().FamilyOf("gpt-6-luna")

func TestGoldenRequests(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		cfg    app.ModelConfig
		stream bool
		tools  bool
	}{
		{"generate.json", app.ModelConfig{}, false, false},
		{"stream.json", app.ModelConfig{}, true, false},
		{"stream_tools_high.json", app.ModelConfig{Thinking: "high", Family: luna}, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msgs := history()
			var tools []*llm.ToolInfo
			if tt.tools {
				msgs, tools = append(msgs, toolTurn()...), []*llm.ToolInfo{weatherTool}
			}
			first := requestBody(t, tt.cfg, tt.stream, tools, msgs)
			if again := requestBody(t, tt.cfg, tt.stream, tools, msgs); !bytes.Equal(first, again) {
				t.Fatalf("same input, different bytes:\n%s\n%s", first, again)
			}
			checkGolden(t, tt.name, first)
		})
	}
}

// toolTurn is an assistant tool call and its result.
func toolTurn() []*llm.Message {
	return []*llm.Message{
		{Role: llm.Assistant, ToolCalls: []llm.ToolCall{{ID: "call_1", Type: "function",
			Function: llm.FunctionCall{Name: "get_weather", Arguments: `{"city":"Paris"}`}}}},
		llm.ToolMessage(`{"temp_c":18}`, "call_1"),
	}
}
