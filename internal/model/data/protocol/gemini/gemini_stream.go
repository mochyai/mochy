package gemini

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/mochyai/mochy/internal/llm"
	"google.golang.org/genai"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/domain"
)

// geminiSearchKey is where a search reply keeps the web pages its
// grounding cites and its search query count; only geminiFound reads it
// (redundantExtras).
const geminiSearchKey = "gemini-search"

type geminiSearchPayload struct {
	pages           []genai.GroundingChunkWeb
	queries         int
	queriesExplicit bool
}

// geminiTop is a response object's top level, each field as raw JSON, so a
// field of a bad shape fails only where it is read and the usage beside it
// is still reported.
type geminiTop struct {
	Candidates     json.RawMessage `json:"candidates"`
	UsageMetadata  json.RawMessage `json:"usageMetadata"`
	PromptFeedback json.RawMessage `json:"promptFeedback"`
}

// geminiCandidate is the first candidate, read only as deep as the row
// uses it: its parts raw, its grounding as the pages it cites.
type geminiCandidate struct {
	Content *struct {
		Parts []json.RawMessage `json:"parts"`
	} `json:"content"`
	FinishReason      genai.FinishReason `json:"finishReason"`
	GroundingMetadata *struct {
		WebSearchQueries []string `json:"webSearchQueries"`
		GroundingChunks  []*struct {
			Web *genai.GroundingChunkWeb `json:"web"`
		} `json:"groundingChunks"`
	} `json:"groundingMetadata"`
}

// geminiChunk is what one response object carries, a stream's chunk or a
// whole reply, read by one set of rules.
type geminiChunk struct {
	usage *llm.TokenUsage
	// candidate: the object had a first candidate.
	candidate          bool
	reasoning, content string
	// parts are the output parts, text and images; partSigs their
	// signatures, by index.
	parts       []llm.MessageOutputPart
	partSigs    [][]byte
	calls       []llm.ToolCall
	callSigs    map[string][]byte
	callSigList [][]byte
	// lastSig is the last signature on a part that is no call.
	lastSig         []byte
	finish          string
	pages           []genai.GroundingChunkWeb
	queries         int
	queriesExplicit bool
}

// readGeminiChunk reads one response object, in the order that keeps what
// it billed: its usage first, so an error beside it does not lose it; then
// an error in place of the object; then a prompt the upstream blocked;
// then the first candidate. calls numbers the reply's calls across its
// chunks.
func readGeminiChunk(data []byte, top *geminiTop, calls *int) (geminiChunk, error) {
	var c geminiChunk
	var err error
	if c.usage, err = geminiUsage(top.UsageMetadata); err != nil {
		return c, fmt.Errorf("%w: %s", err, codec.ReplyExcerpt(data))
	}
	if codec.ErrorShape(data) {
		return c, fmt.Errorf("protocol: gemini reply error: %s", bytes.TrimSpace(data))
	}
	var cands []json.RawMessage
	if raw := bytes.TrimSpace(top.Candidates); len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &cands); err != nil {
			return c, geminiBroken("candidates are not a list", data)
		}
	}
	if len(cands) == 0 {
		var fb struct {
			BlockReason genai.BlockedReason `json:"blockReason"`
		}
		if raw := bytes.TrimSpace(top.PromptFeedback); len(raw) > 0 && json.Unmarshal(raw, &fb) != nil {
			return c, geminiBroken("prompt feedback does not decode", data)
		}
		if fb.BlockReason != "" && fb.BlockReason != genai.BlockedReasonUnspecified {
			return c, &app.ProtocolError{Class: domain.FailContentFiltered,
				Message: fmt.Sprintf("protocol: gemini blocked the prompt (%s): %s", fb.BlockReason, codec.ReplyExcerpt(bytes.TrimSpace(data)))}
		}
		return c, nil
	}
	c.candidate = true
	var cand *geminiCandidate
	if err := json.Unmarshal(cands[0], &cand); err != nil {
		return c, geminiBroken("its first candidate does not decode", data)
	}
	if cand == nil {
		return c, geminiBroken("its first candidate is null", data)
	}
	if f := cand.FinishReason; f != "" && f != genai.FinishReasonUnspecified {
		c.finish = string(f)
	}
	if g := cand.GroundingMetadata; g != nil {
		if g.WebSearchQueries != nil {
			c.queriesExplicit = true
			c.queries = len(g.WebSearchQueries)
		}
		for _, ch := range g.GroundingChunks {
			if ch != nil && ch.Web != nil {
				c.pages = append(c.pages, *ch.Web)
			}
		}
	}
	if cand.Content != nil {
		for _, raw := range cand.Content.Parts {
			if err := c.part(raw, calls); err != nil {
				return c, fmt.Errorf("%w: %s", err, codec.ReplyExcerpt(data))
			}
		}
	}
	return c, nil
}

func geminiBroken(what string, data []byte) error {
	return fmt.Errorf("protocol: gemini reply broken, %s: %s", what, codec.ReplyExcerpt(data))
}

// geminiPart is a reply part, each field raw until the row reads it.
type geminiPart struct {
	Thought          json.RawMessage `json:"thought"`
	Text             json.RawMessage `json:"text"`
	ThoughtSignature json.RawMessage `json:"thoughtSignature"`
	FunctionCall     json.RawMessage `json:"functionCall"`
	InlineData       json.RawMessage `json:"inlineData"`
}

// part applies one part. A thought with an image is a draft the model
// drew before its answer: it is dropped with its other fields unread, its
// data and signature among them. A thought's text is reasoning, joined as
// it came; other text and images are output. A call is numbered across
// the reply and named afresh, since Gemini's own ids are optional and the
// requests send none.
func (c *geminiChunk) part(raw json.RawMessage, calls *int) error {
	if string(bytes.TrimSpace(raw)) == "null" {
		return fmt.Errorf("protocol: gemini reply broken, a part is null")
	}
	var p geminiPart
	if err := json.Unmarshal(raw, &p); err != nil {
		return fmt.Errorf("protocol: gemini reply part does not decode: %w", err)
	}
	var thought bool
	if err := partField(p.Thought, "thought", &thought); err != nil {
		return err
	}
	hasInline := len(p.InlineData) > 0 && string(p.InlineData) != "null"
	if thought && hasInline {
		return nil
	}
	// A signature must be standard base64, as it goes back.
	var sig []byte
	var text *string
	var call *struct {
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	}
	if err := partField(p.ThoughtSignature, "thoughtSignature", &sig); err != nil {
		return err
	}
	if err := partField(p.Text, "text", &text); err != nil {
		return err
	}
	if err := partField(p.FunctionCall, "functionCall", &call); err != nil {
		return err
	}
	if call != nil {
		args, err := geminiCallArgs(call.Args)
		if err != nil {
			return err
		}
		idx, id := *calls, kernel.NewUUID()
		*calls++
		c.calls = append(c.calls, llm.ToolCall{Index: &idx, ID: id, Function: llm.FunctionCall{Name: call.Name, Arguments: args}})
		c.callSigList = append(c.callSigList, nonEmpty(sig))
		if len(sig) > 0 {
			if c.callSigs == nil {
				c.callSigs = map[string][]byte{}
			}
			c.callSigs[id] = sig
		}
		return nil
	}
	if len(sig) > 0 {
		c.lastSig = sig
	}
	switch {
	case hasInline:
		return c.inline(p.InlineData, nonEmpty(sig))
	case thought:
		if text != nil {
			c.reasoning += *text
		}
	case text != nil && *text != "":
		c.content += *text
		c.parts = append(c.parts, llm.MessageOutputPart{Type: llm.ChatMessagePartTypeText, Text: *text})
		c.partSigs = append(c.partSigs, nonEmpty(sig))
	case text == nil && len(sig) == 0:
		slog.Warn("protocol: gemini skips a reply part of another kind", "fields", partFields(raw))
	}
	return nil
}

// partField decodes a part's field into v, when the part has it.
func partField(raw json.RawMessage, name string, v any) error {
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("protocol: gemini reply part's %s does not decode: %w", name, err)
	}
	return nil
}

// partFields are the field names of a part the row does not read, for the
// log.
func partFields(raw json.RawMessage) []string {
	var f map[string]json.RawMessage
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil
	}
	return slices.Sorted(maps.Keys(f))
}

// inline applies inline data: an image with its data is an output part,
// typed by its bytes; other media, or an image without data, is skipped.
func (c *geminiChunk) inline(raw json.RawMessage, sig []byte) error {
	var blob struct {
		MIMEType string          `json:"mimeType"`
		Data     json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &blob); err != nil {
		return fmt.Errorf("protocol: gemini reply inline data does not decode: %w", err)
	}
	if !strings.HasPrefix(blob.MIMEType, "image/") {
		slog.Warn("protocol: gemini skips reply inline data that is no image", "mime", blob.MIMEType)
		return nil
	}
	if len(blob.Data) == 0 || string(blob.Data) == "null" {
		slog.Warn("protocol: gemini skips a reply image without data", "mime", blob.MIMEType)
		return nil
	}
	var data []byte
	if err := json.Unmarshal(blob.Data, &data); err != nil {
		return fmt.Errorf("protocol: gemini reply image is not base64: %w", err)
	}
	// The bytes name the image's type: later layers store it under that
	// type, and a payload that is no image the server accepts fails the
	// reply.
	mime := kernel.SniffImage(data)
	if mime == "" {
		return &app.ProtocolError{Class: domain.FailUnavailable, Message: "upstream returned non-image payload"}
	}
	b64 := base64.StdEncoding.EncodeToString(data)
	c.parts = append(c.parts, llm.MessageOutputPart{Type: llm.ChatMessagePartTypeImageURL,
		Image: &llm.MessageOutputImage{MessagePartCommon: llm.MessagePartCommon{Base64Data: &b64, MIMEType: mime}}})
	c.partSigs = append(c.partSigs, sig)
	return nil
}

// geminiCallArgs is a call's args as its arguments: an object as the
// upstream wrote it, keys and numbers unchanged; none, or null, is an
// empty object. Any other shape fails the reply.
func geminiCallArgs(raw json.RawMessage) (string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return "{}", nil
	}
	if raw[0] != '{' {
		return "", fmt.Errorf("protocol: gemini call args are not an object")
	}
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		return "", fmt.Errorf("protocol: gemini call args: %w", err)
	}
	return out.String(), nil
}

// geminiUsage is a usage snapshot from its counts as raw JSON, nil without
// one. The prompt counts the tool use prompt (a search's results) too, and
// the output the thoughts, which Gemini reports beside it.
func geminiUsage(raw json.RawMessage) (*llm.TokenUsage, error) {
	if raw = bytes.TrimSpace(raw); len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var u struct {
		Prompt        json.RawMessage `json:"promptTokenCount"`
		Cached        json.RawMessage `json:"cachedContentTokenCount"`
		CacheWrite    json.RawMessage `json:"cacheWriteTokenCount"`
		CacheCreation json.RawMessage `json:"cacheCreationTokenCount"`
		Candidates    json.RawMessage `json:"candidatesTokenCount"`
		Thoughts      json.RawMessage `json:"thoughtsTokenCount"`
		ToolUse       json.RawMessage `json:"toolUsePromptTokenCount"`
		Total         json.RawMessage `json:"totalTokenCount"`
	}
	if err := json.Unmarshal(raw, &u); err != nil {
		return nil, fmt.Errorf("protocol: gemini usage does not decode: %w", err)
	}
	var c codec.UsageCounts
	thoughts := c.Count(string(u.Thoughts))
	cwRaw := bytes.TrimSpace(u.CacheWrite)
	if len(cwRaw) == 0 || string(cwRaw) == "null" {
		cwRaw = u.CacheCreation
	}
	out := &llm.TokenUsage{
		PromptTokens: c.Sum(c.Count(string(u.Prompt)), c.Count(string(u.ToolUse))),
		PromptTokenDetails: llm.PromptTokenDetails{
			CachedTokens:     c.Count(string(u.Cached)),
			CacheWriteTokens: c.Count(string(cwRaw)),
		},
		CompletionTokens:        c.Sum(c.Count(string(u.Candidates)), thoughts),
		TotalTokens:             c.Count(string(u.Total)),
		CompletionTokensDetails: llm.CompletionTokensDetails{ReasoningTokens: thoughts},
	}
	if err := c.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// geminiStream turns streamGenerateContent's chunks into message chunks:
// each chunk's usage alone, then its reasoning, text, images and calls,
// with the signatures of its calls. Of the signatures on no call, the
// first chunk that brings one keeps it (streamSig): chunks that each carry
// one cannot be joined. Every chunk is read to the end of the stream; the
// reply is whole there once a chunk gave a finish reason, which goes, with
// a search's pages, on the last chunk.
type geminiStream struct {
	emit            func(*llm.Message)
	searching       bool
	calls           int
	signed          bool
	finish          string
	filtered        bool
	filteredReason  string
	settled         bool
	pages           []genai.GroundingChunkWeb
	queries         int
	queriesExplicit bool
	split           geminiSplitState
}

func (s *geminiStream) handle(data []byte) (end bool, err error) {
	var top geminiTop
	data, _, skip, err := codec.StreamEvent("gemini", data, &top)
	if skip || err != nil {
		return false, err
	}
	c, err := readGeminiChunk(data, &top, &s.calls)
	if c.usage != nil {
		s.emit(&llm.Message{Role: llm.Assistant, ResponseMeta: &llm.ResponseMeta{Usage: c.usage}})
	}
	s.pages = append(s.pages, c.pages...)
	s.queries += c.queries
	if c.queriesExplicit {
		s.queriesExplicit = true
	}
	if err != nil {
		return false, err
	}
	s.split.observeChunk(c)
	out := &llm.Message{Role: llm.Assistant, ReasoningContent: c.reasoning, Content: c.content,
		AssistantGenMultiContent: c.parts, ToolCalls: c.calls}
	extra := map[string]any{}
	if len(c.callSigs) > 0 {
		extra[geminiCallSignatures] = c.callSigs
	}
	if sig := c.streamSig(); sig != nil && !s.signed {
		extra[geminiSignature], s.signed = sig, true
	}
	if len(extra) > 0 {
		out.Extra = extra
	}
	if out.ReasoningContent != "" || out.Content != "" || len(out.AssistantGenMultiContent) > 0 ||
		len(out.ToolCalls) > 0 || out.Extra != nil {
		s.emit(out)
	}
	if c.finish != "" {
		s.finish = c.finish
		if domain.ClassifyFinish(c.finish) == domain.FinishStoppedEarly && !s.filtered {
			s.filtered = true
			s.filteredReason = c.finish
		}
	}
	return false, nil
}

// eof ends the stream: the reply is whole when a finish reason came.
func (s *geminiStream) eof() bool {
	if s.finish == "" && !s.filtered {
		return false
	}
	s.settled = true
	finish := s.finish
	if s.filtered {
		finish = s.filteredReason
	}
	out := &llm.Message{Role: llm.Assistant, ResponseMeta: &llm.ResponseMeta{FinishReason: finish}}
	extra := map[string]any{}
	if s.searching {
		extra[geminiSearchKey] = geminiSearchPayload{pages: s.pages, queries: s.queries, queriesExplicit: s.queriesExplicit}
	}
	if sigs := s.split.allCallSigs(); len(sigs) > 0 {
		extra[geminiCallSigList] = sigs
	}
	if !s.filtered && domain.ClassifyFinish(finish).CutAtLength() {
		if sp := s.split.buildSplit(finish); sp != nil {
			extra[app.StreamSplitKey] = sp
		}
	}
	if len(extra) > 0 {
		out.Extra = extra
	}
	s.emit(out)
	return true
}

func (s *geminiStream) onAbort() bool {
	if s.filtered {
		if !s.settled {
			s.settled = true
			out := &llm.Message{Role: llm.Assistant, ResponseMeta: &llm.ResponseMeta{FinishReason: s.filteredReason}}
			if s.searching {
				out.Extra = map[string]any{geminiSearchKey: geminiSearchPayload{pages: s.pages, queries: s.queries, queriesExplicit: s.queriesExplicit}}
			}
			s.emit(out)
		}
		return true
	}
	if s.settled {
		return false
	}
	s.settled = true
	if s.searching && (s.queries > 0 || (!s.queriesExplicit && len(s.pages) > 0)) {
		s.emit(&llm.Message{Role: llm.Assistant, Extra: map[string]any{
			geminiSearchKey: geminiSearchPayload{pages: s.pages, queries: s.queries, queriesExplicit: s.queriesExplicit},
		}})
	}
	if sp := s.split.buildSplit(""); sp != nil {
		s.emit(codec.SplitOnlyFrame(sp))
	}
	return false
}

// streamSig is the one signature on no call a streamed chunk keeps, as
// the old client chose it: its first output part's that has one, or, with
// no output parts, the last part's.
func (c *geminiChunk) streamSig() []byte {
	if len(c.parts) == 0 {
		return c.lastSig
	}
	for _, sig := range c.partSigs {
		if sig != nil {
			return sig
		}
	}
	return nil
}

// reply is a whole response object as one message. It must hold a
// candidate; its signatures stay with their output parts
// (geminiPartSignatures), or, with no output parts, on the message.
// A reply that fails after its usage was read reports that usage with the
// error.
func (m *geminiModel) reply(data []byte, top *geminiTop) (*llm.Message, error) {
	var calls int
	c, err := readGeminiChunk(data, top, &calls)
	fail := func(err error) error {
		var searches int64
		if m.cfg.Search != nil {
			searches = int64(c.queries)
			if searches == 0 && !c.queriesExplicit && len(c.pages) > 0 {
				searches = 1
			}
		}
		if c.usage == nil && searches == 0 {
			return err
		}
		var u llm.TokenUsage
		if c.usage != nil {
			u = *c.usage
		}
		return &app.UsageError{Usage: u, Searches: searches, Err: err}
	}
	if err != nil {
		return nil, fail(err)
	}
	if !c.candidate {
		return nil, fail(fmt.Errorf("protocol: gemini reply is empty: %s", codec.ReplyExcerpt(data)))
	}
	out := &llm.Message{Role: llm.Assistant, ReasoningContent: c.reasoning, Content: c.content,
		AssistantGenMultiContent: c.parts, ToolCalls: c.calls,
		ResponseMeta: &llm.ResponseMeta{FinishReason: c.finish, Usage: c.usage}}
	extra := map[string]any{}
	if len(c.callSigs) > 0 {
		extra[geminiCallSignatures] = c.callSigs
	}
	if slices.ContainsFunc(c.callSigList, func(b []byte) bool { return len(b) > 0 }) {
		extra[geminiCallSigList] = c.callSigList
	}
	switch {
	case len(c.parts) == 0 && c.lastSig != nil:
		extra[geminiSignature] = c.lastSig
	case slices.ContainsFunc(c.partSigs, func(s []byte) bool { return s != nil }):
		extra[geminiPartSignatures] = c.partSigs
	}
	if m.cfg.Search != nil {
		extra[geminiSearchKey] = geminiSearchPayload{pages: c.pages, queries: c.queries, queriesExplicit: c.queriesExplicit}
	}
	if domain.ClassifyFinish(c.finish).CutAtLength() {
		if sp := geminiSplitFromChunk(c); sp != nil {
			extra[app.StreamSplitKey] = sp
		}
	}
	if len(extra) > 0 {
		out.Extra = extra
	}
	return out, nil
}

// geminiFound is what a reply's Google searches found: the web pages its
// grounding cites. Their URIs are Google's redirect links, so Site is the
// page's domain where Google reports it (Vertex AI), else the title when
// it is a bare host name, as the Gemini API's titles usually are.
func geminiFound(m *llm.Message) app.SearchFound {
	var found app.SearchFound
	payload, _ := m.Extra[geminiSearchKey].(geminiSearchPayload)
	for _, w := range payload.pages {
		if w.URI == "" {
			continue
		}
		site := w.Domain
		if site == "" && !strings.ContainsAny(w.Title, " /:") && strings.Contains(w.Title, ".") {
			site = w.Title
		}
		found.Hits = append(found.Hits, domain.SearchHit{Title: w.Title, URL: w.URI, Site: site})
	}
	found.Queries = payload.queries
	if found.Queries == 0 && !payload.queriesExplicit && len(found.Hits) > 0 {
		found.Queries = 1
	}
	return found
}
