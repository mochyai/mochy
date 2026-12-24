package protocol

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
)

type errAfterReader struct {
	data []byte
	pos  int
	err  error
}

func (r *errAfterReader) Read(p []byte) (int, error) {
	if r.pos < len(r.data) {
		n := copy(p, r.data[r.pos:])
		r.pos += n
		return n, nil
	}
	return 0, r.err
}

func (r *errAfterReader) Close() error { return nil }

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func sseResp(body io.ReadCloser) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       body,
	}
}

func collectRawStream(t *testing.T, sr *schema.StreamReader[*schema.Message]) (chunks []*schema.Message, split *app.StreamSplit, finish string, streamErr error) {
	t.Helper()
	defer sr.Close()
	for {
		c, err := sr.Recv()
		if err == io.EOF {
			return chunks, split, finish, nil
		}
		if err != nil {
			return chunks, split, finish, err
		}
		if c != nil {
			if c.ResponseMeta != nil && c.ResponseMeta.FinishReason != "" {
				finish = c.ResponseMeta.FinishReason
			}
			if sp, ok := c.Extra[app.StreamSplitKey].(*app.StreamSplit); ok && sp != nil {
				split = sp
			}
			chunks = append(chunks, c)
		}
	}
}

func TestChatStreamSalvageAndSafety(t *testing.T) {
	t.Parallel()
	t.Run("no-finish premature EOF with complete c0 and name-only c1 splits and errors", func(t *testing.T) {
		sse := strings.Join([]string{
			`data: {"id":"req1","choices":[{"index":0,"delta":{"role":"assistant","content":"checking","tool_calls":[{"index":0,"id":"c0","type":"function","function":{"name":"Read","arguments":"{\"path\":\"a\"}"}}]}}]}`,
			`data: {"id":"req1","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"c1","type":"function","function":{"name":"Write","arguments":""}}]}}]}`,
			`data: [DONE]`,
		}, "\n\n") + "\n\n"
		rt := rtFunc(func(*http.Request) (*http.Response, error) {
			return sseResp(io.NopCloser(strings.NewReader(sse))), nil
		})
		m, err := (Models{}).New(context.Background(), domain.FormatOpenAI, app.ModelConfig{
			BaseURL: "https://api.example/v1", Upstream: "gpt-test", Origin: "ch1/gpt-test",
		}, rt)
		if err != nil {
			t.Fatal(err)
		}
		sr, err := m.Stream(context.Background(), []*schema.Message{schema.UserMessage("hi")})
		if err != nil {
			t.Fatal(err)
		}
		_, sp, _, serr := collectRawStream(t, sr)
		if serr == nil {
			t.Fatal("want stream error on premature no-finish EOF with incomplete c1, got nil")
		}
		if sp == nil || sp.Keep == nil || len(sp.Keep.ToolCalls) != 1 || sp.Keep.ToolCalls[0].Function.Name != "Read" {
			t.Fatalf("unexpected Keep: %+v", sp)
		}
		if sp.Remnant == nil || len(sp.Remnant.ToolCalls) != 1 || sp.Remnant.ToolCalls[0].Function.Name != "Write" {
			t.Fatalf("unexpected Remnant: %+v", sp)
		}
		if sp.Keep.Extra[originKey] != "ch1/gpt-test" || sp.Keep.Extra[endpointKey] == "" {
			t.Fatalf("Keep missing origin/endpoint: %+v", sp.Keep.Extra)
		}
		if sp.Remnant.Extra[originKey] != "ch1/gpt-test" || sp.Remnant.Extra[endpointKey] != nil {
			t.Fatalf("Remnant extras = %+v, want origin only", sp.Remnant.Extra)
		}
	})

	t.Run("sparse index=5 Write without index=0..4 on premature EOF vetoes salvage", func(t *testing.T) {
		sse := strings.Join([]string{
			`data: {"id":"req2","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":5,"id":"c5","type":"function","function":{"name":"Write","arguments":"{}"}}]}}]}`,
			`data: [DONE]`,
		}, "\n\n") + "\n\n"
		rt := rtFunc(func(*http.Request) (*http.Response, error) {
			return sseResp(io.NopCloser(strings.NewReader(sse))), nil
		})
		m, err := (Models{}).New(context.Background(), domain.FormatOpenAI, app.ModelConfig{
			BaseURL: "https://api.example/v1", Upstream: "gpt-test", Origin: "ch1/gpt-test",
		}, rt)
		if err != nil {
			t.Fatal(err)
		}
		sr, err := m.Stream(context.Background(), []*schema.Message{schema.UserMessage("hi")})
		if err != nil {
			t.Fatal(err)
		}
		_, sp, _, serr := collectRawStream(t, sr)
		if serr == nil {
			t.Fatal("want stream error for sparse no-finish EOF")
		}
		if sp != nil {
			t.Fatalf("want nil split for sparse Write(5), got %+v", sp)
		}
	})

	t.Run("content_filter empty frame followed by read error delivers content_filter cleanly without error or split", func(t *testing.T) {
		sse := strings.Join([]string{
			`data: {"id":"req3","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"c0","type":"function","function":{"name":"Write","arguments":"{}"}}]}}]}`,
			`data: {"id":"req3","choices":[{"index":0,"delta":{},"finish_reason":"content_filter"}]}`,
		}, "\n\n") + "\n\n"
		rt := rtFunc(func(*http.Request) (*http.Response, error) {
			return sseResp(&errAfterReader{data: []byte(sse), err: errors.New("connection reset")}), nil
		})
		m, err := (Models{}).New(context.Background(), domain.FormatOpenAI, app.ModelConfig{
			BaseURL: "https://api.example/v1", Upstream: "gpt-test", Origin: "ch1/gpt-test",
		}, rt)
		if err != nil {
			t.Fatal(err)
		}
		sr, err := m.Stream(context.Background(), []*schema.Message{schema.UserMessage("hi")})
		if err != nil {
			t.Fatal(err)
		}
		_, sp, finish, serr := collectRawStream(t, sr)
		if serr != nil {
			t.Fatalf("want clean EOF after content_filter terminal lock, got err: %v", serr)
		}
		if finish != "content_filter" {
			t.Fatalf("finish = %q, want content_filter", finish)
		}
		if sp != nil {
			t.Fatalf("want nil split on content_filter, got %+v", sp)
		}
	})

	t.Run("content_filter empty frame followed by bad JSON delivers content_filter cleanly", func(t *testing.T) {
		sse := strings.Join([]string{
			`data: {"id":"req3b","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"c0","type":"function","function":{"name":"Write","arguments":"{}"}}]}}]}`,
			`data: {"id":"req3b","choices":[{"index":0,"delta":{},"finish_reason":"content_filter"}]}`,
			`data: {not-valid-json`,
		}, "\n\n") + "\n\n"
		rt := rtFunc(func(*http.Request) (*http.Response, error) {
			return sseResp(io.NopCloser(strings.NewReader(sse))), nil
		})
		m, err := (Models{}).New(context.Background(), domain.FormatOpenAI, app.ModelConfig{
			BaseURL: "https://api.example/v1", Upstream: "gpt-test", Origin: "ch1/gpt-test",
		}, rt)
		if err != nil {
			t.Fatal(err)
		}
		sr, err := m.Stream(context.Background(), []*schema.Message{schema.UserMessage("hi")})
		if err != nil {
			t.Fatal(err)
		}
		_, sp, finish, serr := collectRawStream(t, sr)
		if serr != nil {
			t.Fatalf("want clean EOF after content_filter terminal lock on bad JSON, got err: %v", serr)
		}
		if finish != "content_filter" {
			t.Fatalf("finish = %q, want content_filter", finish)
		}
		if sp != nil {
			t.Fatalf("want nil split on content_filter, got %+v", sp)
		}
	})

	t.Run("case-insensitive finish_reason LENGTH and Recitation/Refusal handling", func(t *testing.T) {
		for _, tc := range []struct {
			reason    string
			wantSplit bool
		}{
			{"LENGTH", true},
			{"MAX_TOKENS", true},
			{"Recitation", false},
			{"Refusal", false},
		} {
			sse := strings.Join([]string{
				`data: {"id":"req4","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"c0","type":"function","function":{"name":"Read","arguments":"{\"p\":\"a\"}"}}]}}]}`,
				`data: {"id":"req4","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"c1","type":"function","function":{"name":"Write","arguments":"{\"p\":"}}]}}]}`,
				`data: {"id":"req4","choices":[{"index":0,"delta":{},"finish_reason":"` + tc.reason + `"}]}`,
				`data: [DONE]`,
			}, "\n\n") + "\n\n"
			rt := rtFunc(func(*http.Request) (*http.Response, error) {
				return sseResp(io.NopCloser(strings.NewReader(sse))), nil
			})
			m, err := (Models{}).New(context.Background(), domain.FormatOpenAI, app.ModelConfig{
				BaseURL: "https://api.example/v1", Upstream: "gpt-test", Origin: "ch1/gpt-test",
			}, rt)
			if err != nil {
				t.Fatal(err)
			}
			sr, err := m.Stream(context.Background(), []*schema.Message{schema.UserMessage("hi")})
			if err != nil {
				t.Fatal(err)
			}
			_, sp, _, serr := collectRawStream(t, sr)
			if serr != nil {
				t.Fatalf("%s: unexpected err: %v", tc.reason, serr)
			}
			if tc.wantSplit && (sp == nil || sp.Keep == nil || len(sp.Keep.ToolCalls) != 1) {
				t.Fatalf("%s: want split with Keep=[c0], got %+v", tc.reason, sp)
			}
			if !tc.wantSplit && sp != nil {
				t.Fatalf("%s: want nil split, got %+v", tc.reason, sp)
			}
		}
	})

	t.Run("OpenRouter interrupted stream strips openrouter_reasoning_details even when Remnant is nil", func(t *testing.T) {
		sse := `data: {"id":"or1","choices":[{"index":0,"delta":{"role":"assistant","reasoning":"think","reasoning_details":[{"type":"reasoning.text","text":"think"}],"tool_calls":[{"index":0,"id":"c0","type":"function","function":{"name":"Read","arguments":"{\"p\":\"a\"}"}}]}}]}` + "\n\n"
		rt := rtFunc(func(*http.Request) (*http.Response, error) {
			return sseResp(&errAfterReader{data: []byte(sse), err: errors.New("eof reset")}), nil
		})
		m, err := (Models{}).New(context.Background(), domain.FormatOpenRouter, app.ModelConfig{
			BaseURL: "https://openrouter.example/api/v1", Upstream: "or-model", Origin: "ch1/or-model",
		}, rt)
		if err != nil {
			t.Fatal(err)
		}
		sr, err := m.Stream(context.Background(), []*schema.Message{schema.UserMessage("hi")})
		if err != nil {
			t.Fatal(err)
		}
		_, sp, _, serr := collectRawStream(t, sr)
		if serr == nil {
			t.Fatal("want read error")
		}
		if sp == nil || sp.Keep == nil || sp.Remnant != nil {
			t.Fatalf("want Keep with nil Remnant, got %+v", sp)
		}
		if _, has := sp.Keep.Extra[openRouterDetails]; has {
			t.Fatalf("Keep still carries %s: %+v", openRouterDetails, sp.Keep.Extra)
		}
	})
}

func TestClaudeStreamSalvageAndSafety(t *testing.T) {
	t.Parallel()
	t.Run("inline message_start bad UTF-8 taints inline tool_use", func(t *testing.T) {
		var emitted []*schema.Message
		s := newClaudeStream(func(m *schema.Message) { emitted = append(emitted, m) }, false, "req-1")
		raw := append([]byte(`{"type":"message_start","message":{"id":"m1","content":[{"type":"tool_use","id":"t1","name":"Write","input":{"path":"`), 0xff)
		raw = append(raw, []byte(`"}}]}}`)...)
		if _, err := s.handle(raw); err != nil {
			t.Fatal(err)
		}
		s.onAbort()
		for _, m := range emitted {
			if _, ok := m.Extra[app.StreamSplitKey]; ok {
				t.Fatalf("corrupt inline tool_use must not salvage: %+v", m.Extra)
			}
		}
	})

	t.Run("Remnant bad UTF-8 does not taint clean Keep prefix", func(t *testing.T) {
		var split *app.StreamSplit
		s := newClaudeStream(func(m *schema.Message) {
			if sp, ok := m.Extra[app.StreamSplitKey].(*app.StreamSplit); ok {
				split = sp
			}
		}, false, "req-2")
		evs := [][]byte{
			[]byte(`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t0","name":"Read","input":{}}}`),
			[]byte(`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"a\"}"}}`),
			[]byte(`{"type":"content_block_stop","index":0}`),
			[]byte(`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"t1","name":"Write","input":{}}}`),
			append(append([]byte(`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"text\":\"`), 0xfe), []byte(`"}}`)...),
		}
		for _, ev := range evs {
			if _, err := s.handle(ev); err != nil {
				t.Fatal(err)
			}
		}
		s.onAbort()
		if split == nil || split.Keep == nil || len(split.Keep.ToolCalls) != 1 || split.Keep.ToolCalls[0].ID != "t0" {
			t.Fatalf("want Keep=[t0], got %+v", split)
		}
		if split.Remnant == nil || len(split.Remnant.ToolCalls) != 1 || split.Remnant.ToolCalls[0].ID != "t1" {
			t.Fatalf("want Remnant=[t1], got %+v", split)
		}
	})

	t.Run("transport cut with thinking only in Remnant marks Keep claudeBlocks Lost=true", func(t *testing.T) {
		var split *app.StreamSplit
		s := newClaudeStream(func(m *schema.Message) {
			if sp, ok := m.Extra[app.StreamSplitKey].(*app.StreamSplit); ok {
				split = sp
			}
		}, false, "req-3")
		s.prefix = "sha256:lost-prefix"
		for _, ev := range []string{
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t0","name":"Read","input":{}}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"thinking","thinking":""}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"thinking_delta","thinking":"half thought"}}`,
		} {
			if _, err := s.handle([]byte(ev)); err != nil {
				t.Fatal(err)
			}
		}
		s.onAbort()
		if split == nil || split.Keep == nil {
			t.Fatalf("want split, got nil")
		}
		if len(split.Keep.ToolCalls) != 1 || split.Keep.ToolCalls[0].Function.Arguments != "{}" {
			t.Fatalf("zero-arg closed tool_use args = %+v", split.Keep.ToolCalls)
		}
		cb, ok := split.Keep.Extra[claudeBlocksKey].(claudeBlocks)
		if !ok || !cb.Lost {
			t.Fatalf("want claudeBlocks{Lost:true}, got %+v", split.Keep.Extra)
		}
		if _, hasPrefix := split.Keep.Extra[claudePrefixKey]; hasPrefix {
			t.Fatalf("lost Keep unexpectedly carries claude_prefix: %+v", split.Keep.Extra)
		}
	})

	t.Run("max_tokens with thinking in Keep and only text in Remnant preserves signature", func(t *testing.T) {
		var split *app.StreamSplit
		s := newClaudeStream(func(m *schema.Message) {
			if sp, ok := m.Extra[app.StreamSplitKey].(*app.StreamSplit); ok {
				split = sp
			}
		}, false, "req-4")
		s.prefix = "sha256:kept-prefix"
		for _, ev := range []string{
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"plan"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-1"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"t0","name":"Read","input":{}}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"cut off"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"max_tokens"}}`,
		} {
			if _, err := s.handle([]byte(ev)); err != nil {
				t.Fatal(err)
			}
		}
		if split == nil || split.Keep == nil || len(split.Keep.ToolCalls) != 1 {
			t.Fatalf("want split Keep=[t0], got %+v", split)
		}
		if split.Keep.ToolCalls[0].Function.Arguments != "{}" {
			t.Fatalf("closed zero-arg tool_use args = %q, want {}", split.Keep.ToolCalls[0].Function.Arguments)
		}
		if sig, _ := split.Keep.Extra[claudeSignature].(string); sig != "sig-1" {
			t.Fatalf("Keep signature = %v, want sig-1", split.Keep.Extra)
		}
		if pref, _ := split.Keep.Extra[claudePrefixKey].(string); pref != "sha256:kept-prefix" {
			t.Fatalf("Keep claude_prefix = %v, want sha256:kept-prefix", split.Keep.Extra)
		}
	})

	t.Run("refusal vetoes salvage", func(t *testing.T) {
		var split *app.StreamSplit
		s := newClaudeStream(func(m *schema.Message) {
			if sp, ok := m.Extra[app.StreamSplitKey].(*app.StreamSplit); ok {
				split = sp
			}
		}, false, "req-5")
		for _, ev := range []string{
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t0","name":"Read","input":{}}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"refusal"}}`,
		} {
			if _, err := s.handle([]byte(ev)); err != nil {
				t.Fatal(err)
			}
		}
		if split != nil {
			t.Fatalf("want nil split on refusal, got %+v", split)
		}
	})

	t.Run("out-of-order block indices cut at first unstopped canonical index", func(t *testing.T) {
		var split *app.StreamSplit
		s := newClaudeStream(func(m *schema.Message) {
			if sp, ok := m.Extra[app.StreamSplitKey].(*app.StreamSplit); ok {
				split = sp
			}
		}, false, "req-ooo")
		for _, ev := range []string{
			`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"t1","name":"Write","input":{}}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"a\":1}"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t0","name":"Read","input":{}}}`,
		} {
			if _, err := s.handle([]byte(ev)); err != nil {
				t.Fatal(err)
			}
		}
		s.onAbort()
		if split != nil {
			t.Fatalf("unstopped index=0 must block index=1 from Keep, got %+v", split)
		}
	})
}

func TestResponsesStreamSalvageAndSafety(t *testing.T) {
	t.Parallel()
	t.Run("output_item.done(incomplete) vetoes prior arguments.done", func(t *testing.T) {
		var split *app.StreamSplit
		s := newResponsesStream(func(m *schema.Message) {
			if sp, ok := m.Extra[app.StreamSplitKey].(*app.StreamSplit); ok {
				split = sp
			}
		}, false)
		for _, ev := range []string{
			`{"type":"response.output_item.added","output_index":0,"item":{"id":"fc0","type":"function_call","call_id":"c0","name":"Write","status":"in_progress"}}`,
			`{"type":"response.function_call_arguments.done","output_index":0,"item_id":"fc0","arguments":"{}"}`,
			`{"type":"response.output_item.done","output_index":0,"item":{"id":"fc0","type":"function_call","call_id":"c0","name":"Write","arguments":"{}","status":"incomplete"}}`,
			`{"type":"response.incomplete","response":{"id":"resp1","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"id":"fc0","type":"function_call","call_id":"c0","name":"Write","arguments":"{}","status":"incomplete"}]}}`,
		} {
			if _, err := s.handle([]byte(ev)); err != nil {
				t.Fatal(err)
			}
		}
		if split != nil {
			t.Fatalf("incomplete item must veto salvage, got %+v", split)
		}
	})

	t.Run("terminal snapshot overriding prior done item as incomplete vetoes salvage", func(t *testing.T) {
		var split *app.StreamSplit
		s := newResponsesStream(func(m *schema.Message) {
			if sp, ok := m.Extra[app.StreamSplitKey].(*app.StreamSplit); ok {
				split = sp
			}
		}, false)
		for _, ev := range []string{
			`{"type":"response.output_item.added","output_index":0,"item":{"id":"fc0","type":"function_call","call_id":"c0","name":"Write","status":"in_progress"}}`,
			`{"type":"response.output_item.done","output_index":0,"item":{"id":"fc0","type":"function_call","call_id":"c0","name":"Write","arguments":"{}","status":"completed"}}`,
			`{"type":"response.incomplete","response":{"id":"resp2","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"id":"fc0","type":"function_call","call_id":"c0","name":"Write","arguments":"{}","status":"incomplete"}]}}`,
		} {
			if _, err := s.handle([]byte(ev)); err != nil {
				t.Fatal(err)
			}
		}
		if split != nil {
			t.Fatalf("terminal incomplete override must veto salvage, got %+v", split)
		}
	})

	t.Run("tool_done then text_done then tool_partial keeps both tool_done and text_done, and drops skeleton when reasoning lacks encrypted_content", func(t *testing.T) {
		var split *app.StreamSplit
		s := newResponsesStream(func(m *schema.Message) {
			if sp, ok := m.Extra[app.StreamSplitKey].(*app.StreamSplit); ok {
				split = sp
			}
		}, false)
		for _, ev := range []string{
			`{"type":"response.created","response":{"id":"resp3","status":"in_progress"}}`,
			`{"type":"response.output_item.done","output_index":0,"item":{"id":"rs0","type":"reasoning","status":"completed","summary":[{"type":"summary_text","text":"thinking"}]}}`,
			`{"type":"response.output_item.done","output_index":1,"item":{"id":"fc1","type":"function_call","call_id":"c1","name":"Read","arguments":"{\"p\":\"a\"}","status":"completed"}}`,
			`{"type":"response.output_item.done","output_index":2,"item":{"id":"msg2","type":"message","status":"completed","content":[{"type":"output_text","text":"after read"}]}}`,
			`{"type":"response.output_item.added","output_index":3,"item":{"id":"fc3","type":"function_call","call_id":"c3","name":"Write","status":"in_progress"}}`,
			`{"type":"response.function_call_arguments.delta","output_index":3,"item_id":"fc3","delta":"{\"path\":"}`,
		} {
			if _, err := s.handle([]byte(ev)); err != nil {
				t.Fatal(err)
			}
		}
		s.onAbort()
		if split == nil || split.Keep == nil {
			t.Fatal("want split")
		}
		if len(split.Keep.ToolCalls) != 1 || split.Keep.ToolCalls[0].ID != "c1" || split.Keep.Content != "after read" {
			t.Fatalf("unexpected Keep: %+v", split.Keep)
		}
		if _, has := split.Keep.Extra[responsesItemsKey]; has {
			t.Fatalf("reasoning without encrypted_content must omit responsesItemsKey: %+v", split.Keep.Extra)
		}
		if split.Remnant == nil || len(split.Remnant.ToolCalls) != 1 || split.Remnant.ToolCalls[0].ID != "c3" {
			t.Fatalf("unexpected Remnant: %+v", split.Remnant)
		}
	})

	t.Run("response.refusal.done blocks salvage on abort", func(t *testing.T) {
		var split *app.StreamSplit
		s := newResponsesStream(func(m *schema.Message) {
			if sp, ok := m.Extra[app.StreamSplitKey].(*app.StreamSplit); ok {
				split = sp
			}
		}, false)
		for _, ev := range []string{
			`{"type":"response.output_item.done","output_index":0,"item":{"id":"fc0","type":"function_call","call_id":"c0","name":"Read","arguments":"{}","status":"completed"}}`,
			`{"type":"response.refusal.done","output_index":1,"refusal":"cannot comply"}`,
		} {
			if _, err := s.handle([]byte(ev)); err != nil {
				t.Fatal(err)
			}
		}
		s.onAbort()
		if split != nil {
			t.Fatalf("refusal.done must block salvage, got %+v", split)
		}
	})
}

func TestGeminiSalvageSignaturesAndTailImage(t *testing.T) {
	t.Parallel()
	t.Run("duplicate raw IDs dual-write legacy gemini_call_signatures by rewritten public ID", func(t *testing.T) {
		r := wire.NewRegistry()
		if err := RegisterExtras(r); err != nil {
			t.Fatal(err)
		}
		sigA, sigB := []byte("sig-a"), []byte("sig-b")
		m := &schema.Message{
			Role: schema.Assistant,
			ToolCalls: []schema.ToolCall{
				{ID: "dup", Function: schema.FunctionCall{Name: "Read", Arguments: `{"p":"1"}`}},
				{ID: "dup", Function: schema.FunctionCall{Name: "Read", Arguments: `{"p":"2"}`}},
			},
			Extra: map[string]any{
				originKey:         "ch/gem",
				geminiCallSigList: [][]byte{sigA, sigB},
			},
		}
		// Simulate barrier.go public ID rewrite for duplicate IDs.
		m.ToolCalls[1].ID = "mochy_call_n1_1"
		wn, err := msg.ToWire(r, msg.Node{ID: "n1", Msg: m})
		if err != nil {
			t.Fatal(err)
		}
		if r.Dropped() != 0 {
			t.Fatalf("dropped %d extras", r.Dropped())
		}
		// Verify legacy Values map has both final public IDs for rolled-back server.
		rawLegacy, ok := wn.Extras.Values[geminiCallSignatures]
		if !ok {
			t.Fatalf("missing legacy %s in Values: %+v", geminiCallSignatures, wn.Extras)
		}
		var legacy map[string][]byte
		if err := json.Unmarshal(rawLegacy, &legacy); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(legacy["dup"], sigA) || !bytes.Equal(legacy["mochy_call_n1_1"], sigB) {
			t.Fatalf("legacy map = %v, want dup=sig-a, mochy_call_n1_1=sig-b", legacy)
		}
		// Verify new server restores positional gemini_call_sig_list and replays both signatures.
		back, err := msg.FromWire(r, wn)
		if err != nil {
			t.Fatal(err)
		}
		content, err := geminiAssistant(back.Msg)
		if err != nil {
			t.Fatal(err)
		}
		if len(content.Parts) != 2 ||
			!bytes.Equal(content.Parts[0].ThoughtSignature, sigA) ||
			!bytes.Equal(content.Parts[1].ThoughtSignature, sigB) {
			t.Fatalf("replayed parts sigs mismatch: %+v", content.Parts)
		}
	})

	t.Run("same-frame image with incomplete call goes conservatively into Remnant", func(t *testing.T) {
		b64 := "iVBORw0KGgo="
		idx0, idx1 := 0, 1
		var st geminiSplitState
		st.observeChunk(geminiChunk{
			parts: []schema.MessageOutputPart{
				{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageOutputImage{
					MessagePartCommon: schema.MessagePartCommon{Base64Data: &b64, MIMEType: "image/png"},
				}},
			},
			partSigs: [][]byte{nil},
			calls: []schema.ToolCall{
				{Index: &idx0, ID: "c0", Function: schema.FunctionCall{Name: "Read", Arguments: `{}`}},
				{Index: &idx1, ID: "c1", Function: schema.FunctionCall{Name: "Write", Arguments: `{"x`}},
			},
			callSigList: [][]byte{nil, nil},
		})
		sp := st.buildSplit("MAX_TOKENS")
		if sp == nil || sp.Keep == nil || sp.Remnant == nil {
			t.Fatalf("want Keep+Remnant, got %+v", sp)
		}
		if len(sp.Keep.ToolCalls) != 1 || len(sp.Keep.AssistantGenMultiContent) != 0 {
			t.Fatalf("Keep should have [c0] and 0 same-frame images: %+v", sp.Keep)
		}
		if len(sp.Remnant.ToolCalls) != 1 || len(sp.Remnant.AssistantGenMultiContent) != 1 {
			t.Fatalf("Remnant should hold [c1] and the same-frame image: %+v", sp.Remnant)
		}
	})

	t.Run("filtered finish reasons block salvage and suppress trailing read error", func(t *testing.T) {
		for _, reason := range []string{"SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII"} {
			var emitted []*schema.Message
			s := &geminiStream{emit: func(m *schema.Message) { emitted = append(emitted, m) }}
			chunk := `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"Write","args":{}}}]},"finishReason":"` + reason + `"}]}`
			if _, err := s.handle([]byte(chunk)); err != nil {
				t.Fatalf("%s: handle err: %v", reason, err)
			}
			if !s.onAbort() {
				t.Fatalf("%s: filtered onAbort must return true to suppress trailing read error", reason)
			}
			var gotFinish string
			for _, m := range emitted {
				if m.ResponseMeta != nil && m.ResponseMeta.FinishReason != "" {
					gotFinish = m.ResponseMeta.FinishReason
				}
				if _, hasSplit := m.Extra[app.StreamSplitKey]; hasSplit {
					t.Fatalf("%s: filtered finish must not emit split", reason)
				}
			}
			if gotFinish != reason {
				t.Fatalf("%s: got finish %q", reason, gotFinish)
			}
		}
	})
}

func TestProtocolSalvageReviewRegressions(t *testing.T) {
	t.Parallel()
	t.Run("chat ACL content_filter followed by empty stop still delivers content_filter", func(t *testing.T) {
		sse := strings.Join([]string{
			`data: {"id":"req-cf","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"c0","type":"function","function":{"name":"Write","arguments":"{}"}}]}}]}`,
			`data: {"id":"req-cf","choices":[{"index":0,"delta":{},"finish_reason":"content_filter"}]}`,
			`data: {"id":"req-cf","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			`data: [DONE]`,
		}, "\n\n") + "\n\n"
		rt := rtFunc(func(*http.Request) (*http.Response, error) {
			return sseResp(io.NopCloser(strings.NewReader(sse))), nil
		})
		m, err := (Models{}).New(context.Background(), domain.FormatOpenAI, app.ModelConfig{
			BaseURL: "https://api.example/v1", Upstream: "gpt-test", Origin: "ch1/gpt-test",
		}, rt)
		if err != nil {
			t.Fatal(err)
		}
		sr, err := m.Stream(context.Background(), []*schema.Message{schema.UserMessage("hi")})
		if err != nil {
			t.Fatal(err)
		}
		_, sp, finish, serr := collectRawStream(t, sr)
		if serr != nil || finish != "content_filter" || sp != nil {
			t.Fatalf("finish=%q sp=%+v err=%v, want content_filter/nil/nil", finish, sp, serr)
		}
	})

	t.Run("chat repeated identical id/name merges without concatenation and U+FFFD vetoes salvage", func(t *testing.T) {
		idx0, idx1 := 0, 1
		var st chatSplitState
		st.observe(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{
			{Index: &idx0, ID: "c0", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: `{"p":`}},
		}}, "")
		st.observe(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{
			{Index: &idx0, ID: "c0", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: `"a"}`}},
		}}, "")
		st.observe(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{
			{Index: &idx1, ID: "c1", Type: "function", Function: schema.FunctionCall{Name: "Write", Arguments: "{\"p\":\"\ufffd\"}"}},
		}}, "")
		sp := st.buildSplit("", true, "")
		if sp == nil || sp.Keep == nil || len(sp.Keep.ToolCalls) != 1 {
			t.Fatalf("want Keep=[c0], got %+v", sp)
		}
		if sp.Keep.ToolCalls[0].ID != "c0" || sp.Keep.ToolCalls[0].Function.Name != "Read" {
			t.Fatalf("repeated id/name corrupted: %+v", sp.Keep.ToolCalls[0])
		}
		if sp.Remnant == nil || len(sp.Remnant.ToolCalls) != 1 || sp.Remnant.ToolCalls[0].ID != "c1" {
			t.Fatalf("U+FFFD call c1 must go to Remnant: %+v", sp.Remnant)
		}
	})

	t.Run("chat indexless calls across frames do not collapse into slot 0", func(t *testing.T) {
		var st chatSplitState
		st.observe(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{
			{ID: "c0", Type: "function", Function: schema.FunctionCall{Name: "Write", Arguments: ""}},
		}}, "")
		st.observe(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{
			{ID: "c1", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: "{}"}},
		}}, "")
		if st.allCallsCompleteAndContiguous() {
			t.Fatal("incomplete c0 must not be masked by c1's {}")
		}
		if sp := st.buildSplit("", true, ""); sp != nil {
			t.Fatalf("indexless stream must not salvage: %+v", sp)
		}
	})

	t.Run("gemini cross-frame calls assign monotonic Index and empty sig slot does not borrow legacy map", func(t *testing.T) {
		var emitted []*schema.Message
		gs := &geminiStream{emit: func(m *schema.Message) { emitted = append(emitted, m) }}
		for _, ev := range []string{
			`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"Read","args":{"p":"1"}},"thoughtSignature":"c2lnMA=="}]}}]}`,
			`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"Read","args":{"p":"2"}}}]}}]}`,
		} {
			if _, err := gs.handle([]byte(ev)); err != nil {
				t.Fatal(err)
			}
		}
		// Inject a third chunk carrying invalid UTF-8 in args, then abort.
		rawBad := append(append([]byte(`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"Write","args":{"p":"`), 0xff), []byte(`"}}}]}}]}`)...)
		if _, err := gs.handle(rawBad); err != nil {
			t.Fatal(err)
		}
		if len(emitted) != 3 {
			t.Fatalf("emitted %d frames, want 3", len(emitted))
		}
		if *emitted[0].ToolCalls[0].Index != 0 || *emitted[1].ToolCalls[0].Index != 1 || *emitted[2].ToolCalls[0].Index != 2 {
			t.Fatalf("live chunk indices = %d,%d,%d; want 0,1,2", *emitted[0].ToolCalls[0].Index, *emitted[1].ToolCalls[0].Index, *emitted[2].ToolCalls[0].Index)
		}
		if gs.onAbort() {
			t.Fatal("non-filtered abort must return false")
		}
		sp, _ := emitted[len(emitted)-1].Extra[app.StreamSplitKey].(*app.StreamSplit)
		if sp == nil || sp.Keep == nil || len(sp.Keep.ToolCalls) != 2 {
			t.Fatalf("want Keep=[0,1], got %+v", sp)
		}
		if *sp.Keep.ToolCalls[0].Index != 0 || *sp.Keep.ToolCalls[1].Index != 1 {
			t.Fatalf("Keep indices = %d,%d; want 0,1", *sp.Keep.ToolCalls[0].Index, *sp.Keep.ToolCalls[1].Index)
		}
		if sp.Remnant == nil || len(sp.Remnant.ToolCalls) != 1 || sp.Remnant.ToolCalls[0].Function.Name != "Write" {
			t.Fatalf("U+FFFD call 2 must go to Remnant: %+v", sp.Remnant)
		}
		// Even with duplicate IDs and a populated legacy map, slot 1 (nil in sigList) must NOT borrow sig0!
		dupKeep := *sp.Keep
		dupKeep.ToolCalls = []schema.ToolCall{
			{ID: "dup", Function: sp.Keep.ToolCalls[0].Function},
			{ID: "dup", Function: sp.Keep.ToolCalls[1].Function},
		}
		dupKeep.Extra = map[string]any{
			geminiCallSigList:    [][]byte{[]byte("sig0"), nil},
			geminiCallSignatures: map[string][]byte{"dup": []byte("sig0")},
		}
		content, err := geminiAssistant(&dupKeep)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(content.Parts[0].ThoughtSignature, []byte("sig0")) {
			t.Fatalf("call 0 missing sig0: %+v", content.Parts[0])
		}
		if len(content.Parts[1].ThoughtSignature) != 0 {
			t.Fatalf("empty sig slot 1 borrowed sig0: %+v", content.Parts[1])
		}
	})

	t.Run("responses refusal precedence, terminal snapshot empty args/type change, and U+FFFD", func(t *testing.T) {
		// 1) Empty refusal.done + completed with tool_call -> finishReason is "refusal" (not tool_calls).
		var last *schema.Message
		s := newResponsesStream(func(m *schema.Message) { last = m }, false)
		for _, ev := range []string{
			`{"type":"response.output_item.done","output_index":0,"item":{"id":"fc0","type":"function_call","call_id":"c0","name":"Write","arguments":"{}","status":"completed"}}`,
			`{"type":"response.refusal.done","output_index":1,"refusal":""}`,
			`{"type":"response.completed","response":{"id":"r-ref","status":"completed","output":[{"id":"fc0","type":"function_call","call_id":"c0","name":"Write","arguments":"{}","status":"completed"}]}}`,
		} {
			if _, err := s.handle([]byte(ev)); err != nil {
				t.Fatal(err)
			}
		}
		if last == nil || last.ResponseMeta == nil || last.ResponseMeta.FinishReason != "refusal" {
			t.Fatalf("want FinishReason=refusal, got %+v", last)
		}

		// 2) Terminal response.incomplete explicitly clearing arguments:"" vetoes prior output_item.done.
		var split *app.StreamSplit
		s2 := newResponsesStream(func(m *schema.Message) {
			if sp, ok := m.Extra[app.StreamSplitKey].(*app.StreamSplit); ok {
				split = sp
			}
		}, false)
		for _, ev := range []string{
			`{"type":"response.output_item.done","output_index":0,"item":{"id":"fc0","type":"function_call","call_id":"c0","name":"Write","arguments":"{}","status":"completed"}}`,
			`{"type":"response.incomplete","response":{"id":"r-clr","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"id":"fc0","type":"function_call","call_id":"c0","name":"Write","arguments":"","status":"completed"}]}}`,
		} {
			if _, err := s2.handle([]byte(ev)); err != nil {
				t.Fatal(err)
			}
		}
		if split != nil {
			t.Fatalf("terminal arguments:\"\" must veto salvage, got %+v", split)
		}
	})

	t.Run("claude citations_delta on tool_use vetoes salvage and refusal+readErr is terminal", func(t *testing.T) {
		var split *app.StreamSplit
		s := newClaudeStream(func(m *schema.Message) {
			if sp, ok := m.Extra[app.StreamSplitKey].(*app.StreamSplit); ok {
				split = sp
			}
		}, false, "req-cit")
		for _, ev := range []string{
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t0","name":"Write","input":{}}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"a\":1}"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"citations_delta","citation":{"type":"char_location"}}}`,
			`{"type":"content_block_stop","index":0}`,
		} {
			if _, err := s.handle([]byte(ev)); err != nil {
				t.Fatal(err)
			}
		}
		if s.onAbort() {
			t.Fatal("non-refusal abort must return false")
		}
		if split != nil {
			t.Fatalf("citations_delta on tool_use must veto salvage, got %+v", split)
		}
		// Refusal followed by onAbort returns true so pumpEvents suppresses retryable read error.
		s2 := newClaudeStream(func(*schema.Message) {}, false, "req-ref")
		if _, err := s2.handle([]byte(`{"type":"message_delta","delta":{"stop_reason":"refusal"}}`)); err != nil {
			t.Fatal(err)
		}
		if !s2.onAbort() {
			t.Fatal("refusal onAbort must return true to suppress read error retry")
		}
	})
}
