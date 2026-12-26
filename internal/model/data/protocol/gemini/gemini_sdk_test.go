package gemini

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
	"google.golang.org/genai"

	"github.com/mochyai/mochy/internal/model/app"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestGeminiSDKTypesOnWire verifies that HTTP failures unwrap to genai.APIError
// across Generate, Stream, simulated stream, and search stream (while truncated
// error reads do not), and that replayed thought signatures decode cleanly into
// genai.Content.
func TestGeminiSDKTypesOnWire(t *testing.T) {
	t.Parallel()

	entries := []struct {
		name   string
		model  string
		search bool
		stream bool
	}{
		{"generate", "gemini-3.8-flash", false, false},
		{"stream", "gemini-3.8-flash", false, true},
		{"simulated stream", "gemini-nano-banana-2.1", false, true},
		{"search stream", "gemini-3.8-flash", true, true},
	}

	callEntry := func(t *testing.T, hc *http.Client, baseURL, model string, search, stream bool) error {
		t.Helper()
		cfg := app.ModelConfig{Upstream: model, BaseURL: baseURL}
		if search {
			cfg.Search = &app.SearchRequest{}
		}
		m, err := Row.NewClient(t.Context(), cfg, hc)
		if err != nil {
			t.Fatal(err)
		}
		in := []*schema.Message{schema.UserMessage("hi")}
		if !stream {
			_, err = m.Generate(t.Context(), in)
			return err
		}
		sr, err := m.Stream(t.Context(), in)
		if err != nil {
			return err
		}
		defer sr.Close()
		for {
			if _, rerr := sr.Recv(); rerr != nil {
				if errors.Is(rerr, io.EOF) {
					return nil
				}
				return rerr
			}
		}
	}

	t.Run("HTTP error replies unwrap to genai.APIError", func(t *testing.T) {
		for _, body := range []string{
			`{"error":{"code":403,"message":"bad","status":"TEST","details":[{"a":1}]}}`,
			`{"error":{}}`,
			`{"error":null}`,
			`upstream down`,
			``,
		} {
			for _, e := range entries {
				t.Run(e.name, func(t *testing.T) {
					hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
						return &http.Response{
							StatusCode: http.StatusBadRequest,
							Status:     "400 Bad Request",
							Header:     http.Header{"Content-Type": {"application/json"}},
							Body:       io.NopCloser(strings.NewReader(body)),
							Request:    r,
						}, nil
					})}
					err := callEntry(t, hc, "", e.model, e.search, e.stream)
					var apiErr genai.APIError
					if err == nil || !errors.As(err, &apiErr) {
						t.Fatalf("entry %s body %q: err %T (%v) does not unwrap to genai.APIError", e.name, body, err, err)
					}
				})
			}
		}
	})

	t.Run("truncated error read does not wrap as genai.APIError", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go func() {
					defer c.Close()
					req, err := http.ReadRequest(bufio.NewReader(c))
					if err != nil {
						return
					}
					_, _ = io.Copy(io.Discard, req.Body)
					_, _ = io.WriteString(c, "HTTP/1.1 503 Service Unavailable\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"error\":")
				}()
			}
		}()
		baseURL := "http://" + ln.Addr().String()
		for _, e := range entries {
			t.Run(e.name, func(t *testing.T) {
				err := callEntry(t, http.DefaultClient, baseURL, e.model, e.search, e.stream)
				var apiErr genai.APIError
				if err == nil || errors.As(err, &apiErr) || !errors.Is(err, io.ErrUnexpectedEOF) {
					t.Fatalf("entry %s half-reply err = %T (%v), want non-APIError ErrUnexpectedEOF", e.name, err, err)
				}
			})
		}
	})

	t.Run("replayed placeholder and real signatures decode into genai.Content", func(t *testing.T) {
		var captured []byte
		hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			var err error
			captured, err = io.ReadAll(r.Body)
			if err != nil {
				return nil, err
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     "200 OK",
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)),
				Request:    r,
			}, nil
		})}
		m, err := Row.NewClient(t.Context(), app.ModelConfig{Upstream: "gemini-3.8-flash"}, hc)
		if err != nil {
			t.Fatal(err)
		}
		reply := &schema.Message{
			Role:    schema.Assistant,
			Content: "text",
			Extra:   map[string]any{"gemini_call_signatures": map[string][]byte{"c2": []byte("s")}},
			ToolCalls: []schema.ToolCall{
				{ID: "c1", Function: schema.FunctionCall{Name: "Read", Arguments: "{}"}},
				{ID: "c2", Function: schema.FunctionCall{Name: "Read", Arguments: "{}"}},
			},
		}
		in := []*schema.Message{
			schema.UserMessage("hi"),
			reply,
			{Role: schema.Tool, ToolCallID: "c1", ToolName: "Read", Content: "A"},
			{Role: schema.Tool, ToolCallID: "c2", ToolName: "Read", Content: "B"},
		}
		if _, err := m.Generate(t.Context(), in); err != nil {
			t.Fatal(err)
		}
		var body struct {
			Contents []*genai.Content `json:"contents"`
		}
		if err := json.Unmarshal(captured, &body); err != nil {
			t.Fatalf("unmarshal into genai.Content: %v", err)
		}
		parts := body.Contents[1].Parts
		if len(parts) != 3 || parts[0].Text != "text" || parts[0].ThoughtSignature != nil ||
			string(parts[1].ThoughtSignature) != "skip_thought_signature_validator" || string(parts[2].ThoughtSignature) != "s" {
			t.Fatalf("decoded genai.Content parts = %+v (raw %s)", parts, captured)
		}
	})
}
