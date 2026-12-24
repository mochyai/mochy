package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

type scriptedChats struct {
	mu       sync.Mutex
	onStream func(ctx context.Context, cfg ModelConfig) (*schema.StreamReader[*schema.Message], error)
	onGen    func(ctx context.Context, cfg ModelConfig) (*schema.Message, error)
	calls    []string
}

func (s *scriptedChats) New(_ context.Context, _ domain.Format, cfg ModelConfig, rt http.RoundTripper) (einomodel.ToolCallingChatModel, error) {
	return &scriptedClient{s: s, cfg: cfg, rt: rt}, nil
}

func (s *scriptedChats) Slot(_ domain.Format, loc egress.Location) (egress.AuthSlot, http.Header) {
	return egress.AuthSlot{Header: "Authorization", Prefix: "Bearer "}, http.Header{"X-Loc": {string(loc)}}
}

type scriptedClient struct {
	s   *scriptedChats
	cfg ModelConfig
	rt  http.RoundTripper
}

func (c *scriptedClient) WithTools(_ []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return c, nil
}

func (c *scriptedClient) markSent(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.BaseURL+"/chat", strings.NewReader("{}"))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+egress.PlaceholderKey)
	resp, err := c.rt.RoundTrip(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func (c *scriptedClient) Generate(ctx context.Context, _ []*schema.Message, _ ...einomodel.Option) (*schema.Message, error) {
	if err := c.markSent(ctx); err != nil {
		return nil, err
	}
	c.s.mu.Lock()
	c.s.calls = append(c.s.calls, c.cfg.Origin)
	fn := c.s.onGen
	c.s.mu.Unlock()
	if fn == nil {
		return &schema.Message{Role: schema.Assistant, Content: "ok"}, nil
	}
	return fn(ctx, c.cfg)
}

func (c *scriptedClient) Stream(ctx context.Context, _ []*schema.Message, _ ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	if err := c.markSent(ctx); err != nil {
		return nil, err
	}
	c.s.mu.Lock()
	c.s.calls = append(c.s.calls, c.cfg.Origin)
	fn := c.s.onStream
	c.s.mu.Unlock()
	if fn == nil {
		r, w := schema.Pipe[*schema.Message](1)
		w.Send(&schema.Message{Role: schema.Assistant, Content: "ok"}, nil)
		w.Close()
		return r, nil
	}
	return fn(ctx, c.cfg)
}

func sampleSplit() *StreamSplit {
	return &StreamSplit{
		Keep: &schema.Message{
			Role:    schema.Assistant,
			Content: "prefix",
			ToolCalls: []schema.ToolCall{
				{ID: "c0", Function: schema.FunctionCall{Name: "Read", Arguments: `{"path":"a"}`}},
			},
		},
		Remnant: &schema.Message{
			Role: schema.Assistant,
			ToolCalls: []schema.ToolCall{
				{ID: "c1", Function: schema.FunctionCall{Name: "Write", Arguments: `{"path":`}},
			},
		},
	}
}

func TestSalvageIdleTimeoutDrainsSplitAndAttachesUsage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		sendExtraFrame *schema.Message
		wantSalvage    bool
	}{
		{
			name: "coincides with usage frame salvages with billable usage",
			sendExtraFrame: &schema.Message{
				Role:         schema.Assistant,
				ResponseMeta: &schema.ResponseMeta{Usage: &schema.TokenUsage{PromptTokens: 40, CompletionTokens: 12, TotalTokens: 52}},
			},
			wantSalvage: true,
		},
		{
			name: "coincides with unbroadcast output frame vetoes salvage",
			sendExtraFrame: &schema.Message{
				Role:    schema.Assistant,
				Content: "unbroadcast-tail",
			},
			wantSalvage: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newBindEnv(t, "a", "b")
				keepPtr := sampleSplit()
				sc := &scriptedChats{
					onStream: func(ctx context.Context, _ ModelConfig) (*schema.StreamReader[*schema.Message], error) {
						r, w := schema.Pipe[*schema.Message](4)
						go func() {
							defer w.Close()
							w.Send(&schema.Message{
								Role:    schema.Assistant,
								Content: "prefix",
								ResponseMeta: &schema.ResponseMeta{
									Usage: &schema.TokenUsage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
								},
							}, nil)
							<-ctx.Done()
							// Simulate transport abort flushing a late frame + abort StreamSplit.
							if tc.sendExtraFrame != nil {
								w.Send(tc.sendExtraFrame, nil)
							}
							w.Send(&schema.Message{
								Role:  schema.Assistant,
								Extra: map[string]any{StreamSplitKey: keepPtr},
							}, nil)
							w.Send(nil, ctx.Err())
						}()
						return r, nil
					},
				}
				p := domain.DefaultRetryPolicy()
				p.FirstFrameTimeout = time.Second
				p.IdleTimeout = 200 * time.Millisecond
				e.router = NewRouter(e.routes, e.states, e.sender, sc, e.creds, e.images, e.usage.log(), true,
					noBackoff, WithRetryPolicy(p))
				e.spec.AllowSalvage = true
				e.spec.Notices = new(noticeLog)

				bound, err := e.router.Bind(t.Context(), e.spec)
				if err != nil {
					t.Fatal(err)
				}
				sr, err := bound.Model.Stream(t.Context(), []*schema.Message{schema.UserMessage("hi")})
				if err != nil {
					t.Fatal(err)
				}
				var streamErr error
				for {
					msg, rerr := sr.Recv()
					if msg != nil {
						if _, leaked := msg.Extra[StreamSplitKey]; leaked {
							t.Fatalf("StreamSplitKey leaked onto consumer chunk")
						}
					}
					if rerr == io.EOF {
						break
					}
					if rerr != nil {
						streamErr = rerr
						break
					}
				}
				sr.Close()
				if streamErr == nil {
					t.Fatal("expected idle timeout error")
				}
				var ce *CallError
				if !errors.As(streamErr, &ce) || ce.Class != domain.FailUnavailable || !isAttemptTimeout(streamErr) {
					t.Fatalf("streamErr = %v, want attempt timeout (FailUnavailable)", streamErr)
				}
				sal := bound.TakeSalvage()
				if !tc.wantSalvage {
					if sal != nil {
						t.Fatalf("unbroadcast output frame on timeout must veto salvage, got %+v", sal)
					}
					if !e.usage.paired() || len(e.usage.failedUsage) != 1 {
						t.Fatalf("expected usage logged once as failed, got paired=%v failed=%d", e.usage.paired(), len(e.usage.failedUsage))
					}
					return
				}
				if sal == nil || sal.Split == nil || sal.Split.Keep == nil {
					t.Fatalf("expected non-nil salvage after idle timeout drain")
				}
				if sal.Split.Keep == keepPtr.Keep {
					t.Fatalf("expected immutable Keep clone when attaching usage")
				}
				if sal.Split.Keep.ResponseMeta == nil || sal.Split.Keep.ResponseMeta.Usage == nil {
					t.Fatalf("expected billable usage attached to salvaged Keep")
				}
				if sal.Split.Keep.ResponseMeta.Usage.CompletionTokens != 12 {
					t.Fatalf("Keep usage CompletionTokens = %d, want 12", sal.Split.Keep.ResponseMeta.Usage.CompletionTokens)
				}
				if !e.usage.paired() || len(e.usage.failedUsage) != 1 {
					t.Fatalf("expected usage paired & logged once as failed, got paired=%v failed=%d", e.usage.paired(), len(e.usage.failedUsage))
				}
				if sal.NextRoute == nil || sal.NextRoute.Calls != 1 {
					t.Fatalf("expected NextRoute.Calls=1 on Retry salvage, got %+v", sal.NextRoute)
				}
			})
		})
	}
}

func TestSalvageManualSkipOverridesLengthAndAbort(t *testing.T) {
	t.Parallel()
	t.Run("Stream length EOF with pending manual skip switches channel and does not salvage", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.routes.manual = false
			startedA := make(chan struct{})
			releaseA := make(chan struct{})
			sc := &scriptedChats{
				onStream: func(_ context.Context, cfg ModelConfig) (*schema.StreamReader[*schema.Message], error) {
					r, w := schema.Pipe[*schema.Message](4)
					if strings.HasPrefix(cfg.Origin, "a/") {
						go func() {
							defer w.Close()
							w.Send(&schema.Message{Role: schema.Assistant, Content: "partial"}, nil)
							close(startedA)
							<-releaseA
							// Emit a length finish + StreamSplit right at EOF despite skip having fired.
							w.Send(&schema.Message{
								Role:         schema.Assistant,
								ResponseMeta: &schema.ResponseMeta{FinishReason: "length"},
								Extra:        map[string]any{StreamSplitKey: sampleSplit()},
							}, nil)
						}()
						return r, nil
					}
					go func() {
						defer w.Close()
						w.Send(&schema.Message{Role: schema.Assistant, Content: "from-b"}, nil)
					}()
					return r, nil
				},
			}
			e.router = NewRouter(e.routes, e.states, e.sender, sc, e.creds, e.images, e.usage.log(), true, noBackoff)
			e.spec.AllowSalvage = true
			e.spec.Notices = new(noticeLog)

			bound, err := e.router.Bind(t.Context(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			sr, err := bound.Model.Stream(t.Context(), []*schema.Message{schema.UserMessage("hi")})
			if err != nil {
				t.Fatal(err)
			}
			<-startedA
			if err := e.router.SwitchNow(t.Context(), owner, e.spec.Branch, e.spec.Model, "", ""); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			close(releaseA)

			var gotErr error
			for {
				_, rerr := sr.Recv()
				if rerr == io.EOF {
					break
				}
				if rerr != nil {
					gotErr = rerr
					break
				}
			}
			sr.Close()
			if gotErr == nil {
				t.Fatal("expected skip error instead of clean length EOF")
			}
			if bound.TakeSalvage() != nil {
				t.Fatal("manual skip must not salvage")
			}
			// Next call must land on channel b.
			sr2, err := bound.Model.Stream(t.Context(), []*schema.Message{schema.UserMessage("hi")})
			if err != nil {
				t.Fatal(err)
			}
			var text string
			for {
				m, rerr := sr2.Recv()
				if m != nil {
					text += m.Content
				}
				if rerr == io.EOF {
					break
				}
				if rerr != nil {
					t.Fatal(rerr)
				}
			}
			sr2.Close()
			if text != "from-b" {
				t.Fatalf("second stream = %q, want from-b", text)
			}
		})
	})

	t.Run("Generate length with pending manual skip switches channel and does not salvage", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			startedA := make(chan struct{})
			releaseA := make(chan struct{})
			sc := &scriptedChats{
				onGen: func(_ context.Context, cfg ModelConfig) (*schema.Message, error) {
					if strings.HasPrefix(cfg.Origin, "a/") {
						close(startedA)
						<-releaseA
						return &schema.Message{
							Role:         schema.Assistant,
							Content:      "partial",
							ResponseMeta: &schema.ResponseMeta{FinishReason: "length"},
							Extra:        map[string]any{StreamSplitKey: sampleSplit()},
						}, nil
					}
					return &schema.Message{Role: schema.Assistant, Content: "from-b"}, nil
				},
			}
			e.router = NewRouter(e.routes, e.states, e.sender, sc, e.creds, e.images, e.usage.log(), true, noBackoff)
			e.spec.AllowSalvage = true
			e.spec.Notices = new(noticeLog)

			bound, err := e.router.Bind(t.Context(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			errCh := make(chan error, 1)
			go func() {
				_, gerr := bound.Model.Generate(t.Context(), []*schema.Message{schema.UserMessage("hi")})
				errCh <- gerr
			}()
			<-startedA
			if err := e.router.SwitchNow(t.Context(), owner, e.spec.Branch, e.spec.Model, "", ""); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			close(releaseA)
			if gerr := <-errCh; gerr == nil {
				t.Fatal("expected skip error on first Generate")
			}
			if bound.TakeSalvage() != nil {
				t.Fatal("manual skip on Generate must not salvage")
			}
			// Next attempt must land on channel b.
			m, err := bound.Model.Generate(t.Context(), []*schema.Message{schema.UserMessage("hi")})
			if err != nil {
				t.Fatalf("second Generate failed: %v", err)
			}
			if m == nil || m.Content != "from-b" {
				t.Fatalf("second Generate reply = %+v, want from-b", m)
			}
		})
	})
}

func TestSalvageBoundariesAndNonSalvageableCases(t *testing.T) {
	t.Parallel()
	t.Run("AllowSalvage=false never salvages", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		sc := &scriptedChats{
			onStream: func(_ context.Context, _ ModelConfig) (*schema.StreamReader[*schema.Message], error) {
				r, w := schema.Pipe[*schema.Message](2)
				w.Send(&schema.Message{Role: schema.Assistant, Content: "x", Extra: map[string]any{StreamSplitKey: sampleSplit()}}, nil)
				w.Send(nil, errors.New("connection reset by peer"))
				w.Close()
				return r, nil
			},
		}
		e.router = NewRouter(e.routes, e.states, e.sender, sc, e.creds, e.images, e.usage.log(), true, noBackoff)
		e.spec.AllowSalvage = false
		e.spec.Notices = new(noticeLog)
		bound, err := e.router.Bind(t.Context(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		sr, err := bound.Model.Stream(t.Context(), []*schema.Message{schema.UserMessage("hi")})
		if err != nil {
			t.Fatal(err)
		}
		for {
			if _, rerr := sr.Recv(); rerr != nil {
				break
			}
		}
		sr.Close()
		if bound.TakeSalvage() != nil {
			t.Fatal("AllowSalvage=false must never salvage")
		}
	})

	t.Run("domain.End error never salvages", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		sc := &scriptedChats{
			onStream: func(_ context.Context, _ ModelConfig) (*schema.StreamReader[*schema.Message], error) {
				r, w := schema.Pipe[*schema.Message](2)
				w.Send(&schema.Message{Role: schema.Assistant, Content: "x", Extra: map[string]any{StreamSplitKey: sampleSplit()}}, nil)
				w.Send(nil, errors.New("context_length_exceeded: maximum context length exceeded"))
				w.Close()
				return r, nil
			},
		}
		e.router = NewRouter(e.routes, e.states, e.sender, sc, e.creds, e.images, e.usage.log(), true, noBackoff)
		e.spec.AllowSalvage = true
		e.spec.Notices = new(noticeLog)
		bound, err := e.router.Bind(t.Context(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		sr, err := bound.Model.Stream(t.Context(), []*schema.Message{schema.UserMessage("hi")})
		if err != nil {
			t.Fatal(err)
		}
		for {
			if _, rerr := sr.Recv(); rerr != nil {
				break
			}
		}
		sr.Close()
		if bound.TakeSalvage() != nil {
			t.Fatal("context overflow (domain.End) must never salvage")
		}
	})

	t.Run("cross-attempt open clears stale salvage", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		callNum := 0
		sc := &scriptedChats{
			onStream: func(_ context.Context, _ ModelConfig) (*schema.StreamReader[*schema.Message], error) {
				callNum++
				r, w := schema.Pipe[*schema.Message](2)
				if callNum == 1 {
					w.Send(&schema.Message{
						Role:         schema.Assistant,
						Content:      "p",
						ResponseMeta: &schema.ResponseMeta{FinishReason: "length"},
						Extra:        map[string]any{StreamSplitKey: sampleSplit()},
					}, nil)
				} else {
					w.Send(&schema.Message{Role: schema.Assistant, Content: "clean"}, nil)
				}
				w.Close()
				return r, nil
			},
		}
		e.router = NewRouter(e.routes, e.states, e.sender, sc, e.creds, e.images, e.usage.log(), true, noBackoff)
		e.spec.AllowSalvage = true
		e.spec.Notices = new(noticeLog)
		bound, err := e.router.Bind(t.Context(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		sr1, err := bound.Model.Stream(t.Context(), []*schema.Message{schema.UserMessage("hi")})
		if err != nil {
			t.Fatal(err)
		}
		for {
			if _, rerr := sr1.Recv(); rerr != nil {
				break
			}
		}
		sr1.Close()
		// Second call opens fresh attempt -> must clear stale salvage.
		sr2, err := bound.Model.Stream(t.Context(), []*schema.Message{schema.UserMessage("hi")})
		if err != nil {
			t.Fatal(err)
		}
		for {
			if _, rerr := sr2.Recv(); rerr != nil {
				break
			}
		}
		sr2.Close()
		if bound.TakeSalvage() != nil {
			t.Fatal("new attempt must clear stale salvage")
		}
	})
}

func TestSalvageCallsPersistenceAndStopRoundTrip(t *testing.T) {
	t.Parallel()
	t.Run("Calls restores only for same Run, cleared via TakeRouteClear or length Keep, 0 extra writes on normal success", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		p := domain.DefaultRetryPolicy()
		p.MaxRetries = 2
		callNum := 0
		sc := &scriptedChats{
			onStream: func(_ context.Context, _ ModelConfig) (*schema.StreamReader[*schema.Message], error) {
				callNum++
				r, w := schema.Pipe[*schema.Message](2)
				switch callNum {
				case 1:
					// Retryable mid-stream cut with split -> salvage Retry, Calls=1.
					w.Send(&schema.Message{Role: schema.Assistant, Content: "p1", Extra: map[string]any{StreamSplitKey: sampleSplit()}}, nil)
					w.Send(nil, errors.New("connection reset by peer"))
				case 2, 3:
					// Cross-run & same-run clean successes.
					w.Send(&schema.Message{Role: schema.Assistant, Content: "ok"}, nil)
				case 4:
					// Length finish while persisted Calls>0 -> TakeSalvage.NextRoute consumes pendingRouteClear with Calls=0.
					w.Send(&schema.Message{
						Role:         schema.Assistant,
						Content:      "p3",
						ResponseMeta: &schema.ResponseMeta{FinishReason: "length"},
						Extra:        map[string]any{StreamSplitKey: sampleSplit()},
					}, nil)
				}
				w.Close()
				return r, nil
			},
		}
		e.router = NewRouter(e.routes, e.states, e.sender, sc, e.creds, e.images, e.usage.log(), true, noBackoff, WithRetryPolicy(p))
		e.spec.AllowSalvage = true
		e.spec.Notices = new(noticeLog)

		// Round 1: salvage Retry.
		b1, err := e.router.Bind(t.Context(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		sr1, err := b1.Model.Stream(t.Context(), []*schema.Message{schema.UserMessage("hi")})
		if err != nil {
			t.Fatal(err)
		}
		for {
			if _, rerr := sr1.Recv(); rerr != nil {
				break
			}
		}
		sr1.Close()
		sal1 := b1.TakeSalvage()
		if sal1 == nil || sal1.NextRoute == nil || sal1.NextRoute.Calls != 1 || sal1.NextRoute.Run != e.spec.Run {
			t.Fatalf("sal1.NextRoute = %+v, want Calls=1 Run=%s", sal1, e.spec.Run)
		}
		if err := e.router.SaveRouteIn(t.Context(), nil, owner, e.spec.Branch, *sal1.NextRoute); err != nil {
			t.Fatal(err)
		}

		// Bind under a DIFFERENT run and actually serve -> Calls must NOT restore, so TakeRouteClear stays nil.
		otherSpec := e.spec
		otherSpec.Run = "run-2"
		bOther, err := e.router.Bind(t.Context(), otherSpec)
		if err != nil {
			t.Fatal(err)
		}
		srOther, err := bOther.Model.Stream(t.Context(), []*schema.Message{schema.UserMessage("hi")})
		if err != nil {
			t.Fatal(err)
		}
		for {
			if _, rerr := srOther.Recv(); rerr != nil {
				break
			}
		}
		srOther.Close()
		if bOther.TakeRouteClear() != nil {
			t.Fatal("different Run must not inherit persisted Calls")
		}
		// Restore run-1's persisted Calls=1 before continuing same-run assertions.
		if err := e.router.SaveRouteIn(t.Context(), nil, owner, e.spec.Branch, *sal1.NextRoute); err != nil {
			t.Fatal(err)
		}
		savesBefore := e.states.saves

		// Bind under SAME run -> restores Calls=1, succeeds -> served() does NOT write SaveRoute directly; TakeRouteClear returns Calls=0.
		b2, err := e.router.Bind(t.Context(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		sr2, err := b2.Model.Stream(t.Context(), []*schema.Message{schema.UserMessage("hi")})
		if err != nil {
			t.Fatal(err)
		}
		for {
			if _, rerr := sr2.Recv(); rerr != nil {
				break
			}
		}
		sr2.Close()
		if e.states.saves != savesBefore {
			t.Fatalf("served() must not call SaveRoute directly when AllowSalvage=true; saves=%d want %d", e.states.saves, savesBefore)
		}
		clr := b2.TakeRouteClear()
		if clr == nil || clr.Calls != 0 {
			t.Fatalf("TakeRouteClear = %+v, want Calls=0", clr)
		}

		// Bind again under SAME run with Calls=1 still in fakeStates -> length Keep consumes pendingRouteClear in NextRoute.
		b3, err := e.router.Bind(t.Context(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		sr3, err := b3.Model.Stream(t.Context(), []*schema.Message{schema.UserMessage("hi")})
		if err != nil {
			t.Fatal(err)
		}
		for {
			if _, rerr := sr3.Recv(); rerr != nil {
				break
			}
		}
		sr3.Close()
		sal3 := b3.TakeSalvage()
		if sal3 == nil || sal3.NextRoute == nil || sal3.NextRoute.Calls != 0 {
			t.Fatalf("length Keep must consume pendingRouteClear with Calls=0, got %+v", sal3)
		}
		if b3.TakeRouteClear() != nil {
			t.Fatal("pendingRouteClear should already be consumed by length Keep")
		}
	})

	t.Run("compaction call does not inherit or wipe salvaged Calls", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		p := domain.DefaultRetryPolicy()
		p.MaxRetries = 1
		attempt := 0
		sc := &scriptedChats{
			onStream: func(_ context.Context, _ ModelConfig) (*schema.StreamReader[*schema.Message], error) {
				attempt++
				r, w := schema.Pipe[*schema.Message](2)
				switch attempt {
				case 1:
					// Salvage Retry persists Calls=1 (1 retry remaining for execution).
					w.Send(&schema.Message{Role: schema.Assistant, Content: "p1", Extra: map[string]any{StreamSplitKey: sampleSplit()}}, nil)
					w.Send(nil, errors.New("connection reset by peer"))
				case 2:
					// Compaction fails once -> must still retry on channel a (fresh budget, NOT exhausted!).
					w.Send(nil, errors.New("connection reset by peer"))
				default:
					// Compaction retry succeeds -> must preserve Calls=1 in model_routes!
					w.Send(&schema.Message{Role: schema.Assistant, Content: "summary"}, nil)
				}
				w.Close()
				return r, nil
			},
		}
		e.router = NewRouter(e.routes, e.states, e.sender, sc, e.creds, e.images, e.usage.log(), true, noBackoff, WithRetryPolicy(p))
		e.spec.AllowSalvage = true
		e.spec.Notices = new(noticeLog)

		b1, err := e.router.Bind(t.Context(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		sr1, err := b1.Model.Stream(t.Context(), []*schema.Message{schema.UserMessage("hi")})
		if err != nil {
			t.Fatal(err)
		}
		for {
			if _, rerr := sr1.Recv(); rerr != nil {
				break
			}
		}
		sr1.Close()
		sal := b1.TakeSalvage()
		if sal == nil || sal.NextRoute == nil || sal.NextRoute.Calls != 1 {
			t.Fatalf("sal.NextRoute = %+v, want Calls=1", sal)
		}
		if err := e.router.SaveRouteIn(t.Context(), nil, owner, e.spec.Branch, *sal.NextRoute); err != nil {
			t.Fatal(err)
		}

		// Compaction call on same run (AllowSalvage=false): must NOT inherit Calls=1,
		// so a failure still retries on channel a, and succeeding must keep Calls=1 in DB!
		compSpec := e.spec
		compSpec.Purpose = "compaction"
		compSpec.AllowSalvage = false
		bc, err := e.router.Bind(t.Context(), compSpec)
		if err != nil {
			t.Fatal(err)
		}
		_, err = bc.Model.Stream(t.Context(), []*schema.Message{schema.UserMessage("compact")})
		if err == nil {
			t.Fatal("expected first compaction attempt to fail")
		}
		if !bc.Failover.ShouldFailover(t.Context(), nil, err) {
			t.Fatal("compaction should have fresh retry budget instead of inheriting salvaged Calls")
		}
		nextM, _, err := bc.Failover.GetFailoverModel(t.Context(), nil)
		if err != nil {
			t.Fatalf("GetFailoverModel: %v", err)
		}
		srC2, err := nextM.Stream(t.Context(), []*schema.Message{schema.UserMessage("compact")})
		if err != nil {
			t.Fatal(err)
		}
		for {
			if _, rerr := srC2.Recv(); rerr != nil {
				break
			}
		}
		srC2.Close()
		if saved := e.states.route(e.spec.Branch); saved == nil || saved.Calls != 1 {
			t.Fatalf("compaction wiped salvaged Calls in model_routes: %+v", saved)
		}
	})

	t.Run("deferred channel RouteStop round-trips through PendingStop and Bind with identical CallError", func(t *testing.T) {
		e := newBindEnv(t, "a")
		p := domain.DefaultRetryPolicy()
		p.MaxRetries = 0
		sc := &scriptedChats{
			onStream: func(_ context.Context, _ ModelConfig) (*schema.StreamReader[*schema.Message], error) {
				r, w := schema.Pipe[*schema.Message](2)
				w.Send(&schema.Message{Role: schema.Assistant, Content: "p1", Extra: map[string]any{StreamSplitKey: sampleSplit()}}, nil)
				w.Send(nil, errors.New("connection reset by peer"))
				w.Close()
				return r, nil
			},
		}
		e.router = NewRouter(e.routes, e.states, e.sender, sc, e.creds, e.images, e.usage.log(), true, noBackoff, WithRetryPolicy(p))
		e.spec.AllowSalvage = true
		e.spec.Notices = new(noticeLog)

		b1, err := e.router.Bind(t.Context(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		sr, err := b1.Model.Stream(t.Context(), []*schema.Message{schema.UserMessage("hi")})
		if err != nil {
			t.Fatal(err)
		}
		for {
			if _, rerr := sr.Recv(); rerr != nil {
				break
			}
		}
		sr.Close()
		sal := b1.TakeSalvage()
		if sal == nil || sal.StopErr == nil || sal.NextRoute == nil || sal.NextRoute.Stopped == nil {
			t.Fatalf("expected 1c Stop salvage with StopErr and NextRoute.Stopped, got %+v", sal)
		}
		if err := e.router.SaveRouteIn(t.Context(), nil, owner, e.spec.Branch, *sal.NextRoute); err != nil {
			t.Fatal(err)
		}
		ps, err := e.router.PendingStop(t.Context(), owner, e.spec.Branch, e.spec.Run)
		if err != nil || ps == nil {
			t.Fatalf("PendingStop = %v, %v; want non-nil CallError", ps, err)
		}
		if ps.Class != sal.StopErr.Class || ps.Kind != sal.StopErr.Kind || ps.Error() != sal.StopErr.Error() || !ps.MidStream {
			t.Fatalf("PendingStop mismatch: got %+v (%q), want %+v (%q)", ps, ps.Error(), sal.StopErr, sal.StopErr.Error())
		}
		psOther, err := e.router.PendingStop(t.Context(), owner, e.spec.Branch, "other-run")
		if err != nil || psOther != nil {
			t.Fatalf("PendingStop for other run = %v, %v; want nil", psOther, err)
		}
		_, berr := e.router.Bind(t.Context(), e.spec)
		var ce *CallError
		if !errors.As(berr, &ce) || ce.Error() != sal.StopErr.Error() || ce.Kind != sal.StopErr.Kind {
			t.Fatalf("Bind on stopped run = %v, want %v", berr, sal.StopErr)
		}
	})

	t.Run("aggregate group Retry salvage preserves Inner.Calls", func(t *testing.T) {
		e := newBindEnv(t, "own")
		p := domain.DefaultRetryPolicy()
		p.MaxRetries = 2
		group := SystemChannel{ID: "public", Grant: new(100.0), Retry: &p, Models: []SystemListing{{Model: "m1", Upstream: "gpt-6.1-sol", Price: officialPrice}}}
		group.Sources = []SystemChannel{
			{ID: "c", Format: domain.FormatOpenAI, BaseURL: "https://c.test", Key: kernel.NewSecret("c"), Models: []SystemListing{{Model: "gpt-6.1-sol", Upstream: "private-c"}}},
		}
		sys, err := NewSystemChannels([]SystemChannel{group}, nil)
		if err != nil {
			t.Fatal(err)
		}
		sc := &scriptedChats{
			onStream: func(_ context.Context, _ ModelConfig) (*schema.StreamReader[*schema.Message], error) {
				r, w := schema.Pipe[*schema.Message](2)
				w.Send(&schema.Message{Role: schema.Assistant, Content: "p1", Extra: map[string]any{StreamSplitKey: sampleSplit()}}, nil)
				w.Send(nil, errors.New("connection reset by peer"))
				w.Close()
				return r, nil
			},
		}
		ledger := newFakeLedger()
		e.router = NewRouter(e.routes, e.states, e.sender, sc, e.creds, e.images, ledger.log(), true, WithSystem(sys), WithRetryPolicy(p), noBackoff)
		e.routes.order = []domain.ChannelID{"managed:public", "own"}
		e.spec.AllowSalvage = true
		e.spec.Notices = new(noticeLog)

		b, err := e.router.Bind(t.Context(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		sr, err := b.Model.Stream(t.Context(), []*schema.Message{schema.UserMessage("hi")})
		if err != nil {
			t.Fatal(err)
		}
		for {
			if _, rerr := sr.Recv(); rerr != nil {
				break
			}
		}
		sr.Close()
		sal := b.TakeSalvage()
		if sal == nil || sal.NextRoute == nil || sal.NextRoute.Inner == nil || sal.NextRoute.Inner.Calls != 1 {
			t.Fatalf("expected aggregate Inner.Calls=1 on Retry salvage, got %+v", sal)
		}
	})
}
