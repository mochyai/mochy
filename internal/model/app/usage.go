package app

import (
	"github.com/mochyai/mochy/internal/llm"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

// MergeUsage folds one stream frame's usage report into the call's, delegating
// to llm.MergeTokenUsage so usage snapshot merging has a single owner.
func MergeUsage(dst, src *llm.TokenUsage) {
	llm.MergeTokenUsage(dst, src)
}

// billable is u with the output a provider bills: reasoning included,
// counted once, so totals, costs and charges match the bill. Most
// upstreams count reasoning inside the output and report it again as a
// part of it; some (xAI's Chat Completions, relays that pass a native
// split through) report it beside the output, and their total then holds
// it on top of prompt plus output. Reasoning above the output, or a total
// that leaves room for it beyond prompt plus output, is the second kind,
// and is added to the output. A Chat Completions channel may front any
// upstream, so the numbers decide, not the format.
func billable(u llm.TokenUsage) llm.TokenUsage {
	p, c, r := u.PromptTokens, u.CompletionTokens, u.CompletionTokensDetails.ReasoningTokens
	if r > 0 && (r > c || u.TotalTokens >= p+c+r) {
		u.CompletionTokens = c + r
	}
	u.TotalTokens = max(u.TotalTokens, p+u.CompletionTokens)
	return u
}

// withoutUsage is m with its usage report removed. Forwarded frames carry
// none so mid-stream consumers never observe intermediate or unbilled
// estimates before billable runs; the merged billable value travels alone
// on the stream's last frame (see stream.go). m is upstream's and is not
// modified.
func withoutUsage(m *llm.Message) *llm.Message {
	if m == nil || m.ResponseMeta == nil || m.ResponseMeta.Usage == nil {
		return m
	}
	c, rm := *m, *m.ResponseMeta
	rm.Usage = nil
	c.ResponseMeta = &rm
	return &c
}

// billed is m with its usage report made billable; m is upstream's and
// is not modified.
func billed(m *llm.Message) *llm.Message {
	if m == nil || m.ResponseMeta == nil || m.ResponseMeta.Usage == nil {
		return m
	}
	c, rm := *m, *m.ResponseMeta
	u := billable(*rm.Usage)
	rm.Usage = &u
	c.ResponseMeta = &rm
	return &c
}

// usageFrame is the stream's last frame: the merged usage, nothing else.
func usageFrame(u llm.TokenUsage) *llm.Message {
	return &llm.Message{Role: llm.Assistant, ResponseMeta: &llm.ResponseMeta{Usage: &u}}
}

// usageFrom is the one mapping of a model token report to usage's counts;
// Known is left to the caller, who knows how the call ended.
func usageFrom(u *llm.TokenUsage) usagedomain.TokenUsage {
	if u == nil {
		return usagedomain.TokenUsage{}
	}
	return usagedomain.TokenUsage{Input: int64(u.PromptTokens), CachedInput: int64(u.PromptTokenDetails.CachedTokens),
		CacheWrite: int64(u.PromptTokenDetails.CacheWriteTokens), Output: int64(u.CompletionTokens),
		Reasoning: int64(u.CompletionTokensDetails.ReasoningTokens)}
}

// partialUsage maps the tokens a stream reported before failing or closing;
// without any usage frame u is zero and so is the result (Known false).
func partialUsage(u llm.TokenUsage) usagedomain.TokenUsage {
	if u == (llm.TokenUsage{}) {
		return usagedomain.TokenUsage{}
	}
	bu := billable(u)
	return usageFrom(&bu)
}
