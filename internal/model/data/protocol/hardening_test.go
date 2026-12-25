package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

func TestClaudeRequestNilGuards(t *testing.T) {
	t.Parallel()
	if _, err := claudeTools([]*schema.ToolInfo{nil}); err == nil {
		t.Fatal("nil tool did not return an error")
	}
	// Leading nil messages before system/user must not panic.
	sys, msgs, _, err := claudeMessages([]*schema.Message{nil, schema.SystemMessage("s"), nil, schema.UserMessage("hi")}, nil, nil)
	if err != nil || len(sys) != 1 || len(msgs) != 1 {
		t.Fatalf("claudeMessages with nils = sys:%d msgs:%d err:%v", len(sys), len(msgs), err)
	}
	if _, _, _, err := claudeMessages([]*schema.Message{nil, nil}, nil, nil); err == nil {
		t.Fatal("all-nil input did not return an error")
	}
}

func TestGeminiEffortOffNoneStopAndMaxOutput(t *testing.T) {
	t.Parallel()
	for _, eff := range []string{"off", "OFF", "none", "NONE"} {
		var captured map[string]any
		rt := rtFunc(func(r *http.Request) (*http.Response, error) {
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &captured)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)),
			}, nil
		})
		m, err := (Models{}).New(t.Context(), domain.FormatGoogle, app.ModelConfig{
			BaseURL:   "https://gen.example",
			Upstream:  "gemini-3.8-flash",
			Effort:    eff,
			MaxOutput: 2048,
		}, rt)
		if err != nil {
			t.Fatalf("Effort=%q: %v", eff, err)
		}
		if _, err := m.Generate(t.Context(), []*schema.Message{schema.UserMessage("hi")},
			einomodel.WithMaxTokens(999), einomodel.WithStop([]string{"END", "STOP"})); err != nil {
			t.Fatalf("Effort=%q Generate: %v", eff, err)
		}
		gc, _ := captured["generationConfig"].(map[string]any)
		tc, _ := gc["thinkingConfig"].(map[string]any)
		if tc["thinkingLevel"] != nil {
			t.Fatalf("Effort=%q sent thinkingLevel=%v (causes 400); want thinkingBudget=0", eff, tc["thinkingLevel"])
		}
		if tc["thinkingBudget"] != float64(0) {
			t.Fatalf("Effort=%q thinkingBudget = %v, want 0", eff, tc["thinkingBudget"])
		}
		if gc["maxOutputTokens"] != float64(2048) {
			t.Fatalf("maxOutputTokens = %v, want 2048 (cfg.MaxOutput)", gc["maxOutputTokens"])
		}
		stops, _ := gc["stopSequences"].([]any)
		if len(stops) != 2 || stops[0] != "END" || stops[1] != "STOP" {
			t.Fatalf("stopSequences = %v, want [END STOP]", gc["stopSequences"])
		}
	}
}

// Gemini SSE streams are no longer capped at 24 MiB total body size while each
// individual SSE event remains capped at 64 MiB.
func TestGeminiStreamAllowsOver24MiBTotalBody(t *testing.T) {
	t.Parallel()
	const chunks = 26
	payload := strings.Repeat("a", 1<<20) // 1 MiB per SSE event -> 26 MiB total
	pr, pw := io.Pipe()
	go func() {
		defer pw.Close()
		for i := range chunks {
			finish := ""
			if i == chunks-1 {
				finish = `,"finishReason":"STOP"`
			}
			_, _ = fmt.Fprintf(pw, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":%q}]}%s}]}\n\n", payload, finish)
		}
	}()
	rt := rtFunc(func(*http.Request) (*http.Response, error) {
		return sseResp(pr), nil
	})
	m, err := (Models{}).New(t.Context(), domain.FormatGoogle, app.ModelConfig{
		BaseURL:  "https://gen.example",
		Upstream: "gemini-3.8-flash",
	}, rt)
	if err != nil {
		t.Fatal(err)
	}
	sr, err := m.Stream(t.Context(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil {
		t.Fatal(err)
	}
	defer sr.Close()
	total := 0
	for {
		c, err := sr.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("stream failed after %d bytes: %v", total, err)
		}
		if c != nil {
			total += len(c.Content)
		}
	}
	if total != chunks*len(payload) {
		t.Fatalf("received %d bytes, want %d", total, chunks*len(payload))
	}
}

func TestResponsesErrorShapesRefusalAbortAndTaintedEncrypted(t *testing.T) {
	t.Parallel()
	t.Run("stream top-level error object and string without type=error fail cleanly", func(t *testing.T) {
		for _, raw := range []string{
			`{"error":{"code":"rate_limit_exceeded","message":"slow down"}}`,
			`{"error":"gateway overload"}`,
		} {
			s := newResponsesStream(func(*schema.Message) {}, false)
			end, err := s.handle([]byte(raw))
			if !end || err == nil {
				t.Fatalf("handle(%s) = (%v, %v), want (true, error)", raw, end, err)
			}
		}
	})

	t.Run("Generate maps top-level error object and string shapes cleanly", func(t *testing.T) {
		for _, body := range []string{
			`{"error":{"code":"rate_limit_exceeded","message":"slow down"}}`,
			`{"error":"gateway overload"}`,
		} {
			rt := rtFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			})
			m, err := (Models{}).New(t.Context(), domain.FormatOpenAIResponses, app.ModelConfig{
				BaseURL: "https://api.example/v1", Upstream: "gpt-test",
			}, rt)
			if err != nil {
				t.Fatal(err)
			}
			_, err = m.Generate(t.Context(), []*schema.Message{schema.UserMessage("hi")})
			if err == nil || !strings.Contains(err.Error(), "response failed") {
				t.Fatalf("Generate(%s) err = %v, want response failed", body, err)
			}
		}
	})

	t.Run("refusal abort flushes pending refusal text", func(t *testing.T) {
		var got strings.Builder
		var finish string
		s := newResponsesStream(func(m *schema.Message) {
			got.WriteString(m.Content)
			if m.ResponseMeta != nil && m.ResponseMeta.FinishReason != "" {
				finish = m.ResponseMeta.FinishReason
			}
		}, false)
		// Open item 0 (not done) so item 1's refusal delta stays pending in buffer.
		if _, err := s.handle([]byte(`{"type":"response.output_item.added","output_index":0,"item":{"id":"m0","type":"message"}}`)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.handle([]byte(`{"type":"response.refusal.delta","output_index":1,"content_index":0,"delta":"cannot help with that"}`)); err != nil {
			t.Fatal(err)
		}
		if !s.onAbort() {
			t.Fatal("onAbort() = false, want true for refusal")
		}
		if finish != "refusal" || !strings.Contains(got.String(), "cannot help with that") {
			t.Fatalf("finish=%q text=%q, want refusal text preserved", finish, got.String())
		}
	})

	t.Run("errored split strips reasoning encrypted_content", func(t *testing.T) {
		var split *app.StreamSplit
		s := newResponsesStream(func(m *schema.Message) {
			if sp, ok := m.Extra[app.StreamSplitKey].(*app.StreamSplit); ok {
				split = sp
			}
		}, false)
		for _, ev := range []string{
			`{"type":"response.output_item.done","output_index":0,"item":{"id":"rs0","type":"reasoning","status":"completed","summary":[{"type":"summary_text","text":"plan"}],"encrypted_content":"ENC-TAINTED"}}`,
			`{"type":"response.output_item.done","output_index":1,"item":{"id":"fc1","type":"function_call","call_id":"c1","name":"Read","arguments":"{}","status":"completed"}}`,
			`{"type":"response.output_item.added","output_index":2,"item":{"id":"fc2","type":"function_call","call_id":"c2","name":"Write","status":"in_progress"}}`,
		} {
			if _, err := s.handle([]byte(ev)); err != nil {
				t.Fatal(err)
			}
		}
		s.onAbort()
		if split == nil || split.Keep == nil {
			t.Fatal("want split")
		}
		if _, has := split.Keep.Extra[responsesItemsKey]; has {
			t.Fatalf("errored split kept encrypted_content skeleton: %+v", split.Keep.Extra)
		}
	})

	t.Run("bad UTF-8 on reasoning strips encrypted_content from completed skeleton", func(t *testing.T) {
		var last *schema.Message
		s := newResponsesStream(func(m *schema.Message) { last = m }, false)
		raw := append(append([]byte(`{"type":"response.output_item.done","output_index":0,"item":{"id":"rs0","type":"reasoning","status":"completed","summary":[{"type":"summary_text","text":"bad`), 0xff), []byte(`"}],"encrypted_content":"ENC-BAD"}}`)...)
		if _, err := s.handle(raw); err != nil {
			t.Fatal(err)
		}
		if _, err := s.handle([]byte(`{"type":"response.completed","response":{"id":"r1","status":"completed","output":[{"id":"rs0","type":"reasoning","status":"completed","encrypted_content":"ENC-BAD"}]}}`)); err != nil {
			t.Fatal(err)
		}
		if last != nil && last.Extra != nil {
			if _, has := last.Extra[responsesItemsKey]; has {
				t.Fatalf("bad UTF-8 reasoning kept responsesItemsKey: %+v", last.Extra)
			}
		}
	})
}

func TestJSONReplyBounded(t *testing.T) {
	t.Parallel()
	// Stream > 64 MiB into jsonReply to verify bounded cap triggers ProtocolError without unbounded OOM.
	var buf bytes.Buffer
	buf.WriteString(`{"data":"`)
	chunk := bytes.Repeat([]byte("x"), 1<<20)
	for range 65 {
		buf.Write(chunk)
	}
	buf.WriteString(`"}`)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(&buf),
	}
	var out map[string]any
	_, _, err := jsonReply("chat", resp, &out)
	var pe *app.ProtocolError
	if !errors.As(err, &pe) || !strings.Contains(pe.Message, "64 MiB") {
		t.Fatalf("jsonReply over 64 MiB err = %v, want 64 MiB ProtocolError", err)
	}
}
