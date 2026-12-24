package protocol_test

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

func concat(sr *schema.StreamReader[*schema.Message]) (*schema.Message, error) {
	defer sr.Close()
	var (
		chunks   []*schema.Message
		usage    schema.TokenUsage
		reported bool
	)
	for {
		c, err := sr.Recv()
		if err == io.EOF {
			out, err := schema.ConcatMessages(chunks)
			if err == nil && reported && out != nil {
				if out.ResponseMeta == nil {
					out.ResponseMeta = &schema.ResponseMeta{}
				}
				u := usage
				out.ResponseMeta.Usage = &u
			}
			return out, err
		}
		if err != nil {
			return nil, err
		}
		if c != nil && c.ResponseMeta != nil && c.ResponseMeta.Usage != nil {
			app.MergeUsage(&usage, c.ResponseMeta.Usage)
			reported = true
		}
		chunks = append(chunks, c)
	}
}

func TestStreamToolCallsAndUsage(t *testing.T) {
	t.Parallel()
	srv := fakeoai.New(t, fakeoai.Reply{
		Reasoning: []string{"look ", "up"},
		Content:   []string{"Checking"},
		ToolCalls: []fakeoai.ToolCall{{ID: "call_9", Name: "get_weather", ArgPieces: []string{`{"ci`, `ty":"Paris"}`}}},
		Usage:     &fakeoai.Usage{PromptTokens: 11, CompletionTokens: 7, TotalTokens: 18, CachedTokens: 3, ReasoningTokens: 2},
	})
	a := newAttempt(t, srv, newUpstream(srv), app.ModelConfig{Origin: "ch-1/gpt-test"})
	c, err := a.client.WithTools([]*schema.ToolInfo{weatherTool})
	if err != nil {
		t.Fatal(err)
	}
	sr, err := c.Stream(context.Background(), history())
	if err != nil {
		t.Fatal(err)
	}
	m, err := concat(sr)
	if err != nil {
		t.Fatal(err)
	}
	if m.Content != "Checking" || m.ReasoningContent != "look up" {
		t.Fatalf("content %q reasoning %q", m.Content, m.ReasoningContent)
	}
	if len(m.ToolCalls) != 1 || m.ToolCalls[0].ID != "call_9" || m.ToolCalls[0].Function.Name != "get_weather" ||
		m.ToolCalls[0].Function.Arguments != `{"city":"Paris"}` {
		t.Fatalf("tool calls = %+v", m.ToolCalls)
	}
	u := m.ResponseMeta.Usage
	if u == nil || u.PromptTokens != 11 || u.CompletionTokens != 7 || u.PromptTokenDetails.CachedTokens != 3 ||
		u.CompletionTokensDetails.ReasoningTokens != 2 {
		t.Fatalf("usage = %+v", u)
	}
	if got := m.Extra["mochy.origin"]; got != "ch-1/gpt-test" {
		t.Fatalf("origin after concat = %v", got)
	}
	if !a.obs.Sent || a.obs.Status != 200 || a.obs.Err() != nil {
		t.Fatalf("observation = %+v", a.obs)
	}
}

func TestGenerateUsageAndOrigin(t *testing.T) {
	t.Parallel()
	srv := fakeoai.New(t, fakeoai.Reply{Content: []string{"fo", "ur"},
		Usage: &fakeoai.Usage{PromptTokens: 5, CompletionTokens: 1, TotalTokens: 6}})
	a := newAttempt(t, srv, newUpstream(srv), app.ModelConfig{Origin: "ch-1/gpt-test"})
	m, err := a.client.Generate(context.Background(), history())
	if err != nil {
		t.Fatal(err)
	}
	if m.Content != "four" || m.ResponseMeta.Usage.PromptTokens != 5 || m.Extra["mochy.origin"] != "ch-1/gpt-test" {
		t.Fatalf("message = %+v", m)
	}
}

// The SDK client only ever holds the placeholder; the real key appears only on
// the upstream request, in the slot's header, and never in the body.
func TestKeyOnlyAtEgress(t *testing.T) {
	t.Parallel()
	srv := fakeoai.New(t, fakeoai.Text("ok"))
	up := newUpstream(srv)
	a := newAttempt(t, srv, up, app.ModelConfig{})
	if _, err := a.client.Generate(context.Background(), history()); err != nil {
		t.Fatal(err)
	}
	if len(a.sdk.auth) != 1 || a.sdk.auth[0] != "Bearer "+egress.PlaceholderKey {
		t.Fatalf("SDK Authorization = %q", a.sdk.auth)
	}
	if h := up.sent[0].Header.Get("Authorization"); h != "" {
		t.Fatalf("egress request header kept SDK Authorization %q", h)
	}
	got := srv.Requests()[0]
	if got.Header.Get("Authorization") != "Bearer "+realKey {
		t.Fatalf("upstream Authorization = %q", got.Header.Get("Authorization"))
	}
	if strings.Contains(string(got.Body), realKey) || strings.Contains(string(got.Body), egress.PlaceholderKey) {
		t.Fatal("a key leaked into the request body")
	}
	if got.Path != "/v1/chat/completions" {
		t.Fatalf("path = %q", got.Path)
	}
}
