package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/domain"
)

// fakeChats builds clients that speak a toy protocol over the given
// transport: the response body chunks are the output chunks.
type fakeChats struct {
	mu      sync.Mutex
	configs []ModelConfig
	inputs  [][]*llm.Message
	tools   int
	newErr  error
	// newFail fails building the client of the channels it names.
	newFail map[domain.ChannelID]error
	// frames are the usage reports a stream sends after the body, one
	// chunk each; Generate reports the last (3 in, 2 out without any).
	frames []*llm.TokenUsage
	// fit, when set, is the budget a client names, as OutputTooLong, when
	// the upstream answers 400 with textFitOutput.
	fit int
	// streamErr, when set, ends a stream after its body instead of the end.
	streamErr error
	// genErr, when set, is returned by Generate after the HTTP 2xx round-trip.
	genErr error
	// found, when set, is what a client asked to search reports on its
	// Generate reply. foundFor, when set, overrides found per attempt.
	found    *SearchFound
	foundFor func(ModelConfig) *SearchFound
	// generateErr, when set, is what Generate fails with after its
	// request, as a client whose reply failed after billing does.
	generateErr error
	// beforeErr, when set, runs just before Generate fails with generateErr.
	beforeErr func()
	// afterReply, when set, runs just before Generate returns its reply.
	afterReply func()
	// streamOpenErr, when set, is what Stream fails with after its
	// request and before any chunk, as a row that streams by generating
	// first does.
	streamOpenErr error
	// toolCalls, when set, are attached to assistant replies up to
	// toolCallLimit requests (all requests when toolCallLimit <= 0).
	toolCalls     []llm.ToolCall
	toolCallLimit int
}

func (f *fakeChats) New(_ context.Context, _ domain.Format, cfg ModelConfig, rt http.RoundTripper) (llm.ToolCallingChatModel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.newErr != nil {
		return nil, f.newErr
	}
	if err := f.newFail[domain.ChannelID(strings.SplitN(cfg.Origin, "/", 2)[0])]; err != nil {
		return nil, err
	}
	f.configs = append(f.configs, cfg)
	return &fakeClient{f: f, cfg: cfg, rt: rt}, nil
}

func (f *fakeChats) Slot(_ domain.Format, loc egress.Location) (egress.AuthSlot, http.Header) {
	return egress.AuthSlot{Header: "Authorization", Prefix: "Bearer "}, http.Header{"X-Loc": {string(loc)}}
}

type fakeClient struct {
	f     *fakeChats
	cfg   ModelConfig
	rt    http.RoundTripper
	tools []*llm.ToolInfo
}

func (c *fakeClient) WithTools(tools []*llm.ToolInfo) (llm.ToolCallingChatModel, error) {
	c.f.mu.Lock()
	c.f.tools++
	c.f.mu.Unlock()
	return &fakeClient{f: c.f, cfg: c.cfg, rt: c.rt, tools: tools}, nil
}

func (c *fakeClient) do(ctx context.Context, input []*llm.Message) (*http.Response, error) {
	c.f.mu.Lock()
	c.f.inputs = append(c.f.inputs, input)
	c.f.mu.Unlock()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.BaseURL+"/chat", strings.NewReader("{}"))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+egress.PlaceholderKey)
	// A row's SDK names itself; the channel's shared headers replace it.
	req.Header.Set("User-Agent", "fake-sdk/1.0")
	resp, err := c.rt.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		err := fmt.Errorf("upstream status %d: %s", resp.StatusCode, b)
		if c.f.fit > 0 && strings.Contains(string(b), textFitOutput) {
			return nil, &OutputTooLong{MaxOutput: c.f.fit, Err: err}
		}
		return nil, err
	}
	return resp, nil
}

func (c *fakeClient) activeToolCalls() []llm.ToolCall {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	if c.f.toolCallLimit > 0 && len(c.f.inputs) > c.f.toolCallLimit {
		return nil
	}
	return slices.Clone(c.f.toolCalls)
}

func (c *fakeClient) Generate(ctx context.Context, input []*llm.Message, _ ...llm.ModelOption) (*llm.Message, error) {
	resp, err := c.do(ctx, input)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if c.f.genErr != nil {
		return nil, c.f.genErr
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if c.f.generateErr != nil {
		if c.f.beforeErr != nil {
			c.f.beforeErr()
		}
		return nil, c.f.generateErr
	}
	u := &llm.TokenUsage{PromptTokens: 3, CompletionTokens: 2}
	if n := len(c.f.frames); n > 0 {
		u = c.f.frames[n-1]
	}
	out := &llm.Message{Role: llm.Assistant, Content: string(b), ToolCalls: c.activeToolCalls(), ResponseMeta: &llm.ResponseMeta{Usage: u}}
	if c.cfg.Search != nil {
		f := c.f.found
		if c.f.foundFor != nil {
			f = c.f.foundFor(c.cfg)
		}
		if f != nil {
			out.Extra = map[string]any{SearchFoundExtra: *f}
		}
	}
	if c.f.afterReply != nil {
		c.f.afterReply()
	}
	return out, nil
}

func (c *fakeClient) Stream(ctx context.Context, input []*llm.Message, _ ...llm.ModelOption) (
	*llm.StreamReader[*llm.Message], error) {
	resp, err := c.do(ctx, input)
	if err != nil {
		return nil, err
	}
	if c.f.streamOpenErr != nil {
		resp.Body.Close()
		return nil, c.f.streamOpenErr
	}
	out, w := llm.Pipe[*llm.Message](0)
	go func() {
		defer w.Close()
		defer resp.Body.Close()
		buf := make([]byte, 64)
		for {
			n, err := resp.Body.Read(buf)
			if n > 0 && w.Send(&llm.Message{Role: llm.Assistant, Content: string(buf[:n])}, nil) {
				return
			}
			if errors.Is(err, io.EOF) {
				if tc := c.activeToolCalls(); len(tc) > 0 {
					w.Send(&llm.Message{Role: llm.Assistant, ToolCalls: tc}, nil)
				}
				for _, u := range c.f.frames {
					w.Send(&llm.Message{Role: llm.Assistant, ResponseMeta: &llm.ResponseMeta{Usage: u}}, nil)
				}
				if c.f.streamErr != nil {
					w.Send(nil, c.f.streamErr)
				}
				return
			}
			if err != nil {
				w.Send(nil, err)
				return
			}
		}
	}()
	return out, nil
}
