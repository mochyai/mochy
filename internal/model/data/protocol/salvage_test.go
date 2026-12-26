package protocol

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/domain"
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
		if sp.Keep.Extra[codec.OriginKey] != "ch1/gpt-test" || sp.Keep.Extra[codec.EndpointKey] == "" {
			t.Fatalf("Keep missing origin/endpoint: %+v", sp.Keep.Extra)
		}
		if sp.Remnant.Extra[codec.OriginKey] != "ch1/gpt-test" || sp.Remnant.Extra[codec.EndpointKey] != nil {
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
		if _, has := sp.Keep.Extra[codec.OpenRouterDetails]; has {
			t.Fatalf("Keep still carries %s: %+v", codec.OpenRouterDetails, sp.Keep.Extra)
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

}
