package protocol_test

import (
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/llm"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// usageChunk is a stream event reporting prompt tokens p.
func usageChunk(p string) string {
	return `{"id":"x","object":"chat.completion.chunk","choices":[],"usage":{"prompt_tokens":` + p +
		`,"completion_tokens":2,"total_tokens":9}}`
}

// toolChunk is a stream event starting tool call number index, named id.
func toolChunk(index, id string) string {
	return `{"id":"x","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":` + index +
		`,"id":"` + id + `","type":"function","function":{"name":"get_weather","arguments":"{}"}}]}}]}`
}

// An upstream is not trusted to keep to the protocol. Whatever shape its
// stream takes, the call ends with a message or a classified failure, never
// a panic or a hang, and the message carries no negative count.
func TestHostileUpstreamStreams(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("a", 20<<20)
	tests := []struct {
		name  string
		reply fakeoai.Reply
		check func(t *testing.T, a *attempt, out string, tools int, tokens [3]int, err error)
	}{
		{"negative usage is not reported", fakeoai.Reply{Content: []string{"ok"}, Inject: usageChunk("-5"), InjectBefore: 1},
			func(t *testing.T, _ *attempt, out string, _ int, tokens [3]int, err error) {
				if err != nil || out != "ok" || tokens[0] < 0 || tokens[1] < 0 || tokens[2] < 0 {
					t.Fatalf("err=%v out=%q tokens=%v", err, out, tokens)
				}
			}},
		{"usage beyond the integer range ends the stream interrupted", fakeoai.Reply{Content: []string{"ok"},
			Inject: usageChunk("9223372036854775808"), InjectBefore: 1},
			func(t *testing.T, a *attempt, _ string, _ int, _ [3]int, err error) {
				o := a.obs
				if err == nil {
					t.Fatal("stream ended without an error")
				}
				if got := domain.ClassifyHTTP(o.Status, o.RetryAfter, []byte(err.Error()), !o.Sent); got != domain.FailInterrupted {
					t.Fatalf("class %s for %v", got, err)
				}
			}},
		{"a tool call index far beyond the rest is one call", fakeoai.Reply{Content: []string{"ok"},
			Inject: toolChunk("9999", "call_1"), InjectBefore: 1},
			func(t *testing.T, _ *attempt, out string, tools int, _ [3]int, err error) {
				if err != nil || out != "ok" || tools != 1 {
					t.Fatalf("err=%v out=%q tools=%d", err, out, tools)
				}
			}},
		{"a repeated tool call id is one call", fakeoai.Reply{Content: []string{"ok"}, Inject: toolChunk("0", "dup"), InjectBefore: 1,
			ToolCalls: []fakeoai.ToolCall{{ID: "dup", Name: "get_weather", Arguments: "{}"}}},
			func(t *testing.T, _ *attempt, out string, tools int, _ [3]int, err error) {
				if err != nil || out != "ok" || tools != 1 {
					t.Fatalf("err=%v out=%q tools=%d", err, out, tools)
				}
			}},
		{"invalid UTF-8 is replaced", fakeoai.Reply{Content: []string{"a\xffb"}},
			func(t *testing.T, _ *attempt, out string, _ int, _ [3]int, err error) {
				if err != nil || out != "a\ufffdb" {
					t.Fatalf("err=%v out=%q", err, out)
				}
			}},
		{"one 20 MiB event arrives whole", fakeoai.Reply{Content: []string{big}},
			func(t *testing.T, _ *attempt, out string, _ int, _ [3]int, err error) {
				if err != nil || out != big {
					t.Fatalf("err=%v, %d bytes of %d", err, len(out), len(big))
				}
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := fakeoai.New(t, tt.reply)
			a := newAttempt(t, srv, newUpstream(srv), app.ModelConfig{})
			msg, err := call(t, a, true, hi())
			out, tools, tokens := hostileResult(msg)
			tt.check(t, a, out, tools, tokens, err)
		})
	}
	// The Gemini row reads its stream itself, by the same rules.
	same := map[string]func(t *testing.T, a *attempt, out string, tools int, tokens [3]int, err error){}
	for _, tt := range tests {
		same[tt.name] = tt.check
	}
	ok := `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`
	usage := func(p string) string {
		return `{"usageMetadata":{"promptTokenCount":` + p + `,"candidatesTokenCount":2,"totalTokenCount":9}}`
	}
	for _, tt := range []struct {
		name   string
		events []string
		check  func(t *testing.T, a *attempt, out string, tools int, tokens [3]int, err error)
	}{
		{"negative usage is not reported", []string{usage("-5"), ok}, same["negative usage is not reported"]},
		{"usage beyond the integer range ends the stream interrupted", []string{usage("9223372036854775808"), ok}, same["usage beyond the integer range ends the stream interrupted"]},
		{"parallel calls of one tool stay apart", []string{`{"candidates":[{"content":{"parts":[` +
			`{"functionCall":{"name":"get_weather","args":{}}},{"functionCall":{"name":"get_weather","args":{}}}]}}]}`, ok},
			func(t *testing.T, _ *attempt, out string, tools int, _ [3]int, err error) {
				if err != nil || out != "ok" || tools != 2 {
					t.Fatalf("err=%v out=%q tools=%d", err, out, tools)
				}
			}},
		{"call args of another shape fail", []string{`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"f","args":[1]}}]}}]}`},
			func(t *testing.T, _ *attempt, _ string, _ int, _ [3]int, err error) {
				if err == nil {
					t.Fatal("the stream passed")
				}
			}},
		{"invalid UTF-8 is replaced", []string{`{"candidates":[{"content":{"parts":[{"text":"a` + "\xff" + `b"}]},"finishReason":"STOP"}]}`},
			same["invalid UTF-8 is replaced"]},
		{"one 20 MiB event arrives whole", []string{`{"candidates":[{"content":{"parts":[{"text":"` + big + `"}]},"finishReason":"STOP"}]}`},
			same["one 20 MiB event arrives whole"]},
	} {
		t.Run("gemini/"+tt.name, func(t *testing.T) {
			n := newNative(t, geminiSSE(tt.events...))
			a := n.attempt(domain.FormatGoogle, geminiCfg("gemini-3.8-flash", "", false))
			msg, err := call(t, a, true, hi())
			out, tools, tokens := hostileResult(msg)
			tt.check(t, a, out, tools, tokens, err)
		})
	}
}

func hostileResult(msg *llm.Message) (out string, tools int, tokens [3]int) {
	if msg != nil {
		out, tools = msg.Content, len(msg.ToolCalls)
		if msg.ResponseMeta != nil && msg.ResponseMeta.Usage != nil {
			u := msg.ResponseMeta.Usage
			tokens = [3]int{u.PromptTokens, u.CompletionTokens, u.TotalTokens}
		}
	}
	return out, tools, tokens
}
