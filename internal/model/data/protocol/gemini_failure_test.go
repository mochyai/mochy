package protocol_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/eino/callbacks"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	"github.com/mochyai/mochy/internal/model/domain"
)

// The probes that mapped the old client's replies, each with what the
// row does now: a thought's signature beside an unsigned answer is lost
// (A); a signature after a call stays the reply's, not the call's (B); an
// error event fails with its data (C); a stream without a finish reason is
// cut off (D); a comment is no event (E); a reasoning reply with two
// parallel calls goes back as it came, its results as one content (F);
// two thoughts and two texts join, the tool use prompt counted (G); a
// blocked prompt fails with its reason (H); an HTTP failure is the SDK's
// error, no prefix (I).
func TestGeminiProbeCases(t *testing.T) {
	cfg := geminiCfg("gemini-3.8-flash", "", false)
	cfg.Origin = "ch-1/gemini-3.8-flash"
	t.Run("A", func(t *testing.T) {
		got, err := call(t, newNative(t, geminiJSON(geminiReply(`{"text":"t","thought":true,"thoughtSignature":"`+b64("s")+`"}`,
			`{"text":"x"}`))).attempt(domain.FormatGoogle, cfg), false, hi())
		if err != nil || got.Extra["gemini_thought_signature"] != nil || got.Extra["gemini_part_signatures"] != nil {
			t.Fatalf("%v %v", err, got.Extra)
		}
	})
	t.Run("B", func(t *testing.T) {
		n := newNative(t, geminiSSE(`{"candidates":[{"content":{"role":"model","parts":[`+geminiCall("Read", `{}`, "")+`]}}]}`,
			`{"candidates":[{"content":{"role":"model","parts":[{"text":"","thoughtSignature":"`+b64("s")+`"}]},"finishReason":"STOP"}]}`),
			geminiJSON(geminiOK))
		got, err := call(t, n.attempt(domain.FormatGoogle, cfg), true, hi())
		if err != nil || string(got.Extra["gemini_thought_signature"].([]byte)) != "s" || got.Extra["gemini_call_signatures"] != nil {
			t.Fatalf("%v %v", err, got.Extra)
		}
		back := storedAgain(t, got)
		if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, append(append(hi(), back), results(back, "A")...)); err != nil {
			t.Fatal(err)
		}
		if p := modelTurns(t, n, 1)[0]; len(p) != 1 || p[0]["thoughtSignature"] == b64("s") {
			t.Fatalf("model turn %v", p)
		}
	})
	t.Run("C", func(t *testing.T) {
		_, err := call(t, newNative(t, geminiSSE(`{"error":{"code":500,"message":"boom","status":"INTERNAL"}}`)).attempt(domain.FormatGoogle, cfg), true, hi())
		if err == nil || !strings.Contains(err.Error(), `"message":"boom"`) {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("D", func(t *testing.T) {
		_, err := call(t, newNative(t, geminiSSE(`{"candidates":[{"content":{"parts":[{"text":"cut"}]}}]}`)).attempt(domain.FormatGoogle, cfg), true, hi())
		if err == nil || !strings.Contains(err.Error(), "ended before the reply did") {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("E", func(t *testing.T) {
		got, err := call(t, newNative(t, wireReply{Type: "text/event-stream", Body: ": keep-alive\n\nevent: x\ndata: " + geminiOK + "\n\n"}).attempt(domain.FormatGoogle, cfg), true, hi())
		if err != nil || got.Content != "ok" {
			t.Fatalf("%v %+v", err, got)
		}
	})
	t.Run("F", func(t *testing.T) {
		n := newNative(t, geminiJSON(geminiReply(`{"text":"plan","thought":true}`, geminiCall("Read", `{"p":"a"}`, "s1"),
			geminiCall("Read", `{"p":"b"}`, ""))), geminiJSON(geminiOK))
		got, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, hi())
		if err != nil {
			t.Fatal(err)
		}
		back := storedAgain(t, got)
		if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, append(append(hi(), back), results(back, "[1,2]", "B")...)); err != nil {
			t.Fatal(err)
		}
		contents := n.requests()[1].Body["contents"].([]any)
		if got := raw(t, contents[1:]); got != `[{"parts":[{"text":"plan","thought":true},`+
			`{"functionCall":{"args":{"p":"a"},"name":"Read"},"thoughtSignature":"`+b64("s1")+`"},`+
			`{"functionCall":{"args":{"p":"b"},"name":"Read"}}],"role":"model"},`+
			`{"parts":[{"functionResponse":{"name":"Read","response":{"output":"[1,2]"}}},`+
			`{"functionResponse":{"name":"Read","response":{"output":"B"}}}],"role":"user"}]` {
			t.Fatalf("contents %s", got)
		}
	})
	t.Run("G", func(t *testing.T) {
		got, err := call(t, newNative(t, geminiJSON(`{"candidates":[{"content":{"parts":[{"text":"one","thought":true},`+
			`{"text":"two","thought":true},{"text":"a"},{"text":"b"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,`+
			`"toolUsePromptTokenCount":7,"candidatesTokenCount":3,"thoughtsTokenCount":2,"totalTokenCount":22}}`)).attempt(domain.FormatGoogle, cfg), false, hi())
		if err != nil || got.ReasoningContent != "onetwo" || got.Content != "ab" || len(got.MultiContent) != 0 ||
			got.ResponseMeta.Usage.PromptTokens != 17 || got.ResponseMeta.Usage.CompletionTokens != 5 {
			t.Fatalf("%v %+v %+v", err, got, got.ResponseMeta.Usage)
		}
		// Two text parts are one body the loop can store.
		if back := committed(t, got); back.Content != "ab" && len(back.AssistantGenMultiContent) == 0 {
			t.Fatalf("stored %+v", back)
		}
	})
	t.Run("H", func(t *testing.T) {
		_, err := call(t, newNative(t, geminiJSON(`{"promptFeedback":{"blockReason":"SAFETY"}}`)).attempt(domain.FormatGoogle, cfg), false, hi())
		if err == nil || !strings.Contains(err.Error(), "SAFETY") {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("I", func(t *testing.T) {
		_, err := call(t, newNative(t, wireReply{Status: 400, Type: "application/json",
			Body: `{"error":{"code":400,"message":"bad","status":"INVALID_ARGUMENT"}}`}).attempt(domain.FormatGoogle, cfg), false, hi())
		if err == nil || err.Error() != "Error 400, Message: bad, Status: INVALID_ARGUMENT, Details: []" {
			t.Fatalf("err %v", err)
		}
	})
}

// geminiEntries are the four ways a call reaches the row: Generate, a
// stream, the simulated stream of a model that only generates, and a
// search's stream.
var geminiEntries = []struct {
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

func geminiEntryCfg(model string, search bool) app.ModelConfig {
	cfg := geminiCfg(model, "", false)
	if search {
		cfg.Search = &app.SearchRequest{}
	}
	return cfg
}

// A failed reply is the SDK's error value, by its rules, the same text on
// every entry: the body's error object as it is, else the status with the
// body, whole however long. The failure classes read the body egress
// observed, its first 64 KiB, as the attempt reads it. A body that breaks
// while read fails with the read error.
func TestGeminiHTTPFailures(t *testing.T) {
	big := strings.Repeat("x", 70<<10)
	for _, tt := range []struct {
		name, body, want string
		class            domain.FailureClass
	}{
		{"error object", `{"error":{"code":403,"message":"bad","status":"TEST","details":[{"a":1}]}}`,
			"Error 403, Message: bad, Status: TEST, Details: [map[a:1]]", domain.FailBadRequest},
		{"empty object", `{"error":{}}`, "Error 0, Message: , Status: , Details: []", domain.FailBadRequest},
		{"missing fields", `{"error":{"message":"m"}}`, "Error 0, Message: m, Status: , Details: []", domain.FailBadRequest},
		{"null", `{"error":null}`, `Error 400, Message: {"error":null}, Status: 400 Bad Request, Details: []`, domain.FailBadRequest},
		{"string", `{"error":"x"}`, `Error 400, Message: {"error":"x"}, Status: 400 Bad Request, Details: []`, domain.FailBadRequest},
		{"array", `[1]`, `Error 400, Message: [1], Status: 400 Bad Request, Details: []`, domain.FailBadRequest},
		{"text", `upstream down`, `Error 400, Message: upstream down, Status: 400 Bad Request, Details: []`, domain.FailBadRequest},
		{"empty", ``, `Error 400, Message: , Status: 400 Bad Request, Details: []`, domain.FailBadRequest},
		{"code within 64 KiB", `{"error":{"code":429,"message":"slow","status":"RESOURCE_EXHAUSTED"}}`,
			"Error 429, Message: slow, Status: RESOURCE_EXHAUSTED, Details: []", domain.FailRateLimited},
		{"code past 64 KiB", `{"error":{"code":429,"message":"` + big + `","status":"RESOURCE_EXHAUSTED"}}`,
			"Error 429, Message: " + big + ", Status: RESOURCE_EXHAUSTED, Details: []", domain.FailBadRequest},
	} {
		for _, e := range geminiEntries {
			t.Run(tt.name+"/"+e.name, func(t *testing.T) {
				a := newNative(t, wireReply{Status: 400, Type: "application/json", Body: tt.body}).attempt(domain.FormatGoogle, geminiEntryCfg(e.model, e.search))
				_, err := call(t, a, e.stream, hi())
				if err == nil || err.Error() != tt.want {
					t.Fatalf("err %v", err)
				}
				o := a.obs
				if got := domain.ClassifyHTTP(o.Status, o.RetryAfter, o.ErrBody, !o.Sent); got != tt.class {
					t.Fatalf("class %s", got)
				}
			})
		}
	}
	for _, e := range geminiEntries {
		srv := halfReply(t, "HTTP/1.1 503 Service Unavailable\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"error\":")
		cfg := geminiEntryCfg(e.model, e.search)
		cfg.BaseURL = "http://" + srv
		_, err := call(t, newRawAttempt(t, &upstream{hc: http.DefaultClient}, domain.FormatGoogle, cfg), e.stream, hi())
		if err == nil || !errors.Is(err, io.ErrUnexpectedEOF) ||
			!strings.Contains(err.Error(), `read gemini error reply`) || !strings.Contains(err.Error(), `{"error":`) {
			t.Fatalf("%s: err %v", e.name, err)
		}
	}
}

// An error in a 2xx reply fails the call with its text, which the
// failure classes read in place of a body: an error event of a stream, an
// error object as a whole reply, a stream answered with a body that is no
// event stream, its media type another or none.
func TestGeminiErrorsInA2xxReply(t *testing.T) {
	exhausted := `{"error":{"code":429,"message":"slow","status":"RESOURCE_EXHAUSTED"}}`
	for _, tt := range []struct {
		name   string
		reply  wireReply
		stream bool
		text   string
		want   domain.FailureClass
	}{
		{"error event", geminiSSE(`{"candidates":[{"content":{"parts":[{"text":"x"}]}}]}`, exhausted), true,
			"gemini reply error", domain.FailRateLimited},
		{"error event, unavailable", geminiSSE(`{"error":{"code":503,"message":"busy","status":"UNAVAILABLE"}}`), true,
			"gemini reply error", domain.FailUnavailable},
		{"whole reply", geminiJSON(exhausted), false, "gemini reply error", domain.FailRateLimited},
		{"whole reply beside a candidate", geminiJSON(`{"error":{"code":503,"status":"UNAVAILABLE"},` + geminiOK[1:]), false,
			"gemini reply error", domain.FailUnavailable},
		{"no event stream", geminiJSON(exhausted), true, `answered "application/json; charset=UTF-8" instead of an event stream`,
			domain.FailRateLimited},
		{"no media type", wireReply{Body: exhausted}, true, `answered "" instead of an event stream`, domain.FailRateLimited},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := newNative(t, tt.reply).attempt(domain.FormatGoogle, geminiCfg("gemini-3.8-flash", "", false))
			_, err := call(t, a, tt.stream, hi())
			if err == nil || a.obs.Status != 200 || !strings.Contains(err.Error(), tt.text) {
				t.Fatalf("status %d err %v", a.obs.Status, err)
			}
			if got := domain.ClassifyHTTP(200, "", []byte(err.Error()), false); got != tt.want {
				t.Fatalf("class %s: %v", got, err)
			}
		})
	}
}

// halfReply is a server that answers every connection with head and hangs
// up, its body cut short.
func halfReply(t *testing.T, head string) string {
	t.Helper()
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
				r := bufio.NewReader(c)
				req, err := http.ReadRequest(r)
				if err != nil {
					return
				}
				io.Copy(io.Discard, req.Body)
				io.WriteString(c, head)
			}()
		}
	}()
	return ln.Addr().String()
}

// countedBody is a reply body that reports each Close.
type countedBody struct {
	io.Reader
	closes atomic.Int32
	closed chan struct{}
	once   sync.Once
}

func (b *countedBody) Close() error {
	b.closes.Add(1)
	b.once.Do(func() { close(b.closed) })
	return nil
}

// bodyTransport answers every request with status, a content type and
// body, which it keeps to count its closes.
type bodyTransport struct {
	status int
	typ    string
	read   func(r *http.Request) io.Reader
	mu     sync.Mutex
	bodies []*countedBody
}

func (b *bodyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	body := &countedBody{Reader: b.read(r), closed: make(chan struct{})}
	b.mu.Lock()
	b.bodies = append(b.bodies, body)
	b.mu.Unlock()
	return &http.Response{StatusCode: b.status, Status: http.StatusText(b.status), Header: http.Header{"Content-Type": {b.typ}},
		Body: body, Request: r}, nil
}

// Every reply body is closed exactly once, however the call ends: a
// failure before the stream opens, a stream that fails after, a cancel, a
// reader that leaves early, a whole reply.
func TestGeminiBodyClosedOnce(t *testing.T) {
	ok := func(*http.Request) io.Reader { return strings.NewReader("data: " + geminiOK + "\n\n") }
	// endless streams until the request's context ends, as a connection
	// does.
	endless := func(r *http.Request) io.Reader {
		pr, pw := io.Pipe()
		go func() {
			<-r.Context().Done()
			pw.CloseWithError(r.Context().Err())
		}()
		go func() {
			for {
				if _, err := fmt.Fprintf(pw, "data: %s\n\n", `{"candidates":[{"content":{"parts":[{"text":"x"}]}}]}`); err != nil {
					return
				}
			}
		}()
		return pr
	}
	for _, tt := range []struct {
		name   string
		tr     *bodyTransport
		stream bool
		run    func(t *testing.T, sr *schema.StreamReader[*schema.Message], cancel context.CancelFunc)
	}{
		{"HTTP failure", &bodyTransport{status: 500, typ: "application/json", read: func(*http.Request) io.Reader { return strings.NewReader(`{}`) }}, true, nil},
		{"not an event stream", &bodyTransport{status: 200, typ: "application/json", read: ok}, true, nil},
		{"broken after it opened", &bodyTransport{status: 200, typ: "text/event-stream",
			read: func(*http.Request) io.Reader { return strings.NewReader("data: {\"error\":{\"code\":1}}\n\n") }}, true, nil},
		{"cancelled", &bodyTransport{status: 200, typ: "text/event-stream", read: endless}, true,
			func(t *testing.T, sr *schema.StreamReader[*schema.Message], cancel context.CancelFunc) {
				if _, err := sr.Recv(); err != nil {
					t.Fatal(err)
				}
				cancel()
				for {
					if _, err := sr.Recv(); err != nil {
						if !errors.Is(err, context.Canceled) {
							t.Fatalf("err %v, want the cancel", err)
						}
						return
					}
				}
			}},
		{"reader left", &bodyTransport{status: 200, typ: "text/event-stream", read: endless}, true,
			func(t *testing.T, sr *schema.StreamReader[*schema.Message], _ context.CancelFunc) {
				if _, err := sr.Recv(); err != nil {
					t.Fatal(err)
				}
				sr.Close()
			}},
		{"whole reply", &bodyTransport{status: 200, typ: "application/json",
			read: func(*http.Request) io.Reader { return strings.NewReader(geminiOK) }}, false, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, err := protocol.Models{}.New(t.Context(), domain.FormatGoogle, geminiCfg("gemini-3.8-flash", "", false), tt.tr)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if !tt.stream {
				if _, err := c.Generate(ctx, hi()); err != nil {
					t.Fatal(err)
				}
			} else if sr, err := c.Stream(ctx, hi()); err == nil {
				if tt.run != nil {
					tt.run(t, sr, cancel)
				} else {
					for {
						if _, err := sr.Recv(); err != nil {
							break
						}
					}
				}
			}
			body := tt.tr.bodies[0]
			select {
			case <-body.closed:
			case <-time.After(10 * time.Second):
				t.Fatal("the body was never closed")
			}
			// The pump has stopped once the body is closed; a second close
			// would follow at once from the same goroutine.
			if waitFor(func() bool { return body.closes.Load() > 1 }, 50*time.Millisecond) || body.closes.Load() != 1 {
				t.Fatalf("closed %d times", body.closes.Load())
			}
		})
	}
}

// waitFor polls cond until it holds or d passes.
func waitFor(cond func() bool, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		runtime.Gosched()
	}
	return cond()
}

// Each failure reaches the callbacks once: a request that cannot be built
// and a reply that cannot open or be read as OnError after OnStart, on
// either entry; a stream that breaks after it opened through the stream
// it handed over.
func TestGeminiCallbacksOnFailure(t *testing.T) {
	bad := []*schema.Message{schema.UserMessage("go"), {Role: schema.Assistant, ToolCalls: []schema.ToolCall{{ID: "c",
		Function: schema.FunctionCall{Name: "f", Arguments: "[1]"}}}}}
	failed := wireReply{Status: 500, Type: "application/json", Body: `{"error":{"code":500}}`}
	for _, tt := range []struct {
		name   string
		reply  wireReply
		input  []*schema.Message
		stream bool
		errors int32
	}{
		{"request not built", geminiSSE(geminiOK), bad, true, 1},
		{"HTTP failure", failed, hi(), true, 1},
		{"not an event stream", geminiJSON(geminiOK), hi(), true, 1},
		{"broken after it opened", geminiSSE(`{"error":{"code":500}}`), hi(), true, 0},
		{"request not built, generated", geminiJSON(geminiOK), bad, false, 1},
		{"HTTP failure, generated", failed, hi(), false, 1},
		{"an error reply, generated", geminiJSON(`{"error":{"code":500}}`), hi(), false, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := newNative(t, tt.reply).attempt(domain.FormatGoogle, geminiCfg("gemini-3.8-flash", "", false))
			var starts, ends, errs atomic.Int32
			var order []string
			var mu sync.Mutex
			note := func(s string) { mu.Lock(); order = append(order, s); mu.Unlock() }
			handler := callbacks.NewHandlerBuilder().
				OnStartFn(func(ctx context.Context, _ *callbacks.RunInfo, _ callbacks.CallbackInput) context.Context {
					starts.Add(1)
					note("start")
					return ctx
				}).
				OnErrorFn(func(ctx context.Context, _ *callbacks.RunInfo, _ error) context.Context {
					errs.Add(1)
					note("error")
					return ctx
				}).
				OnEndFn(func(ctx context.Context, _ *callbacks.RunInfo, _ callbacks.CallbackOutput) context.Context {
					ends.Add(1)
					return ctx
				}).
				OnEndWithStreamOutputFn(func(ctx context.Context, _ *callbacks.RunInfo, out *schema.StreamReader[callbacks.CallbackOutput]) context.Context {
					out.Close()
					ends.Add(1)
					return ctx
				}).Build()
			ctx := callbacks.InitCallbacks(t.Context(), nil, handler)
			var err error
			if tt.stream {
				var sr *schema.StreamReader[*schema.Message]
				if sr, err = a.client.Stream(ctx, tt.input); err == nil {
					_, err = concat(sr)
				}
			} else {
				_, err = a.client.Generate(ctx, tt.input)
			}
			if err == nil {
				t.Fatal("the call passed")
			}
			if starts.Load() != 1 || errs.Load() != tt.errors || ends.Load() != 1-tt.errors {
				t.Fatalf("starts=%d errors=%d ends=%d", starts.Load(), errs.Load(), ends.Load())
			}
			if tt.errors == 1 && (order[0] != "start" || order[1] != "error") {
				t.Fatalf("order %v", order)
			}
		})
	}
}

// The callbacks see each call's config, the candidate's model and the
// options' limit and sampling, and the usage each output reports: a whole
// reply's, and in a stream each frame's, a chunk of only usage too.
func TestGeminiCallbacksReportConfigAndUsage(t *testing.T) {
	early := `{"usageMetadata":{"promptTokenCount":4,"totalTokenCount":4}}`
	last := `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}],` +
		`"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":2,"totalTokenCount":6}}`
	want := einomodel.Config{Model: "gemini-3.8-flash", MaxTokens: 100, Temperature: 0.5, TopP: 0.25}
	opts := []einomodel.Option{einomodel.WithMaxTokens(100), einomodel.WithTemperature(0.5), einomodel.WithTopP(0.25)}
	for _, tt := range []struct {
		stream bool
		reply  wireReply
		totals []int
	}{{false, geminiJSON(last), []int{6}}, {true, geminiSSE(early, last), []int{4, 6}}} {
		a := newNative(t, tt.reply).attempt(domain.FormatGoogle, geminiCfg("gemini-3.8-flash", "", false))
		var mu sync.Mutex
		var in *einomodel.CallbackInput
		var outs []*einomodel.CallbackOutput
		var read sync.WaitGroup
		keep := func(o callbacks.CallbackOutput) {
			mu.Lock()
			outs = append(outs, einomodel.ConvCallbackOutput(o))
			mu.Unlock()
		}
		handler := callbacks.NewHandlerBuilder().
			OnStartFn(func(ctx context.Context, _ *callbacks.RunInfo, i callbacks.CallbackInput) context.Context {
				in = einomodel.ConvCallbackInput(i)
				return ctx
			}).
			OnEndFn(func(ctx context.Context, _ *callbacks.RunInfo, o callbacks.CallbackOutput) context.Context {
				keep(o)
				return ctx
			}).
			OnEndWithStreamOutputFn(func(ctx context.Context, _ *callbacks.RunInfo, sr *schema.StreamReader[callbacks.CallbackOutput]) context.Context {
				read.Go(func() {
					defer sr.Close()
					for {
						o, err := sr.Recv()
						if err != nil {
							return
						}
						keep(o)
					}
				})
				return ctx
			}).Build()
		ctx := callbacks.InitCallbacks(t.Context(), nil, handler)
		var err error
		if tt.stream {
			var sr *schema.StreamReader[*schema.Message]
			if sr, err = a.client.Stream(ctx, hi(), opts...); err == nil {
				_, err = concat(sr)
			}
		} else {
			_, err = a.client.Generate(ctx, hi(), opts...)
		}
		read.Wait()
		if err != nil || in == nil || !reflect.DeepEqual(*in.Config, want) {
			t.Fatalf("stream=%t: err %v, start config %+v", tt.stream, err, in)
		}
		var totals []int
		for _, o := range outs {
			if !reflect.DeepEqual(*o.Config, want) {
				t.Fatalf("stream=%t: output config %+v", tt.stream, o.Config)
			}
			if o.TokenUsage != nil {
				totals = append(totals, o.TokenUsage.TotalTokens)
			}
		}
		if fmt.Sprint(totals) != fmt.Sprint(tt.totals) {
			t.Fatalf("stream=%t: usage totals %v, want %v", tt.stream, totals, tt.totals)
		}
	}
}

// A model that only generates streams through one Generate: one start
// and one end, the usage on its first frame.
func TestGeminiSimulatedStreamCallbacks(t *testing.T) {
	n := newNative(t, geminiJSON(`{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}],`+
		`"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":2,"totalTokenCount":6}}`))
	a := n.attempt(domain.FormatGoogle, geminiCfg("gemini-nano-banana-2.1", "", false))
	var starts, ends atomic.Int32
	handler := callbacks.NewHandlerBuilder().
		OnStartFn(func(ctx context.Context, _ *callbacks.RunInfo, _ callbacks.CallbackInput) context.Context {
			starts.Add(1)
			return ctx
		}).
		OnEndFn(func(ctx context.Context, _ *callbacks.RunInfo, _ callbacks.CallbackOutput) context.Context {
			ends.Add(1)
			return ctx
		}).
		OnEndWithStreamOutputFn(func(ctx context.Context, _ *callbacks.RunInfo, out *schema.StreamReader[callbacks.CallbackOutput]) context.Context {
			out.Close()
			ends.Add(1)
			return ctx
		}).Build()
	sr, err := a.client.Stream(callbacks.InitCallbacks(t.Context(), nil, handler), hi())
	if err != nil {
		t.Fatal(err)
	}
	first, err := sr.Recv()
	if err != nil || first.ResponseMeta == nil || first.ResponseMeta.Usage == nil || first.ResponseMeta.Usage.PromptTokens != 4 {
		t.Fatalf("first frame %+v err %v", first, err)
	}
	sr.Close()
	if starts.Load() != 1 || ends.Load() != 1 {
		t.Fatalf("starts=%d ends=%d", starts.Load(), ends.Load())
	}
}

// Nothing is read from the environment: with Google's variables set, the
// request still goes to the official API with only its own headers, and
// nothing is logged.
func TestGeminiIgnoresEnvironment(t *testing.T) {
	for k, v := range map[string]string{"GOOGLE_GEMINI_BASE_URL": "http://127.0.0.1:1/elsewhere", "GOOGLE_API_KEY": "k1",
		"GEMINI_API_KEY": "k2", "GOOGLE_GENAI_USE_VERTEXAI": "true", "GOOGLE_CLOUD_PROJECT": "p", "GOOGLE_CLOUD_LOCATION": "l"} {
		t.Setenv(k, v)
	}
	var logs bytes.Buffer
	prevSlog, prevLog := slog.Default(), log.Writer()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	log.SetOutput(&logs)
	t.Cleanup(func() { slog.SetDefault(prevSlog); log.SetOutput(prevLog) })
	rt := &headersSeen{}
	c, err := protocol.Models{}.New(t.Context(), domain.FormatGoogle, app.ModelConfig{Upstream: "gemini-3.8-flash"}, rt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Generate(t.Context(), hi()); !errors.Is(err, errStop) {
		t.Fatalf("Generate err = %v, want the transport's error", err)
	}
	if want := "https://generativelanguage.googleapis.com/v1beta/models/gemini-3.8-flash:generateContent"; rt.url != want {
		t.Fatalf("request URL = %q, want %q", rt.url, want)
	}
	if len(rt.header) != 2 || rt.header.Get("Content-Type") != "application/json" || rt.header.Get("X-Goog-Api-Key") == "" {
		t.Fatalf("headers %v", rt.header)
	}
	if logs.Len() != 0 {
		t.Fatalf("logged %s", logs.String())
	}
}

// headersSeen records the request URL and headers and sends nothing.
type headersSeen struct {
	url    string
	header http.Header
}

func (h *headersSeen) RoundTrip(r *http.Request) (*http.Response, error) {
	h.url, h.header = r.URL.String(), r.Header.Clone()
	return nil, errStop
}

// One bound client serves calls at once, generated and streamed: each
// request carries its own options and the bound tools once.
func TestGeminiConcurrentCalls(t *testing.T) {
	var mu sync.Mutex
	var bodies [][]byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return
		}
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, ":streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: %s\n\n", geminiOK)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, geminiOK)
	}))
	t.Cleanup(srv.Close)
	c, err := protocol.Models{}.New(t.Context(), domain.FormatGoogle, app.ModelConfig{Upstream: "gemini-3.8-flash", BaseURL: srv.URL},
		srv.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := c.WithTools([]*schema.ToolInfo{weatherTool})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			opts := []einomodel.Option{einomodel.WithTemperature(float32(i))}
			var err error
			if i%2 == 0 {
				_, err = bound.Generate(context.Background(), hi(), opts...)
			} else if sr, serr := bound.Stream(context.Background(), hi(), opts...); serr != nil {
				err = serr
			} else {
				_, err = concat(sr)
			}
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	seen := map[float64]bool{}
	for _, b := range bodies {
		var body struct {
			GenerationConfig struct{ Temperature float64 } `json:"generationConfig"`
		}
		if err := json.Unmarshal(b, &body); err != nil || strings.Count(string(b), `"functionDeclarations"`) != 1 {
			t.Fatalf("request %s: %v", b, err)
		}
		seen[body.GenerationConfig.Temperature] = true
	}
	if len(bodies) != 8 || len(seen) != 8 {
		t.Fatalf("%d requests, temperatures %v", len(bodies), seen)
	}
}
