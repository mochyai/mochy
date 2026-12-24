package protocol_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/cloudwego/eino/schema"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

func protocolRequest(t *testing.T, f domain.Format, stream bool, msgs []*schema.Message) (string, []byte) {
	t.Helper()
	cfg := app.ModelConfig{Upstream: "chat-model"}
	if f == domain.FormatAnthropic || f == domain.FormatGoogle {
		cfg = nativeCfg(f)
	}
	up := newNative(t, wireReply{Status: 400, Type: "application/json", Body: `{"error":{"message":"fixture"}}`})
	a := up.attempt(f, cfg)
	client, err := a.client.WithTools([]*schema.ToolInfo{weatherTool})
	if err != nil {
		t.Fatal(err)
	}
	a.client = client
	if _, err = call(t, a, stream, msgs); err == nil {
		t.Fatal("fixture rejection succeeded")
	}
	reqs := up.requests()
	if len(reqs) != 1 {
		t.Fatalf("requests=%d", len(reqs))
	}
	return reqs[0].Path, reqs[0].Raw
}

// protocolPath is the request target of one call. The Gemini client carries
// the model in the URL, not the body, so the golden pins the path too.
func protocolPath(f domain.Format, stream bool) string {
	switch f {
	case domain.FormatAnthropic:
		return "/v1/messages"
	case domain.FormatGoogle:
		if stream {
			return "/v1beta/models/gemini-3.8-flash:streamGenerateContent?alt=sse"
		}
		return "/v1beta/models/gemini-3.8-flash:generateContent"
	case domain.FormatOpenAIResponses:
		return "/responses"
	default:
		return "/chat/completions"
	}
}

func TestGoldenProtocolRequests(t *testing.T) {
	t.Parallel()
	for _, f := range []domain.Format{domain.FormatAnthropic, domain.FormatGoogle, domain.FormatDeepSeek, domain.FormatOllama,
		domain.FormatOpenAIResponses} {
		for _, stream := range []bool{false, true} {
			name := fmt.Sprintf("%s_stream_%v.json", f, stream)
			t.Run(name, func(t *testing.T) {
				msgs := append(history(), toolTurn()...)
				path, first := protocolRequest(t, f, stream, msgs)
				if againPath, again := protocolRequest(t, f, stream, msgs); path != againPath || !bytes.Equal(first, again) {
					t.Fatalf("same history produced a different request: %q vs %q\n%s\n%s", path, againPath, first, again)
				}
				if want := protocolPath(f, stream); path != want {
					t.Fatalf("request path %q, want %q", path, want)
				}
				checkGolden(t, name, first)
			})
		}
	}
}

// Appending a turn preserves every earlier message. Cache breakpoints move
// to the new tail; they are transport metadata, outside the prompt content.
func TestRequestHistoryKeepsPrefix(t *testing.T) {
	t.Parallel()
	for _, f := range []domain.Format{domain.FormatOpenAI, domain.FormatAnthropic, domain.FormatGoogle, domain.FormatDeepSeek, domain.FormatOllama,
		domain.FormatOpenAIResponses} {
		t.Run(string(f), func(t *testing.T) {
			msgs := append(history(), toolTurn()...)
			_, body := protocolRequest(t, f, true, msgs)
			previous := requestMessages(t, body)
			for round := range 5 {
				msgs = append(msgs, schema.UserMessage(fmt.Sprintf("next %d", round)))
				_, body = protocolRequest(t, f, true, msgs)
				next := requestMessages(t, body)
				if len(next) != len(previous)+1 {
					t.Fatalf("messages=%d, want %d", len(next), len(previous)+1)
				}
				for i := range previous {
					if !bytes.Equal(previous[i], next[i]) {
						t.Fatalf("round %d rewrote message %d:\n%s\n%s", round, i, previous[i], next[i])
					}
				}
				previous = next
			}
		})
	}
}

func requestMessages(t *testing.T, raw []byte) [][]byte {
	t.Helper()
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	data := body["messages"]
	if data == nil {
		data = body["contents"]
	}
	if data == nil {
		data = body["input"]
	}
	var messages []any
	if err := json.Unmarshal(data, &messages); err != nil {
		t.Fatal(err)
	}
	clearCacheBreakpoints(messages)
	out := make([][]byte, len(messages))
	for i, m := range messages {
		var err error
		out[i], err = json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func clearCacheBreakpoints(value any) {
	switch v := value.(type) {
	case map[string]any:
		delete(v, "cache_control")
		for _, child := range v {
			clearCacheBreakpoints(child)
		}
	case []any:
		for _, child := range v {
			clearCacheBreakpoints(child)
		}
	}
}
