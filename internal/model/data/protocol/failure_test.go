package protocol_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// What a client leaves in the Observation is enough for ClassifyHTTP,
// which is how model/app classifies a failed attempt.
func TestFailureClassification(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		reply      fakeoai.Reply
		stream     bool
		want       domain.FailureClass
		status     int
		retryAfter string
	}{
		{"auth", fakeoai.Fail(401, "Incorrect API key provided"), false, domain.FailAuth, 401, ""},
		{"rate limited", fakeoai.RateLimited("7"), false, domain.FailRateLimited, 429, "7"},
		{"rate limited stream", fakeoai.RateLimited("3"), true, domain.FailRateLimited, 429, "3"},
		{"unavailable", fakeoai.Fail(503, "overloaded"), true, domain.FailUnavailable, 503, ""},
		{"context overflow", fakeoai.Fail(400, "This model's maximum context length is 8192 tokens"), false,
			domain.FailContextOverflow, 400, ""},
		{"bad request", fakeoai.Fail(400, "messages: invalid"), false, domain.FailBadRequest, 400, ""},
		{"cut mid stream", fakeoai.Reply{Content: []string{"a", "b", "c"}, CutAfter: 1}, true,
			domain.FailInterrupted, 200, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := fakeoai.New(t, tt.reply)
			a := newAttempt(t, srv, newUpstream(srv), app.ModelConfig{})
			var err error
			if tt.stream {
				sr, serr := a.client.Stream(context.Background(), history())
				if err = serr; err == nil {
					_, err = concat(sr)
				}
			} else {
				_, err = a.client.Generate(context.Background(), history())
			}
			if err == nil {
				t.Fatal("call succeeded")
			}
			o := a.obs
			got := domain.ClassifyHTTP(o.Status, o.RetryAfter, o.ErrBody, !o.Sent)
			if got != tt.want || o.Status != tt.status || o.RetryAfter != tt.retryAfter || !o.Sent {
				t.Fatalf("class %s status %d retry %q sent %v (err %v), want %s %d %q",
					got, o.Status, o.RetryAfter, o.Sent, err, tt.want, tt.status, tt.retryAfter)
			}
			if n := len(srv.Requests()); n != 1 {
				t.Fatalf("SDK sent %d requests; it must not retry", n)
			}
		})
	}
}

// The native formats classify the same way, and their SDKs do not retry:
// a retry would be a second round trip of the one egress binding. The
// overflow bodies are what the vendors send; an overflow is the existing
// context-overflow failure.
func TestNativeFailureClassification(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		format domain.Format
		reply  wireReply
		want   domain.FailureClass
	}{
		{"messages-v1 rate limited", domain.FormatAnthropic, wireReply{Status: 429, Type: "application/json",
			Body: `{"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`}, domain.FailRateLimited},
		{"messages-v1 overloaded", domain.FormatAnthropic, wireReply{Status: 529, Type: "application/json",
			Body: `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`}, domain.FailUnavailable},
		{"messages-v1 unavailable", domain.FormatAnthropic, wireReply{Status: 503, Type: "text/plain", Body: "upstream down"},
			domain.FailUnavailable},
		{"messages-v1 prompt too long", domain.FormatAnthropic, wireReply{Status: 400, Type: "application/json",
			Body: `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 210000 tokens > 200000 maximum"}}`},
			domain.FailContextOverflow},
		{"messages-v1 window full", domain.FormatAnthropic, claudeLimit(199000), domain.FailContextOverflow},
		{"generate-content exhausted", domain.FormatGoogle, wireReply{Status: 429, Type: "application/json",
			Body: `{"error":{"code":429,"message":"Resource has been exhausted (e.g. check quota).","status":"RESOURCE_EXHAUSTED"}}`},
			domain.FailRateLimited},
		{"generate-content unavailable", domain.FormatGoogle, wireReply{Status: 503, Type: "application/json",
			Body: `{"error":{"code":503,"message":"The model is overloaded. Please try again later.","status":"UNAVAILABLE"}}`},
			domain.FailUnavailable},
		{"generate-content too many tokens", domain.FormatGoogle, wireReply{Status: 400, Type: "application/json",
			Body: `{"error":{"code":400,"message":"The input token count (1200000) exceeds the maximum number of tokens allowed (1048576).","status":"INVALID_ARGUMENT"}}`},
			domain.FailContextOverflow},
		{"responses rate limited", domain.FormatOpenAIResponses, wireReply{Status: 429, Type: "application/json",
			Body: `{"error":{"type":"requests","code":"rate_limit_exceeded","message":"slow down"}}`}, domain.FailRateLimited},
		{"responses unavailable", domain.FormatOpenAIResponses, wireReply{Status: 503, Type: "text/plain", Body: "upstream down"},
			domain.FailUnavailable},
		{"responses context too long", domain.FormatOpenAIResponses, wireReply{Status: 400, Type: "application/json",
			Body: `{"error":{"type":"invalid_request_error","code":"context_length_exceeded","message":"Your input exceeds the context window of this model."}}`},
			domain.FailContextOverflow},
	}
	for _, tt := range tests {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", tt.name, stream), func(t *testing.T) {
				n := newNative(t, tt.reply)
				a := n.attempt(tt.format, nativeCfg(tt.format))
				if _, err := call(t, a, stream, hi()); err == nil {
					t.Fatal("call succeeded")
				}
				o := a.obs
				if got := domain.ClassifyHTTP(o.Status, o.RetryAfter, o.ErrBody, !o.Sent); got != tt.want {
					t.Fatalf("class %s, want %s (status %d, body %s)", got, tt.want, o.Status, o.ErrBody)
				}
				if got := len(n.requests()); got != 1 {
					t.Fatalf("SDK sent %d requests; it must not retry", got)
				}
			})
		}
	}
}

// A connection the upstream drops is one round trip, Interrupted: the SDK
// does not retry it either.
func TestNativeDroppedConnectionNotRetried(t *testing.T) {
	t.Parallel()
	for _, f := range nativeFormats {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}))
		cfg := nativeCfg(f)
		cfg.BaseURL = srv.URL
		a := newRawAttempt(t, &upstream{hc: srv.Client()}, f, cfg)
		if _, err := call(t, a, true, hi()); err == nil {
			t.Fatalf("%s: call succeeded", f)
		}
		srv.Close()
		o := a.obs
		if got := domain.ClassifyHTTP(o.Status, o.RetryAfter, o.ErrBody, !o.Sent); got != domain.FailInterrupted {
			t.Errorf("%s: class %s", f, got)
		}
		if hits.Load() != 1 {
			t.Errorf("%s: %d requests; the SDK must not retry", f, hits.Load())
		}
	}
}

type protocolRowSpec struct {
	name       string
	format     domain.Format
	cfg        func() app.ModelConfig
	partialSSE string
}

// allProtocolRows covers every registered wire protocol implementation in
// protocol.go (Chat Completions, compat-router dialect, Responses, Messages,
// and GenerateContent).
var allProtocolRows = []protocolRowSpec{
	{
		name:       "chat-completions",
		format:     domain.FormatOpenAI,
		cfg:        func() app.ModelConfig { return app.ModelConfig{Upstream: "chat-test"} },
		partialSSE: "data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"part\"}}]}\n\n",
	},
	{
		name:       "compat-router",
		format:     domain.FormatOpenRouter,
		cfg:        func() app.ModelConfig { return app.ModelConfig{Upstream: "router-test"} },
		partialSSE: "data: {\"id\":\"r1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"part\"}}]}\n\n",
	},
	{
		name:       "responses",
		format:     domain.FormatOpenAIResponses,
		cfg:        func() app.ModelConfig { return app.ModelConfig{Upstream: "resp-test"} },
		partialSSE: "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\",\"status\":\"in_progress\"}}\n\ndata: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"content_index\":0,\"delta\":\"part\"}\n\n",
	},
	{
		name:       "messages-v1",
		format:     domain.FormatAnthropic,
		cfg:        func() app.ModelConfig { return claudeCfg("claude-opus-5-5", "", false) },
		partialSSE: "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"model\":\"claude-opus-5-5\",\"usage\":{\"input_tokens\":1,\"output_tokens\":0}}}\n\nevent: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"part\"}}\n\n",
	},
	{
		name:       "generate-content",
		format:     domain.FormatGoogle,
		cfg:        func() app.ModelConfig { return app.ModelConfig{Upstream: "gemini-3.8-flash"} },
		partialSSE: "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"part\"}]}}]}\n\n",
	},
}

// Every wire protocol row classifies 4xx (400/401/429) and 5xx (500/503)
// upstream failures consistently on both Generate and Stream, preserves
// Retry-After on 429, and never retries inside its SDK.
func TestAllFormatsHTTPFailures(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		status     int
		ctype      string
		retryAfter string
		body       string
		want       domain.FailureClass
	}{
		{"400-bad-request", http.StatusBadRequest, "application/json", "", `{"error":{"message":"invalid parameter"}}`, domain.FailBadRequest},
		{"401-auth", http.StatusUnauthorized, "application/json", "", `{"error":{"message":"bad credentials"}}`, domain.FailAuth},
		{"429-rate-limited", http.StatusTooManyRequests, "application/json", "9", `{"error":{"message":"slow down"}}`, domain.FailRateLimited},
		{"500-internal", http.StatusInternalServerError, "application/json", "", `{"error":{"message":"internal failure"}}`, domain.FailUnavailable},
		{"503-unavailable", http.StatusServiceUnavailable, "text/plain", "", "upstream unavailable", domain.FailUnavailable},
	}
	for _, row := range allProtocolRows {
		for _, tc := range cases {
			for _, stream := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/stream=%t", row.name, tc.name, stream), func(t *testing.T) {
					var hits atomic.Int32
					srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						hits.Add(1)
						_, _ = io.Copy(io.Discard, r.Body)
						if tc.retryAfter != "" {
							w.Header().Set("Retry-After", tc.retryAfter)
						}
						w.Header().Set("Content-Type", tc.ctype)
						w.WriteHeader(tc.status)
						_, _ = io.WriteString(w, tc.body)
					}))
					defer srv.Close()

					cfg := row.cfg()
					cfg.BaseURL = srv.URL
					a := newRawAttempt(t, &upstream{hc: srv.Client()}, row.format, cfg)
					if _, err := call(t, a, stream, hi()); err == nil {
						t.Fatal("call succeeded, want error")
					}
					o := a.obs
					got := domain.ClassifyHTTP(o.Status, o.RetryAfter, o.ErrBody, !o.Sent)
					if got != tc.want || o.Status != tc.status || o.RetryAfter != tc.retryAfter || !o.Sent {
						t.Fatalf("class=%s status=%d retry=%q sent=%v, want %s %d %q",
							got, o.Status, o.RetryAfter, o.Sent, tc.want, tc.status, tc.retryAfter)
					}
					if n := hits.Load(); n != 1 {
						t.Fatalf("upstream received %d requests, want 1 (no SDK retry)", n)
					}
				})
			}
		}
	}
}

// Every wire protocol row treats mid-stream EOF (truncated stream before any
// terminal marker) and mid-stream TCP aborts as interrupted failures without
// retrying.
func TestAllFormatsMidStreamDisconnect(t *testing.T) {
	t.Parallel()
	modes := []struct {
		name  string
		abort bool
	}{
		{"truncated-eof", false},
		{"connection-cut", true},
	}
	for _, row := range allProtocolRows {
		for _, mode := range modes {
			t.Run(row.name+"/"+mode.name, func(t *testing.T) {
				var hits atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					hits.Add(1)
					_, _ = io.Copy(io.Discard, r.Body)
					w.Header().Set("Content-Type", "text/event-stream")
					w.WriteHeader(http.StatusOK)
					_, _ = io.WriteString(w, row.partialSSE)
					if f, ok := w.(http.Flusher); ok {
						f.Flush()
					}
					if mode.abort {
						panic(http.ErrAbortHandler)
					}
				}))
				defer srv.Close()

				cfg := row.cfg()
				cfg.BaseURL = srv.URL
				a := newRawAttempt(t, &upstream{hc: srv.Client()}, row.format, cfg)
				sr, err := a.client.Stream(context.Background(), hi())
				if err != nil {
					t.Fatalf("Stream open failed before partial chunk: %v", err)
				}
				defer sr.Close()
				var partial strings.Builder
				for {
					chunk, rerr := sr.Recv()
					if rerr != nil {
						err = rerr
						break
					}
					if chunk != nil {
						partial.WriteString(chunk.Content)
					}
				}
				if partial.String() != "part" {
					t.Fatalf("partial text before disconnect = %q, want %q (err=%v)", partial.String(), "part", err)
				}
				if err == nil || errors.Is(err, io.EOF) {
					t.Fatalf("truncated stream returned %v, want non-EOF error", err)
				}
				o := a.obs
				got := domain.ClassifyHTTP(o.Status, o.RetryAfter, []byte(err.Error()), !o.Sent)
				if got != domain.FailInterrupted || o.Status != http.StatusOK || !o.Sent {
					t.Fatalf("class=%s status=%d sent=%v err=%v, want %s 200 true",
						got, o.Status, o.Sent, err, domain.FailInterrupted)
				}
				if n := hits.Load(); n != 1 {
					t.Fatalf("upstream received %d requests, want 1 (no SDK retry)", n)
				}
			})
		}
	}
}

// Every wire protocol row rejects malformed SSE chunks, truncated SSE JSON
// frames, non-SSE 200 stream bodies, and malformed JSON non-stream replies
// cleanly as interrupted failures without panicking or retrying.
func TestAllFormatsMalformedPayloads(t *testing.T) {
	t.Parallel()
	for _, row := range allProtocolRows {
		cases := []struct {
			name     string
			stream   bool
			ctype    string
			body     string
			wantText string
		}{
			{"invalid-sse-json", true, "text/event-stream", row.partialSSE + "data: {not-json\n\n", "not valid JSON"},
			{"truncated-sse-frame", true, "text/event-stream", "data: {\"truncated\":", "not valid JSON"},
			{"non-sse-content-type", true, "text/html", "<html>bad gateway</html>", "instead of an event stream"},
			{"invalid-generate-json", false, "application/json", `{"broken":`, ""},
		}
		for _, tc := range cases {
			t.Run(row.name+"/"+tc.name, func(t *testing.T) {
				var hits atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					hits.Add(1)
					_, _ = io.Copy(io.Discard, r.Body)
					w.Header().Set("Content-Type", tc.ctype)
					w.WriteHeader(http.StatusOK)
					_, _ = io.WriteString(w, tc.body)
				}))
				defer srv.Close()

				cfg := row.cfg()
				cfg.BaseURL = srv.URL
				a := newRawAttempt(t, &upstream{hc: srv.Client()}, row.format, cfg)
				_, err := call(t, a, tc.stream, hi())
				if err == nil {
					t.Fatal("malformed payload succeeded, want error")
				}
				if tc.wantText != "" && !strings.Contains(err.Error(), tc.wantText) {
					t.Fatalf("err = %q, want substring %q", err.Error(), tc.wantText)
				}
				o := a.obs
				got := domain.ClassifyHTTP(o.Status, o.RetryAfter, []byte(err.Error()), !o.Sent)
				if got != domain.FailInterrupted || o.Status != http.StatusOK || !o.Sent {
					t.Fatalf("class=%s status=%d sent=%v err=%v, want %s 200 true",
						got, o.Status, o.Sent, err, domain.FailInterrupted)
				}
				if n := hits.Load(); n != 1 {
					t.Fatalf("upstream received %d requests, want 1 (no SDK retry)", n)
				}
			})
		}
	}
}
