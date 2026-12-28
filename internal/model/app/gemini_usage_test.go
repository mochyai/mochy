package app_test

import (
	"context"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	egressdata "github.com/mochyai/mochy/internal/egress/data"
	"github.com/mochyai/mochy/internal/egress/direct"
	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	"github.com/mochyai/mochy/internal/model/domain"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

// A Gemini stream whose final STOP chunk revises thoughts and total down
// settles on the final snapshot rather than the earlier peak; a stream cut
// before that final chunk still settles on the last reported snapshot.
func TestGeminiStreamFallingUsage(t *testing.T) {
	t.Parallel()
	ev := func(body string) string { return "data: " + body + "\n\n" }
	preFinal := strings.Join([]string{
		ev(`{"candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"plan"}]}}],"usageMetadata":{"promptTokenCount":8,"totalTokenCount":8}}`),
		ev(`{"candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"step"}]}}],"usageMetadata":{"promptTokenCount":8,"totalTokenCount":8}}`),
		ev(`{"candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"more"}]}}],"usageMetadata":{"promptTokenCount":8,"totalTokenCount":8}}`),
		ev(`{"candidates":[{"content":{"role":"model","parts":[{"thought":true,"inlineData":{"mimeType":"image/jpeg","data":"/9j/AA=="}}]}}],"usageMetadata":{"promptTokenCount":8,"thoughtsTokenCount":1120,"totalTokenCount":1128}}`),
		ev(`{"candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"refine"}]}}],"usageMetadata":{"promptTokenCount":8,"thoughtsTokenCount":1120,"totalTokenCount":1128}}`),
		ev(`{"candidates":[{"content":{"role":"model","parts":[{"inlineData":{"mimeType":"image/jpeg","data":"/9j/AA=="},"thoughtSignature":"c2ln"}]}}],"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":321,"thoughtsTokenCount":1626,"totalTokenCount":1955}}`),
	}, "")
	finalEv := ev(`{"candidates":[{"content":{"role":"model","parts":[{"text":""}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":321,"thoughtsTokenCount":447,"totalTokenCount":776}}`)

	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		for _, tc := range []struct {
			name     string
			stream   string
			wantErr  bool
			wantLog  usagedomain.TokenUsage
			wantMeta *llm.TokenUsage
		}{
			{"final revision settles lower usage", preFinal + finalEv, false,
				usagedomain.TokenUsage{Known: true, Input: 8, Output: 768, Reasoning: 447},
				&llm.TokenUsage{PromptTokens: 8, CompletionTokens: 768, TotalTokens: 776,
					CompletionTokensDetails: llm.CompletionTokensDetails{ReasoningTokens: 447}}},
			{"cut before final revision settles last reported peak", preFinal, true,
				usagedomain.TokenUsage{Known: true, Input: 8, Output: 1947, Reasoning: 1626}, nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				up := &geminiUpstream{stream: tc.stream}
				srv := httptest.NewServer(up)
				t.Cleanup(srv.Close)
				router, usage, m := geminiRouter(t, e, srv.URL, "chat")
				spec := app.CallSpec{Owner: m.owner, Branch: "b", Run: "run", Root: "run", Purpose: "chat", Model: m.id,
					Lease: kernel.LeaseRef{Key: "branch:b", Gen: 1}}
				bound, err := router.Bind(t.Context(), spec)
				if err != nil {
					t.Fatal(err)
				}
				defer bound.Release()
				sr, err := bound.Model.Stream(t.Context(), []*llm.Message{llm.UserMessage("hi")})
				if err != nil {
					t.Fatal(err)
				}
				var chunks []*llm.Message
				var callErr error
				for {
					f, err := sr.Recv()
					if err != nil {
						if err != io.EOF {
							callErr = err
						}
						break
					}
					chunks = append(chunks, f)
				}
				sr.Close()
				if (callErr != nil) != tc.wantErr {
					t.Fatalf("err = %v, wantErr = %v", callErr, tc.wantErr)
				}
				if len(usage.finishes) != 1 {
					t.Fatalf("finishes = %+v, want 1", usage.finishes)
				}
				f := usage.finishes[0]
				if f.Usage != tc.wantLog || (f.Failure != nil) != tc.wantErr {
					t.Fatalf("settled %+v (failure %v), want %+v", f.Usage, f.Failure, tc.wantLog)
				}
				if tc.wantMeta != nil {
					msg, err := llm.ConcatMessages(chunks)
					if err != nil {
						t.Fatal(err)
					}
					if msg.ResponseMeta == nil || msg.ResponseMeta.Usage == nil || *msg.ResponseMeta.Usage != *tc.wantMeta {
						t.Fatalf("response usage = %+v, want %+v", msg.ResponseMeta, *tc.wantMeta)
					}
				}
			})
		}
	})
}

// geminiBilled is one Gemini reply's usage as reported: a prompt of 10, 3
// of it cached, a tool use prompt of 7, an answer of 3 and thoughts of 2,
// 22 in all.
const geminiBilled = `"usageMetadata":{"promptTokenCount":10,"cachedContentTokenCount":3,"toolUsePromptTokenCount":7,` +
	`"candidatesTokenCount":3,"thoughtsTokenCount":2,"totalTokenCount":22}`

// geminiUpstream answers a whole reply or a stream, as the request asks,
// with the bodies of mode, and counts the requests.
type geminiUpstream struct {
	mu       sync.Mutex
	requests int
	whole    string
	stream   string
	// hold keeps a stream open after its events until the client leaves.
	hold bool
}

func (u *geminiUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, err := io.Copy(io.Discard, r.Body); err != nil {
		return
	}
	u.mu.Lock()
	u.requests++
	u.mu.Unlock()
	if strings.Contains(r.URL.Path, ":streamGenerateContent") {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, u.stream)
		if u.hold {
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, u.whole)
}

// A Gemini reply is billed as reported, through the attempt: the input
// counts the tool use prompt, the output the thoughts once, and
// successive whole snapshots of a stream are not added up. Every entry
// (Generate, a stream, the simulated stream of a model that only
// generates, a search's stream) settles each request once, whether the
// reply passed, failed after it billed, or was cancelled after it arrived.
func TestGeminiUsageSettlesOnceAsBilled(t *testing.T) {
	t.Parallel()
	whole := `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}],` + geminiBilled + `}`
	broken := `{"candidates":[null],` + geminiBilled + `}`
	first := `{"usageMetadata":{"promptTokenCount":10,"cachedContentTokenCount":3,"toolUsePromptTokenCount":7,"totalTokenCount":17},` +
		`"candidates":[{"content":{"parts":[{"text":"o"}]}}]}`
	streamed := "data: " + first + "\n\ndata: " + `{"candidates":[{"content":{"parts":[{"text":"k"}]},"finishReason":"STOP"}],` +
		geminiBilled + "}\n\n"
	streamFails := "data: " + first + "\n\ndata: " + `{"error":{"code":500,"status":"INTERNAL"},` + geminiBilled + "}\n\n"
	want := usagedomain.TokenUsage{Known: true, Input: 17, CachedInput: 3, Output: 5, Reasoning: 2}
	entries := []struct {
		name, model string
		stream      bool
		search      bool
	}{
		{"generate", "chat", false, false},
		{"stream", "chat", true, false},
		{"simulated stream", "image", true, false},
		{"search stream", "chat", true, true},
	}
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		for _, entry := range entries {
			for _, outcome := range []string{"passed", "failed", "cancelled"} {
				t.Run(entry.name+"/"+outcome, func(t *testing.T) {
					up := &geminiUpstream{whole: whole, stream: streamed}
					switch outcome {
					case "failed":
						up.whole, up.stream = broken, streamFails
					case "cancelled":
						// A stream that has sent its whole reply is cancelled before it ends.
						up.hold = true
					}
					srv := httptest.NewServer(up)
					t.Cleanup(srv.Close)
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					var onBodyDone func()
					if outcome == "cancelled" && (!entry.stream || entry.model == "image" || entry.search) {
						// Cancel deterministically once the full non-streaming reply
						// body has been read, before attempt.generate checks endedBy.
						onBodyDone = cancel
					}
					router, usage, m := geminiRouterWithHook(t, e, srv.URL, entry.model, onBodyDone)
					spec := app.CallSpec{Owner: m.owner, Branch: "b", Run: "run", Root: "run", Purpose: "chat", Model: m.id,
						Lease: kernel.LeaseRef{Key: "branch:b", Gen: 1}}
					if entry.search {
						spec.Search = &app.SearchRequest{}
					}
					bound, err := router.Bind(ctx, spec)
					if err != nil {
						t.Fatal(err)
					}
					defer bound.Release()
					var callErr error
					if !entry.stream {
						_, callErr = bound.Model.Generate(ctx, []*llm.Message{llm.UserMessage("hi")})
					} else if sr, err := bound.Model.Stream(ctx, []*llm.Message{llm.UserMessage("hi")}); err != nil {
						callErr = err
					} else {
						for {
							f, err := sr.Recv()
							if err != nil {
								if err != io.EOF {
									callErr = err
								}
								break
							}
							if outcome == "cancelled" && f.Content == "k" {
								cancel()
							}
						}
						sr.Close()
					}
					if (outcome == "passed") != (callErr == nil) {
						t.Fatalf("err %v", callErr)
					}
					up.mu.Lock()
					sent := up.requests
					up.mu.Unlock()
					if sent == 0 || len(usage.finishes) != sent {
						t.Fatalf("%d requests, %d settled: %+v", sent, len(usage.finishes), usage.finishes)
					}
					for _, f := range usage.finishes {
						if f.Usage != want || (f.Failure == nil) != (outcome == "passed") {
							t.Fatalf("settled %+v (failure %+v), want %+v", f.Usage, f.Failure, want)
						}
					}
				})
			}
		}
	})
}

// geminiModel is the catalog model a test calls: its owner and id.
type geminiModel struct {
	owner kernel.OwnerID
	id    domain.ModelID
}

// geminiRouter is a real router over a deployment channel of the Gemini
// format at base, serving "chat" as gemini-3.8-flash and "image" as a model
// that only generates, with the settlements it records; key is the model
// an owner of its own calls.
type bodyDoneCancelSender struct {
	base   egress.Sender
	onDone func()
	once   sync.Once
}

func (s *bodyDoneCancelSender) Ready(ctx context.Context, t egress.Target) egress.Readiness {
	return s.base.Ready(ctx, t)
}

func (s *bodyDoneCancelSender) Send(ctx context.Context, t egress.Target, r egress.Request) (*egress.Response, error) {
	resp, err := s.base.Send(ctx, t, r)
	if err != nil || resp == nil || resp.Body == nil || s.onDone == nil {
		return resp, err
	}
	inner := resp.Body
	resp.Body = iter.Seq2[[]byte, error](func(yield func([]byte, error) bool) {
		for chunk, berr := range inner {
			if berr != nil {
				yield(nil, berr)
				return
			}
			if !yield(chunk, nil) {
				return
			}
		}
		s.once.Do(s.onDone)
	})
	return resp, nil
}

func geminiRouter(t *testing.T, e *compatEnv, base, key string) (*app.Router, *canaryUsage, geminiModel) {
	t.Helper()
	return geminiRouterWithHook(t, e, base, key, nil)
}

func geminiRouterWithHook(t *testing.T, e *compatEnv, base, key string, onBodyDone func()) (*app.Router, *canaryUsage, geminiModel) {
	t.Helper()
	system, err := app.NewSystemChannels([]app.SystemChannel{{ID: "g", Name: "Gemini", Format: domain.FormatGoogle, BaseURL: base,
		Key: kernel.NewSecret("sk-g"), Models: []app.SystemListing{{Model: "chat", Upstream: "gemini-3.8-flash"},
			{Model: "image", Upstream: "gemini-nano-banana-2.1"}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	usage := &canaryUsage{}
	var router *app.Router
	if onBodyDone == nil {
		router = e.realRouter(t, modelsql.NewRoutes(e.db), app.UsageLog{Begin: e.usage, Finish: usage},
			app.NewCredentials(e.sealer, nil, system, e.sealer), app.WithSystem(system))
	} else {
		tr := egressdata.New()
		t.Cleanup(tr.CloseIdleConnections)
		sender := &bodyDoneCancelSender{base: direct.New(tr, egressdomain.NetPolicy{}), onDone: onBodyDone}
		routes := modelsql.NewRoutes(e.db)
		router = app.NewRouter(routes, routes, sender, protocol.Models{},
			app.NewCredentials(e.sealer, nil, system, e.sealer), e.images,
			app.UsageLog{Begin: e.usage, Finish: usage}, true,
			app.WithClock(wallclock.Clock{}), app.WithBackoff(func(int) time.Duration { return 0 }), app.WithSystem(system))
	}
	owner := newOwner()
	m, err := e.catalog.CreateModel(t.Context(), app.CreateModelInput{Scope: domain.OwnerScope(owner), Key: key, Name: key})
	if err != nil {
		t.Fatal(err)
	}
	return router, usage, geminiModel{owner: owner, id: m.ID}
}
