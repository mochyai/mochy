package protocol_test

import (
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// Old TestOpenRouterAdapter_ReasoningPerLevel: OpenRouter is sent the
// family's level as reasoning.effort with a detailed summary (it maps an
// effort a model lacks itself), off as enabled false; a family that only
// switches is switched on; a model of no family is sent no reasoning. The
// "vendor/" prefix of its ids is not the name.
func TestOpenRouterReasoningPerLevel(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		model                    string
		level                    kernel.ThinkingLevel
		effort, summary, enabled any
	}{
		{"openai/gpt-4o", "", nil, nil, nil},
		{"openai/gpt-4o", kernel.ThinkingOff, nil, nil, nil},
		{"openai/gpt-4o", kernel.ThinkingMedium, nil, nil, nil},
		{"anthropic/claude-haiku-5-5", "", nil, nil, nil},
		{"anthropic/claude-haiku-5-5", kernel.ThinkingOff, nil, nil, false},
		{"anthropic/claude-haiku-5-5", kernel.ThinkingMax, "max", "detailed", nil},
		{"anthropic/claude-opus-5-5", kernel.ThinkingOff, "low", "detailed", nil},
		{"openai/gpt-6-luna", kernel.ThinkingMax, "max", "detailed", nil},
		{"deepseek/deepseek-v4-pro", kernel.ThinkingMedium, "high", "detailed", nil},
		{"google/gemini-4-argon:free", kernel.ThinkingMax, "high", "detailed", nil},
		{"qwen/qwen3.8-max", kernel.ThinkingLow, nil, "detailed", true},
		{"qwen/qwen3.8-max", kernel.ThinkingOff, nil, nil, false},
	} {
		t.Run(c.model+"/"+string(c.level), func(t *testing.T) {
			body := chatBody(t, domain.FormatOpenRouter, c.model, c.level, false, nil)
			check(t, body, []field{{[]string{"reasoning", "effort"}, c.effort},
				{[]string{"reasoning", "summary"}, c.summary}, {[]string{"reasoning", "enabled"}, c.enabled},
				{[]string{"reasoning_effort"}, nil}})
		})
	}
}

// Old TestUserLadderEncodingPerProtocol, OpenRouter rows: on a user's
// ladder every word but off is the effort; off is enabled false.
func TestOpenRouterUserLadder(t *testing.T) {
	t.Parallel()
	check(t, chatBody(t, domain.FormatOpenRouter, "acme/my-model", kernel.ThinkingLow, true, nil),
		[]field{{[]string{"reasoning", "effort"}, "low"}, {[]string{"reasoning", "enabled"}, nil}})
	check(t, chatBody(t, domain.FormatOpenRouter, "acme/my-model", kernel.ThinkingOff, true, nil),
		[]field{{[]string{"reasoning", "enabled"}, false}, {[]string{"reasoning", "effort"}, nil}})
}

// An OpenRouter channel sends Chat Completions to its base URL with the
// key as a bearer token. Its model list is read by model/data/probe.
func TestOpenRouterRequestShape(t *testing.T) {
	t.Parallel()
	srv := fakeoai.New(t, fakeoai.Text("ok"))
	a := newFormatAttempt(t, srv, newUpstream(srv), domain.FormatOpenRouter, app.ModelConfig{Upstream: "openai/gpt-6-luna"})
	msg, err := a.client.Generate(t.Context(), history())
	if err != nil || msg.Content != "ok" {
		t.Fatalf("generate: %v %v", msg, err)
	}
	r := srv.Requests()[0]
	if r.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+realKey {
		t.Fatalf("request %s %v", r.Path, r.Header)
	}
}
