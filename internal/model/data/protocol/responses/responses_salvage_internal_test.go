package responses

import (
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
)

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

func TestResponsesSalvageReviewRegressions(t *testing.T) {
	t.Parallel()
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

}
