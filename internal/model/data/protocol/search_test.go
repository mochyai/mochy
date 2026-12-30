package protocol_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"testing"

	"github.com/mochyai/mochy/internal/llm"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	"github.com/mochyai/mochy/internal/model/domain"
)

// searchFormats are the formats with a built-in search.
var searchFormats = []domain.Format{domain.FormatAnthropic, domain.FormatGoogle, domain.FormatOpenRouter, domain.FormatOpenAIResponses}

// searchCfg is a search request of format f at ThinkingOff (what
// Router.Search sends), so each family picks its lowest legal level.
func searchCfg(f domain.Format, s app.SearchRequest) app.ModelConfig {
	cfg := app.ModelConfig{Upstream: "openai/gpt-6-luna", Thinking: kernel.ThinkingOff, Family: luna}
	switch f {
	case domain.FormatAnthropic:
		cfg = claudeCfg("claude-opus-5-5", kernel.ThinkingOff, false)
	case domain.FormatGoogle:
		cfg = geminiCfg("gemini-3.8-flash", kernel.ThinkingOff, false)
	case domain.FormatOpenAIResponses:
		cfg.Upstream = "gpt-6-luna"
	}
	cfg.Search = &s
	return cfg
}

func searchMessages() []*llm.Message {
	return []*llm.Message{llm.SystemMessage("Search the web for the user's query with your web search tool and answer in one brief sentence."),
		llm.UserMessage("eino releases")}
}

// searchRequest is the request one search call of f sends, streamed or not.
func searchRequest(t *testing.T, f domain.Format, s app.SearchRequest, stream bool) wireReq {
	t.Helper()
	up := newNative(t, wireReply{Status: 400, Type: "application/json", Body: `{"error":{"message":"fixture"}}`})
	if _, err := call(t, up.attempt(f, searchCfg(f, s)), stream, searchMessages()); err == nil {
		t.Fatal("fixture rejection succeeded")
	}
	reqs := up.requests()
	if len(reqs) != 1 {
		t.Fatalf("requests=%d", len(reqs))
	}
	return reqs[0]
}

var bothDomains = app.SearchRequest{AllowedDomains: []string{"cloudwego.io"}, BlockedDomains: []string{"spam.example"}}

// canonicalJSON encodes a decoded JSON body with sorted keys, so fields
// set from a map (Anthropic AdditionalRequestFields) compare cleanly.
func canonicalJSON(t *testing.T, body map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Each format with a built-in search attaches it to a search request: the
// request body is pinned, the same streamed or not.
func TestGoldenSearchRequests(t *testing.T) {
	t.Parallel()
	paths := map[domain.Format]string{domain.FormatAnthropic: "/v1/messages",
		domain.FormatGoogle:     "/v1beta/models/gemini-3.8-flash:generateContent",
		domain.FormatOpenRouter: "/chat/completions", domain.FormatOpenAIResponses: "/responses"}
	for _, f := range searchFormats {
		t.Run(string(f), func(t *testing.T) {
			req := searchRequest(t, f, bothDomains, false)
			if req.Path != paths[f] {
				t.Fatalf("path %q, want %q", req.Path, paths[f])
			}
			got := canonicalJSON(t, req.Body)
			if again := searchRequest(t, f, bothDomains, true); again.Path != req.Path || string(canonicalJSON(t, again.Body)) != string(got) {
				t.Fatalf("streamed search sent another request:\n%s %s\n%s %s", req.Path, got, again.Path, canonicalJSON(t, again.Body))
			}
			checkGolden(t, fmt.Sprintf("%s_search.json", f), got)
		})
	}
}

// An Anthropic search attaches the web_search server tool, allowed one
// search, with the allowed domains (the tool takes allowed or blocked, not
// both), without forcing tool_choice, and keeps the model family's lowest
// legal thinking level (adaptive low on Opus/Sonnet, disabled on Haiku).
func TestClaudeSearchRequest(t *testing.T) {
	t.Parallel()
	body := searchRequest(t, domain.FormatAnthropic, bothDomains, false).Body
	check(t, body, []field{{[]string{"tool_choice"}, nil},
		{[]string{"thinking"}, map[string]any{"type": "adaptive", "display": "summarized"}},
		{[]string{"output_config", "effort"}, "low"}})
	tools, _ := body["tools"].([]any)
	if want := []any{map[string]any{"type": "web_search_20250305", "name": "web_search", "max_uses": float64(1),
		"allowed_domains": []any{"cloudwego.io"}}}; !reflect.DeepEqual(tools, want) {
		t.Fatalf("tools %v, want %v", tools, want)
	}
	body = searchRequest(t, domain.FormatAnthropic, app.SearchRequest{BlockedDomains: []string{"spam.example"}}, false).Body
	tools, _ = body["tools"].([]any)
	if tool, _ := tools[0].(map[string]any); !reflect.DeepEqual(tool["blocked_domains"], []any{"spam.example"}) || tool["allowed_domains"] != nil {
		t.Fatalf("blocked-only tool %v", tool)
	}
	haiku := claudeCfg("claude-haiku-5-5", kernel.ThinkingOff, false)
	haiku.Search = &bothDomains
	up := newNative(t, wireReply{Status: 400, Type: "application/json", Body: `{"error":{"message":"fixture"}}`})
	_, _ = call(t, up.attempt(domain.FormatAnthropic, haiku), false, searchMessages())
	check(t, up.requests()[0].Body, []field{{[]string{"tool_choice"}, nil},
		{[]string{"thinking"}, map[string]any{"type": "disabled"}}, {[]string{"output_config"}, nil}})
}

// Google gets the google_search tool, OpenRouter the web plugin.
func TestSearchRequestTools(t *testing.T) {
	t.Parallel()
	g := searchRequest(t, domain.FormatGoogle, bothDomains, false).Body
	if tools := g["tools"]; !reflect.DeepEqual(tools, []any{map[string]any{"googleSearch": map[string]any{}}}) {
		t.Fatalf("google tools %v", tools)
	}
	o := searchRequest(t, domain.FormatOpenRouter, bothDomains, false).Body
	if plugins := o["plugins"]; !reflect.DeepEqual(plugins, []any{map[string]any{"id": "web"}}) {
		t.Fatalf("openrouter plugins %v", plugins)
	}
}

// A search client is built exactly for the formats with a built-in search
// (domain.FormatTraits.Search); any other refuses a search request.
func TestSearchClientOnlyForSearchFormats(t *testing.T) {
	t.Parallel()
	for _, f := range domain.SupportedFormats() {
		cfg := app.ModelConfig{Upstream: "m", BaseURL: "http://upstream.invalid", Search: &app.SearchRequest{}}
		_, err := protocol.Models{}.New(context.Background(), f, cfg, nil)
		if got, want := err == nil, domain.TraitsOf(f).Search; got != want {
			t.Errorf("%s: built=%t (%v), search=%t", f, got, err, want)
		}
	}
	pureImg := app.ModelConfig{
		Upstream: "m",
		BaseURL:  "http://upstream.invalid",
		Search:   &app.SearchRequest{},
		Caps:     domain.Capabilities{Modalities: domain.Modalities{In: []domain.Modality{domain.ModalityText}, Out: []domain.Modality{domain.ModalityImage}}},
	}
	if _, err := (protocol.Models{}).New(context.Background(), domain.FormatOpenRouter, pureImg, nil); err == nil {
		t.Fatal("pure image model was allowed to build a search client")
	}
}

// searchReply runs one search of f against reply and returns what the
// reply reports it found.
func searchReply(t *testing.T, f domain.Format, stream bool, reply wireReply) (*llm.Message, app.SearchFound) {
	t.Helper()
	n := newNative(t, reply)
	msg, err := call(t, n.attempt(f, searchCfg(f, app.SearchRequest{})), stream, searchMessages())
	if err != nil {
		t.Fatal(err)
	}
	found, ok := msg.Extra[app.SearchFoundExtra].(app.SearchFound)
	if !ok {
		t.Fatalf("reply carries no search result: %v", msg.Extra)
	}
	return msg, found
}

// sameFound: no hits equals no hits, nil or empty.
func sameFound(a, b app.SearchFound) bool {
	return a.Queries == b.Queries && a.Failure == b.Failure && a.FailureClass == b.FailureClass &&
		(len(a.Hits) == 0 && len(b.Hits) == 0 || reflect.DeepEqual(a.Hits, b.Hits))
}

func claudeSearchReply(blocks ...string) wireReply {
	events := []string{claudeStart}
	for i, b := range blocks {
		events = append(events, fmt.Sprintf(`{"type":"content_block_start","index":%d,"content_block":%s}`, i, b))
		if b == claudeServerToolUse {
			events = append(events, fmt.Sprintf(`{"type":"content_block_delta","index":%d,`+
				`"delta":{"type":"input_json_delta","partial_json":"{\"query\":\"eino releases\"}"}}`, i))
		}
		events = append(events, fmt.Sprintf(`{"type":"content_block_stop","index":%d}`, i))
	}
	n := len(blocks)
	events = append(events, fmt.Sprintf(`{"type":"content_block_start","index":%d,"content_block":{"type":"text","text":""}}`, n),
		fmt.Sprintf(`{"type":"content_block_delta","index":%d,"delta":{"type":"text_delta","text":"OK"}}`, n),
		fmt.Sprintf(`{"type":"content_block_stop","index":%d}`, n),
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`, `{"type":"message_stop"}`)
	return claudeEvents(events...)
}

const (
	claudeServerToolUse = `{"type":"server_tool_use","id":"srv_1","name":"web_search","input":{}}`
	claudeResults       = `{"type":"web_search_tool_result","tool_use_id":"srv_1","content":[` +
		`{"type":"web_search_result","title":"Eino","url":"https://www.cloudwego.io/docs/eino/","encrypted_content":"enc","page_age":null},` +
		`{"type":"web_search_result","title":"Eino releases","url":"https://github.com/cloudwego/eino/releases","encrypted_content":"enc"}]}`
	claudeRepeat = `{"type":"web_search_tool_result","tool_use_id":"srv_1","content":[` +
		`{"type":"web_search_result","title":"Eino","url":"https://www.cloudwego.io/docs/eino/","encrypted_content":"enc"}]}`
	claudeEmptyResults = `{"type":"web_search_tool_result","tool_use_id":"srv_1","content":[]}`
	claudeSearchError  = `{"type":"web_search_tool_result","tool_use_id":"srv_1",` +
		`"content":{"type":"web_search_tool_result_error","error_code":"max_uses_exceeded"}}`
	claudeRateLimited = `{"type":"web_search_tool_result","tool_use_id":"srv_1",` +
		`"content":{"type":"web_search_tool_result_error","error_code":"too_many_requests"}}`
	claudeUnavailable = `{"type":"web_search_tool_result","tool_use_id":"srv_1",` +
		`"content":{"type":"web_search_tool_result_error","error_code":"unavailable"}}`
)

var einoHits = []domain.SearchHit{{Title: "Eino", URL: "https://www.cloudwego.io/docs/eino/"},
	{Title: "Eino releases", URL: "https://github.com/cloudwego/eino/releases"}}

// An Anthropic search reply's hits come from its result blocks, though its
// text is only OK, a page found twice once; a failure only when every
// search failed (classifying transient errors for failover); an empty
// result block is a zero-hit search while no result block at all reports
// that no search ran. The search's server tool use is no tool call.
func TestClaudeSearchFound(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		blocks []string
		want   app.SearchFound
	}{
		{"results", []string{claudeServerToolUse, claudeResults, claudeServerToolUse, claudeRepeat}, app.SearchFound{Hits: einoHits, Queries: 2}},
		{"empty results", []string{claudeServerToolUse, claudeEmptyResults}, app.SearchFound{Queries: 1}},
		{"error", []string{claudeServerToolUse, claudeSearchError}, app.SearchFound{Failure: "max_uses_exceeded"}},
		{"rate limited", []string{claudeServerToolUse, claudeRateLimited},
			app.SearchFound{Failure: "too_many_requests", FailureClass: domain.FailRateLimited}},
		{"unavailable", []string{claudeServerToolUse, claudeUnavailable},
			app.SearchFound{Failure: "unavailable", FailureClass: domain.FailUnavailable}},
		{"results and error", []string{claudeServerToolUse, claudeResults, claudeServerToolUse, claudeSearchError},
			app.SearchFound{Hits: einoHits, Queries: 1}},
		{"no search", nil, app.SearchFound{Failure: "model did not run web search"}},
	} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", c.name, stream), func(t *testing.T) {
				msg, found := searchReply(t, domain.FormatAnthropic, stream, claudeSearchReply(c.blocks...))
				if msg.Content != "OK" || len(msg.ToolCalls) != 0 {
					t.Fatalf("reply %q calls %v", msg.Content, msg.ToolCalls)
				}
				if !sameFound(found, c.want) {
					t.Fatalf("found %+v, want %+v", found, c.want)
				}
			})
		}
	}
}

// A Google search reply's hits are its grounding chunks' web pages, the
// redirect link as URL and the page's domain as Site, else a title that is
// a bare host name, though the text is only OK; without grounding it found
// nothing. The pages are kept under the row's own key, which the reply
// leaves without, so history drops nothing.
func TestGeminiSearchFound(t *testing.T) {
	t.Parallel()
	grounded := `{"candidates":[{"content":{"role":"model","parts":[{"text":"OK"}]},"finishReason":"STOP",` +
		`"groundingMetadata":{"webSearchQueries":["eino releases"],"groundingChunks":[` +
		`{"web":{"uri":"https://vertexaisearch.cloud.google.com/grounding-api-redirect/a","title":"cloudwego.io","domain":"cloudwego.io"}},` +
		`{"web":{"uri":"https://vertexaisearch.cloud.google.com/grounding-api-redirect/b","title":"github.com"}},` +
		`{"web":{"uri":"https://vertexaisearch.cloud.google.com/grounding-api-redirect/c","title":"Eino docs"}}]}}]}`
	msg, found := searchReply(t, domain.FormatGoogle, false, geminiJSON(grounded))
	if _, kept := msg.Extra["gemini-search"]; kept {
		t.Fatalf("the reply kept the row's search key: %v", msg.Extra)
	}
	reply := *msg
	reply.Extra = maps.Clone(msg.Extra)
	delete(reply.Extra, app.SearchFoundExtra)
	committed(t, &reply)
	want := []domain.SearchHit{
		{Title: "cloudwego.io", URL: "https://vertexaisearch.cloud.google.com/grounding-api-redirect/a", Site: "cloudwego.io"},
		{Title: "github.com", URL: "https://vertexaisearch.cloud.google.com/grounding-api-redirect/b", Site: "github.com"},
		{Title: "Eino docs", URL: "https://vertexaisearch.cloud.google.com/grounding-api-redirect/c"}}
	if !sameFound(found, app.SearchFound{Hits: want, Queries: 1}) {
		t.Fatalf("found %+v", found)
	}
	multiQuery := `{"candidates":[{"content":{"role":"model","parts":[{"text":"OK"}]},"finishReason":"STOP",` +
		`"groundingMetadata":{"webSearchQueries":["q1","q2"],"groundingChunks":[` +
		`{"web":{"uri":"https://vertexaisearch.cloud.google.com/grounding-api-redirect/a","title":"cloudwego.io","domain":"cloudwego.io"}}]}}` + `]}`
	if _, found = searchReply(t, domain.FormatGoogle, true, geminiJSON(multiQuery)); found.Queries != 2 || len(found.Hits) != 1 {
		t.Fatalf("multi-query reply found %+v, want queries=2 hits=1", found)
	}
	chunksOnly := `{"candidates":[{"content":{"role":"model","parts":[{"text":"OK"}]},"finishReason":"STOP",` +
		`"groundingMetadata":{"groundingChunks":[` +
		`{"web":{"uri":"https://vertexaisearch.cloud.google.com/grounding-api-redirect/a","title":"cloudwego.io","domain":"cloudwego.io"}}]}}` + `]}`
	if _, found = searchReply(t, domain.FormatGoogle, false, geminiJSON(chunksOnly)); found.Queries != 1 {
		t.Fatalf("chunks-only reply found %+v, want fallback queries=1", found)
	}
	// Explicit empty webSearchQueries must not be rounded up to 1 billable query.
	explicitEmpty := `{"candidates":[{"content":{"role":"model","parts":[{"text":"OK"}]},"finishReason":"STOP",` +
		`"groundingMetadata":{"webSearchQueries":[],"groundingChunks":[` +
		`{"web":{"uri":"https://vertexaisearch.cloud.google.com/grounding-api-redirect/a","title":"cloudwego.io","domain":"cloudwego.io"}}]}}` + `]}`
	if _, found = searchReply(t, domain.FormatGoogle, false, geminiJSON(explicitEmpty)); found.Queries != 0 {
		t.Fatalf("explicit empty webSearchQueries found %+v, want queries=0", found)
	}
	// Broken part after grounding metadata must still preserve executed searches on UsageError.
	brokenAfterSearch := `{"candidates":[{"content":{"role":"model","parts":[null]},"finishReason":"STOP",` +
		`"groundingMetadata":{"webSearchQueries":["q1","q2"]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"totalTokenCount":12}}`
	nBroken := newNative(t, geminiJSON(brokenAfterSearch))
	_, err := call(t, nBroken.attempt(domain.FormatGoogle, searchCfg(domain.FormatGoogle, app.SearchRequest{})), false, searchMessages())
	var ue *app.UsageError
	if !errors.As(err, &ue) || ue.Searches != 2 {
		t.Fatalf("gemini broken part after search err = %v (ue=%+v), want UsageError with Searches=2", err, ue)
	}
	if _, found = searchReply(t, domain.FormatGoogle, true, geminiJSON(geminiOK)); !sameFound(found, app.SearchFound{}) {
		t.Fatalf("ungrounded reply found %+v", found)
	}
}

func TestResponsesFailedSearchPreservesUsageErrorSearches(t *testing.T) {
	t.Parallel()
	failedBody := `{"id":"resp_1","object":"response","status":"failed","error":{"code":"server_error","message":"boom"},` +
		`"output":[{"id":"ws_1","type":"web_search_call","status":"completed"}],` +
		`"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}`
	n := newNative(t, wireReply{Type: "application/json", Body: failedBody})
	_, err := call(t, n.attempt(domain.FormatOpenAIResponses, searchCfg(domain.FormatOpenAIResponses, app.SearchRequest{})), false, searchMessages())
	var ue *app.UsageError
	if !errors.As(err, &ue) || ue.Searches != 1 {
		t.Fatalf("responses failed reply after search err = %v (ue=%+v), want UsageError with Searches=1", err, ue)
	}
}

func openRouterReply(message string) wireReply {
	return wireReply{Type: "application/json", Body: `{"id":"gen-1","object":"chat.completion","model":"openai/gpt-6-luna",` +
		`"choices":[{"index":0,"message":` + message + `,"finish_reason":"stop"}],` +
		`"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`}
}

const openRouterCited = `{"role":"assistant","content":"OK","annotations":[` +
	`{"type":"url_citation","url_citation":{"url":"https://www.cloudwego.io/docs/eino/","title":"Eino","content":"Eino is a framework","start_index":0,"end_index":2}},` +
	`{"type":"url_citation","url_citation":{"url":"https://www.cloudwego.io/docs/eino/","title":"Eino","start_index":0,"end_index":2}},` +
	`{"type":"url_citation","url_citation":{"url":"https://github.com/cloudwego/eino/releases","title":"Eino releases","start_index":0,"end_index":2}}]}`

// An OpenRouter search reply's hits are the pages its url_citation
// annotations cite, the cited text as snippet, a page cited twice once,
// though the text is only OK; without annotations it found nothing.
func TestOpenRouterSearchFound(t *testing.T) {
	t.Parallel()
	want := []domain.SearchHit{{Title: "Eino", URL: "https://www.cloudwego.io/docs/eino/", Snippet: "Eino is a framework"},
		{Title: "Eino releases", URL: "https://github.com/cloudwego/eino/releases"}}
	for _, stream := range []bool{false, true} {
		if _, found := searchReply(t, domain.FormatOpenRouter, stream, openRouterReply(openRouterCited)); !sameFound(found, app.SearchFound{Hits: want, Queries: 1}) {
			t.Fatalf("stream=%t found %+v", stream, found)
		}
	}
	if _, found := searchReply(t, domain.FormatOpenRouter, false, openRouterReply(`{"role":"assistant","content":"OK"}`)); !sameFound(found, app.SearchFound{Queries: 1}) {
		t.Fatalf("uncited reply found %+v", found)
	}
}

// A reply to a request that is no search carries neither a search result
// nor the citations, which history does not keep.
func TestChatReplyCarriesNoSearch(t *testing.T) {
	t.Parallel()
	n := newNative(t, openRouterReply(openRouterCited))
	msg, err := call(t, n.attempt(domain.FormatOpenRouter, app.ModelConfig{Upstream: "openai/gpt-6-luna"}), false, hi())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := msg.Extra[app.SearchFoundExtra]; ok || msg.Extra["openrouter-search"] != nil {
		t.Fatalf("chat reply extras %v", msg.Extra)
	}
	if body := n.requests()[0].Body; body["plugins"] != nil {
		t.Fatalf("chat request has plugins: %v", body["plugins"])
	}
}

// Annotations of another shape find nothing, and the reply stays.
func TestOpenRouterMalformedAnnotations(t *testing.T) {
	t.Parallel()
	for _, ann := range []string{`{"type":"url_citation"}`, `"cited"`, `[{"type":"url_citation","url_citation":"x"}]`} {
		msg, found := searchReply(t, domain.FormatOpenRouter, false, openRouterReply(`{"role":"assistant","content":"OK","annotations":`+ann+`}`))
		if msg.Content != "OK" || !sameFound(found, app.SearchFound{Queries: 1}) {
			t.Errorf("annotations %s: content %q found %+v", ann, msg.Content, found)
		}
	}
}
