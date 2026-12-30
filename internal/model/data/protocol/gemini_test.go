package protocol_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/llm"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	msgwire "github.com/mochyai/mochy/internal/msg/wire"
)

// geminiJSON is a generateContent reply.
func geminiJSON(body string) wireReply {
	return wireReply{Type: "application/json; charset=UTF-8", Body: body}
}

// geminiSSE is a streamGenerateContent reply of the given chunks.
func geminiSSE(chunks ...string) wireReply {
	var b strings.Builder
	for _, c := range chunks {
		fmt.Fprintf(&b, "data: %s\n\n", c)
	}
	return wireReply{Type: "text/event-stream", Body: b.String()}
}

const geminiOK = `{"candidates":[{"content":{"role":"model","parts":[{"text":"thought","thought":true},{"text":"ok"}]},"finishReason":"STOP"}]}`

// geminiCfg is the client of catalog model id at level, sent as upstream.
func geminiCfg(id string, level kernel.ThinkingLevel, custom bool) app.ModelConfig {
	fam, _ := domain.EmbeddedModelBundle().FamilyOf(id)
	return app.ModelConfig{Upstream: id, Thinking: level, Family: fam, CustomThinking: custom}
}

// Old TestGeminiThinkingPerLevel and the google rows of
// TestUserLadderEncodingPerProtocol, TestFamilyLadderAcrossProtocols and
// TestAutoPerFamily (commits-1#7, commits-3#23): a level is Gemini's
// thinking level, thoughts shown; Gemini cannot stop thinking, so off is
// its lowest, low, and minimal (which Gemini 4 and 3.7+ Flash reject) is
// low too; above high is high; unset sends no thinking config. On a
// user's ladder off is a zero budget.
func TestGeminiThinkingPerLevel(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		id       string
		level    kernel.ThinkingLevel
		custom   bool
		want     any // thinkingLevel; nil is absent
		thoughts any
		budget   any
		config   bool // thinkingConfig present
	}{
		{"gemini-4-argon", kernel.ThinkingAuto, false, nil, nil, nil, false},
		{"gemini-4-argon", kernel.ThinkingAuto, true, nil, nil, nil, false},
		{"gemini-4-argon", "", false, nil, nil, nil, false},
		{"gemini-4-argon", kernel.ThinkingOff, false, "LOW", true, nil, true},
		{"gemini-3.8-flash", kernel.ThinkingOff, false, "LOW", true, nil, true},
		{"gemini-3.8-flash", kernel.ThinkingMinimal, false, "LOW", true, nil, true},
		{"gemini-4-argon", kernel.ThinkingLow, false, "LOW", true, nil, true},
		{"gemini-4-argon", kernel.ThinkingMedium, false, "MEDIUM", true, nil, true},
		{"gemini-4-argon", kernel.ThinkingHigh, false, "HIGH", true, nil, true},
		{"gemini-4-hydrogen", kernel.ThinkingXhigh, false, "XHIGH", true, nil, true},
		{"gemini-4-argon", kernel.ThinkingMax, false, "HIGH", true, nil, true},
		{"claude-opus-5-5", kernel.ThinkingMax, false, "MAX", true, nil, true},
		{"qwen3.8-max", kernel.ThinkingHigh, false, nil, true, nil, true},
		{"ernie-5", kernel.ThinkingMax, false, nil, nil, nil, false},
		{"gemma-5", "deep", true, "DEEP", true, nil, true},
		{"gemma-5", kernel.ThinkingOff, true, nil, nil, float64(0), true},
	} {
		t.Run(fmt.Sprintf("%s/%q/custom=%t", tt.id, tt.level, tt.custom), func(t *testing.T) {
			n := newNative(t, geminiJSON(geminiOK))
			if _, err := call(t, n.attempt(domain.FormatGoogle, geminiCfg(tt.id, tt.level, tt.custom)), false, hi()); err != nil {
				t.Fatal(err)
			}
			body := n.requests()[0].Body
			cfgPath := []string{"generationConfig", "thinkingConfig"}
			if got := at(body, cfgPath...) != nil; got != tt.config {
				t.Fatalf("thinkingConfig present %t: %s", got, n.requests()[0].Raw)
			}
			check(t, body, []field{{append(cfgPath, "thinkingLevel"), tt.want},
				{append(cfgPath, "includeThoughts"), tt.thoughts}, {append(cfgPath, "thinkingBudget"), tt.budget}})
		})
	}
}

// commits-2#3: no request declares response modalities, for a text model
// or an image model, generated or streamed.
func TestGeminiSendsNoResponseModalities(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"gemini-3.8-flash", "gemini-nano-banana-2.1"} {
		for _, stream := range []bool{false, true} {
			rep := geminiJSON(geminiOK) // an image model is generated even when streamed
			if stream && !strings.Contains(id, "banana") {
				rep = geminiSSE(geminiOK)
			}
			n := newNative(t, rep)
			if _, err := call(t, n.attempt(domain.FormatGoogle, geminiCfg(id, kernel.ThinkingHigh, false)), stream, hi()); err != nil {
				t.Fatal(err)
			}
			req := n.requests()[0]
			if strings.Contains(string(req.Raw), "esponseModalities") || at(req.Body, "generationConfig", "responseModalities") != nil {
				t.Fatalf("%s stream=%t: %s", id, stream, req.Raw)
			}
		}
	}
}

// Old TestGeminiReplyUsageAndToolCallIDs (code:model#43): thinking is
// billed as output, counted in it once; two parallel calls of one tool get
// distinct IDs.
func TestGeminiReplyUsageAndToolCallIDs(t *testing.T) {
	t.Parallel()
	n := newNative(t, geminiJSON(`{"candidates":[{"content":{"role":"model","parts":[
		{"functionCall":{"name":"Read","args":{"path":"a"}}},
		{"functionCall":{"name":"Read","args":{"path":"b"}}}]},"finishReason":"STOP"}],
		"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":5,"thoughtsTokenCount":20,"totalTokenCount":125}}`))
	resp, err := call(t, n.attempt(domain.FormatGoogle, geminiCfg("gemini-3.8-flash", "", false)), false,
		[]*llm.Message{llm.UserMessage("read a and b")})
	if err != nil {
		t.Fatal(err)
	}
	u := resp.ResponseMeta.Usage
	if u.PromptTokens != 100 || u.CompletionTokens != 25 || u.CompletionTokensDetails.ReasoningTokens != 20 || u.TotalTokens != 125 {
		t.Errorf("usage = %+v, want output 25 (5 text + 20 thinking)", u)
	}
	if len(resp.ToolCalls) != 2 || resp.ToolCalls[0].ID == "" || resp.ToolCalls[0].ID == resp.ToolCalls[1].ID {
		t.Errorf("tool calls = %+v, want two distinct IDs", resp.ToolCalls)
	}
}

func TestGeminiUsageCacheWriteParsing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		usage string
		want  int
	}{
		{"cacheWriteTokenCount", `{"promptTokenCount":100,"cachedContentTokenCount":20,"cacheWriteTokenCount":30,"candidatesTokenCount":5}`, 30},
		{"cacheCreationTokenCount fallback", `{"promptTokenCount":100,"cacheCreationTokenCount":45,"candidatesTokenCount":5}`, 45},
		{"cacheWriteTokenCount takes precedence", `{"promptTokenCount":100,"cacheWriteTokenCount":30,"cacheCreationTokenCount":45,"candidatesTokenCount":5}`, 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":` + tc.usage + `}`
			n := newNative(t, geminiJSON(body))
			resp, err := call(t, n.attempt(domain.FormatGoogle, geminiCfg("gemini-4-carbon", "", false)), false, hi())
			if err != nil {
				t.Fatal(err)
			}
			if got := resp.ResponseMeta.Usage.PromptTokenDetails.CacheWriteTokens; got != tc.want {
				t.Fatalf("CacheWriteTokens = %d, want %d", got, tc.want)
			}
		})
	}
}

// storedAgain is m through history and back, as the next round reads it.
func storedAgain(t *testing.T, m *llm.Message) *llm.Message {
	t.Helper()
	r := msgwire.NewRegistry()
	if err := protocol.RegisterExtras(r); err != nil {
		t.Fatal(err)
	}
	w, err := msg.ToWire(r, msg.Node{ID: "a1", Msg: m})
	if err != nil {
		t.Fatal(err)
	}
	if r.Dropped() != 0 {
		t.Fatalf("%d extras dropped from %v", r.Dropped(), m.Extra)
	}
	back, err := msg.FromWire(r, w)
	if err != nil {
		t.Fatal(err)
	}
	return back.Msg
}

// memory-1#56, commits-1#2: the native format sends each functionCall's
// thought signature back as it came, in the next round of the same turn
// and after history stored the round; the first of two parallel calls is
// the signed one.
func TestGeminiToolSignatureRoundTrips(t *testing.T) {
	t.Parallel()
	round1 := `{"candidates":[{"content":{"role":"model","parts":[` +
		`{"functionCall":{"name":"Read","args":{"path":"a"}},"thoughtSignature":"c2lnLWE="},` +
		`{"functionCall":{"name":"Read","args":{"path":"b"}}}]},"finishReason":"STOP"}]}`
	for _, stream := range []bool{false, true} {
		for _, stored := range []bool{false, true} {
			t.Run(fmt.Sprintf("stream=%t/stored=%t", stream, stored), func(t *testing.T) {
				first := geminiJSON(round1)
				if stream {
					first = geminiSSE(round1)
				}
				n := newNative(t, first, geminiJSON(geminiOK))
				cfg := geminiCfg("gemini-3.8-flash", "", false)
				cfg.Origin = "ch-1/gemini-3.8-flash"
				reply, err := call(t, n.attempt(domain.FormatGoogle, cfg), stream, hi())
				if err != nil {
					t.Fatal(err)
				}
				if len(reply.ToolCalls) != 2 {
					t.Fatalf("calls %+v", reply.ToolCalls)
				}
				if stored {
					reply = storedAgain(t, reply)
				}
				next := append(hi(), reply,
					&llm.Message{Role: llm.Tool, ToolCallID: reply.ToolCalls[0].ID, ToolName: "Read", Content: "A"},
					&llm.Message{Role: llm.Tool, ToolCallID: reply.ToolCalls[1].ID, ToolName: "Read", Content: "B"})
				if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, next); err != nil {
					t.Fatal(err)
				}
				contents, _ := n.requests()[1].Body["contents"].([]any)
				parts, _ := contents[1].(map[string]any)["parts"].([]any)
				if len(parts) != 2 {
					t.Fatalf("model turn parts %v", parts)
				}
				check(t, parts[0].(map[string]any), []field{{[]string{"functionCall", "name"}, "Read"},
					{[]string{"thoughtSignature"}, "c2lnLWE="}})
				check(t, parts[1].(map[string]any), []field{{[]string{"thoughtSignature"}, nil}})
			})
		}
	}
}

// commits-1#2: a text reply's signature, on its last part, is kept in
// history and sent back on the text.
func TestGeminiTextSignatureKept(t *testing.T) {
	t.Parallel()
	n := newNative(t, geminiSSE(
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]}}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"","thoughtSignature":"dHh0"}]},"finishReason":"STOP"}]}`),
		geminiJSON(geminiOK))
	cfg := geminiCfg("gemini-3.8-flash", "", false)
	cfg.Origin = "ch-1/gemini-3.8-flash"
	reply, err := call(t, n.attempt(domain.FormatGoogle, cfg), true, hi())
	if err != nil {
		t.Fatal(err)
	}
	// History keeps one body (the loop's oneBody): the text as Content.
	reply.AssistantGenMultiContent = nil
	back := storedAgain(t, reply)
	if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, append(hi(), back, llm.UserMessage("more"))); err != nil {
		t.Fatal(err)
	}
	contents, _ := n.requests()[1].Body["contents"].([]any)
	parts, _ := contents[1].(map[string]any)["parts"].([]any)
	check(t, parts[len(parts)-1].(map[string]any), []field{{[]string{"text"}, "hello"}, {[]string{"thoughtSignature"}, "dHh0"}})
}

// Old TestGeminiReplyOmitsThoughtImages: an image model is asked through
// generateContent even when streamed; the reply carries the final image
// only, its reasoning and caption, and, streamed, is the simulated stream:
// untimed and billed from its first frame, the caption and image in one
// frame, the finish reason on the last.
func TestGeminiImageModelSimulatedStream(t *testing.T) {
	t.Parallel()
	const reply = `{"candidates":[{"content":{"role":"model","parts":[
	{"text":"**Sketching**","thought":true},
	{"inlineData":{"mimeType":"image/png","data":"ZHJhZnQ="},"thought":true},
	{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgoAAAANSUhEUg=="},"thoughtSignature":"c2ln"},
	{"text":"Here is the painting."}]},"finishReason":"STOP"}],
	"usageMetadata":{"promptTokenCount":11,"candidatesTokenCount":1120,"thoughtsTokenCount":300,"totalTokenCount":1431}}`
	for _, stream := range []bool{false, true} {
		n := newNative(t, geminiJSON(reply))
		a := n.attempt(domain.FormatGoogle, geminiCfg("gemini-nano-banana-2.1", "", false))
		var frames []*llm.Message
		var got *llm.Message
		if stream {
			sr, err := a.client.Stream(t.Context(), hi())
			if err != nil {
				t.Fatal(err)
			}
			for {
				f, err := sr.Recv()
				if err != nil {
					break
				}
				frames = append(frames, f)
			}
			if got, err = llm.ConcatMessages(frames); err != nil {
				t.Fatal(err)
			}
		} else {
			var err error
			if got, err = a.client.Generate(t.Context(), hi()); err != nil {
				t.Fatal(err)
			}
		}
		if p := n.requests()[0].Path; !strings.HasSuffix(p, "/models/gemini-nano-banana-2.1:generateContent") {
			t.Fatalf("stream=%t: reached %s", stream, p)
		}
		images := 0
		for _, p := range got.AssistantGenMultiContent {
			if p.Type == llm.ChatMessagePartTypeImageURL {
				images++
			}
		}
		if images != 1 || strings.TrimSpace(got.ReasoningContent) != "**Sketching**" || got.Content != "Here is the painting." {
			t.Fatalf("stream=%t: images=%d reasoning=%q content=%q", stream, images, got.ReasoningContent, got.Content)
		}
		if got.ResponseMeta == nil || got.ResponseMeta.Usage == nil || got.ResponseMeta.Usage.CompletionTokens != 1420 {
			t.Fatalf("stream=%t: usage %+v", stream, got.ResponseMeta)
		}
		if !stream {
			continue
		}
		if frames[0].Extra[msg.UntimedStreamKey] != true || frames[0].ResponseMeta == nil ||
			frames[0].ResponseMeta.Usage.CompletionTokens != 1420 {
			t.Fatalf("first frame %+v", frames[0])
		}
		body := frames[len(frames)-1]
		if body.Content != "Here is the painting." || len(body.AssistantGenMultiContent) == 0 || body.ResponseMeta == nil {
			t.Fatalf("last frame %+v", body)
		}
	}
}

// Gemini 2.x image models take no function calling: their tools are not
// bound.
func TestGeminiImageModelSkipsTools(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		id    string
		tools bool
	}{{"gemini-2.5-flash-image", false}, {"gemini-3.8-flash", true}} {
		n := newNative(t, geminiJSON(geminiOK))
		a := n.attempt(domain.FormatGoogle, geminiCfg(tt.id, "", false))
		bound, err := a.client.WithTools([]*llm.ToolInfo{weatherTool})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := bound.Generate(t.Context(), hi()); err != nil {
			t.Fatal(err)
		}
		if got := n.requests()[0].Body["tools"] != nil; got != tt.tools {
			t.Fatalf("%s: tools sent %t: %s", tt.id, got, n.requests()[0].Raw)
		}
	}
}

// The google rows of old TestEndpointAddressPerProtocol, the key in
// Gemini's header only, without genai's client header, on both entries
// through egress. The User-Agent is not the row's: model's shared channel
// header sets it for every row.
func TestGeminiEndpointAddress(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		base, endpoint string
		stream         bool
		want           string
	}{
		{"/gemini", "", false, "/gemini/v1beta/models/gemini-3.8-flash:generateContent"},
		{"/gemini", "", true, "/gemini/v1beta/models/gemini-3.8-flash:streamGenerateContent?alt=sse"},
		{"/unused", "{srv}/g/{model}/{method}", false, "/g/gemini-3.8-flash/generateContent"},
		{"/unused", "{srv}/g/{model}/{method}", true, "/g/gemini-3.8-flash/streamGenerateContent?alt=sse"},
		{"/unused", "{srv}/g/{model}:{method}?tenant=a", true, "/g/gemini-3.8-flash:streamGenerateContent?alt=sse&tenant=a"},
	} {
		rep := geminiJSON(geminiOK)
		if tt.stream {
			rep = geminiSSE(geminiOK)
		}
		n := newNative(t, rep)
		cfg := geminiCfg("gemini-3.8-flash", "", false)
		cfg.BaseURL = n.srv.URL + tt.base
		cfg.Endpoint = strings.ReplaceAll(tt.endpoint, "{srv}", n.srv.URL)
		if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), tt.stream, hi()); err != nil {
			t.Fatal(err)
		}
		req := n.requests()[0]
		if req.Path != tt.want {
			t.Fatalf("reached %s, want %s", req.Path, tt.want)
		}
		if req.Header.Get("X-Goog-Api-Key") != realKey || req.Header.Get("Authorization") != "" ||
			req.Header.Get("X-Goog-Api-Client") != "" {
			t.Fatalf("headers %v", req.Header)
		}
	}
}

// A whole reply is its first JSON value: what follows it does not matter.
func TestGeminiReplyIsItsFirstJSONValue(t *testing.T) {
	t.Parallel()
	n := newNative(t, geminiJSON(geminiOK+"\n{not json"))
	got, err := call(t, n.attempt(domain.FormatGoogle, geminiCfg("gemini-3.8-flash", "", false)), false, hi())
	if err != nil || got.Content != "ok" {
		t.Fatalf("%v %+v", err, got)
	}
}
