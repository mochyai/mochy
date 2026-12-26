package gemini

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
	"unicode/utf8"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"google.golang.org/genai"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/domain"
)

// geminiRun feeds events to a stream as the pump would: each until one
// fails, then the body's clean end. It returns the frames, their join, the
// error that ended the stream, and whether the reply was whole.
func geminiRun(t *testing.T, searching bool, events ...string) ([]*schema.Message, *schema.Message, error, bool) {
	t.Helper()
	var frames []*schema.Message
	s := &geminiStream{emit: func(m *schema.Message) { frames = append(frames, m) }, searching: searching}
	var err error
	for _, e := range events {
		if _, err = s.handle([]byte(e)); err != nil {
			break
		}
	}
	whole := false
	if err == nil {
		whole = s.eof()
	}
	out := &schema.Message{}
	if len(frames) > 0 {
		var cerr error
		if out, cerr = schema.ConcatMessages(frames); cerr != nil {
			t.Fatalf("frames do not join: %v", cerr)
		}
	}
	return frames, out, err, whole
}

// geminiWhole reads body as a whole reply of a client that searches or not.
func geminiWhole(t *testing.T, searching bool, body string) (*schema.Message, error) {
	t.Helper()
	var top geminiTop
	if err := json.Unmarshal([]byte(body), &top); err != nil {
		t.Fatal(err)
	}
	m := &geminiModel{}
	if searching {
		m.cfg.Search = &app.SearchRequest{}
	}
	return m.reply([]byte(body), &top)
}

// gParts is a response object of one candidate with parts and a finish
// reason ("" for none).
func gParts(finish string, parts ...string) string {
	f := ""
	if finish != "" {
		f = `,"finishReason":"` + finish + `"`
	}
	return `{"candidates":[{"content":{"role":"model","parts":[` + strings.Join(parts, ",") + `]}` + f + `}]}`
}

const (
	sigA = "QUFB" // "AAA"
	sigB = "QkJC" // "BBB"
)

func gText(text, sig string) string {
	if sig == "" {
		return `{"text":"` + text + `"}`
	}
	return `{"text":"` + text + `","thoughtSignature":"` + sig + `"}`
}

func gThought(text, sig string) string {
	if sig == "" {
		return `{"text":"` + text + `","thought":true}`
	}
	return `{"text":"` + text + `","thought":true,"thoughtSignature":"` + sig + `"}`
}

func gCall(name, args, sig string) string {
	p := `{"functionCall":{"name":"` + name + `","args":` + args + `}`
	if sig != "" {
		p += `,"thoughtSignature":"` + sig + `"`
	}
	return p + "}"
}

// The signature of a candidate with no call, as the old client kept it
// for each shape of parts: in a stream, the first output part's that has
// one, else, with no output parts, the last part's; in a whole reply, the
// output parts' by position, else, with none, the message's. A thought's
// signature beside an unsigned output part is lost either way.
func TestGeminiSignatureRulesMatchTheOldClient(t *testing.T) {
	for _, tt := range []struct {
		name       string
		parts      []string
		stream     string // geminiSignature of the stream, "" none
		whole      string // geminiSignature of the whole reply
		wholeParts []string
	}{
		{"thought A, unsigned text", []string{gThought("t", sigA), gText("x", "")}, "", "", nil},
		{"thought A, text B", []string{gThought("t", sigA), gText("x", sigB)}, "BBB", "", []string{"BBB"}},
		{"thought A, thought B", []string{gThought("t", sigA), gThought("u", sigB)}, "BBB", "BBB", nil},
		{"thought A only", []string{gThought("t", sigA)}, "AAA", "AAA", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, streamed, err, whole := geminiRun(t, false, gParts("STOP", tt.parts...))
			if err != nil || !whole {
				t.Fatalf("stream err=%v whole=%t", err, whole)
			}
			if got, _ := streamed.Extra[geminiSignature].([]byte); string(got) != tt.stream {
				t.Fatalf("stream signature %q, want %q", got, tt.stream)
			}
			if _, ok := streamed.Extra[geminiPartSignatures]; ok {
				t.Fatal("a stream wrote part signatures")
			}
			got, err := geminiWhole(t, false, gParts("STOP", tt.parts...))
			if err != nil {
				t.Fatal(err)
			}
			if sig, _ := got.Extra[geminiSignature].([]byte); string(sig) != tt.whole {
				t.Fatalf("whole signature %q, want %q", sig, tt.whole)
			}
			var parts []string
			ps, _ := got.Extra[geminiPartSignatures].([][]byte)
			for _, p := range ps {
				parts = append(parts, string(p))
			}
			if strings.Join(parts, ",") != strings.Join(tt.wholeParts, ",") {
				t.Fatalf("whole part signatures %q, want %q", parts, tt.wholeParts)
			}
		})
	}
}

// Across a stream, the first chunk that brings a signature on no call
// keeps it, on that chunk's frame; a call's goes with its call, beside it.
func TestGeminiStreamSignatureAcrossChunks(t *testing.T) {
	frames, out, err, _ := geminiRun(t, false, gParts("", gText("a", sigA)), gParts("STOP", gText("b", sigB)))
	if err != nil || string(out.Extra[geminiSignature].([]byte)) != "AAA" || frames[0].Extra[geminiSignature] == nil {
		t.Fatalf("A then B: %v %+v", err, out.Extra)
	}
	_, out, err, _ = geminiRun(t, false, gParts("", gText("hello", "")), gParts("STOP", `{"thoughtSignature":"`+sigA+`"}`))
	if err != nil || out.Content != "hello" || string(out.Extra[geminiSignature].([]byte)) != "AAA" {
		t.Fatalf("a chunk of only a signature: %v %+v", err, out)
	}
	_, out, err, _ = geminiRun(t, false, gParts("STOP", gText("x", sigA), gCall("Read", `{}`, sigB)))
	sigs, _ := out.Extra[geminiCallSignatures].(map[string][]byte)
	if err != nil || string(out.Extra[geminiSignature].([]byte)) != "AAA" || len(out.ToolCalls) != 1 ||
		string(sigs[out.ToolCalls[0].ID]) != "BBB" {
		t.Fatalf("call and text signatures in one chunk: %v %+v", err, out.Extra)
	}
	_, out, err, _ = geminiRun(t, false, gParts("", gText("hi", "")), gParts("STOP", gText("", sigA)))
	if err != nil || out.Content != "hi" || string(out.Extra[geminiSignature].([]byte)) != "AAA" {
		t.Fatalf("an empty text with a signature: %v %+v", err, out)
	}
	draft := `{"inlineData":{"mimeType":"image/png","data":"ZHJhZnQ="},"thought":true,"thoughtSignature":"` + sigA + `"}`
	_, out, err, _ = geminiRun(t, false, gParts("STOP", draft, gText("cap", "")))
	if err != nil || out.Extra[geminiSignature] != nil || len(out.AssistantGenMultiContent) != 1 {
		t.Fatalf("a draft's signature goes with it: %v %+v", err, out)
	}
}

// The reply is whole once a chunk gave a finish reason, read on to the
// end: what follows, in the same chunk or after, is applied. The last
// valid finish reason and a search's pages go once, on the last frame.
func TestGeminiStreamWholeness(t *testing.T) {
	grounded := `{"candidates":[{"content":{"parts":[{"text":"end"}]},"finishReason":"STOP",` +
		`"groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://g/1","title":"a.test"}}]}}]}`
	frames, out, err, whole := geminiRun(t, true, gParts("", gText("x", "")), grounded,
		gParts("", gText("late", "")), gParts("", gCall("Read", `{"p":1}`, "")),
		`{"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":2,"totalTokenCount":6}}`,
		gParts("FINISH_REASON_UNSPECIFIED"))
	if err != nil || !whole {
		t.Fatalf("err=%v whole=%t", err, whole)
	}
	if out.Content != "xendlate" || len(out.ToolCalls) != 1 || out.ResponseMeta.FinishReason != "STOP" {
		t.Fatalf("reply %+v", out)
	}
	last := frames[len(frames)-1]
	pages, _ := last.Extra[geminiSearchKey].([]genai.GroundingChunkWeb)
	if len(pages) != 1 || last.ResponseMeta.FinishReason != "STOP" || last.Content != "" {
		t.Fatalf("last frame %+v", last)
	}
	for _, f := range frames[:len(frames)-1] {
		if f.ResponseMeta != nil && f.ResponseMeta.FinishReason != "" {
			t.Fatalf("a finish reason before the last frame: %+v", f)
		}
	}
	_, _, err, _ = geminiRun(t, false, gParts("STOP", gText("x", "")), `{"error":{"code":503,"status":"UNAVAILABLE"}}`)
	if err == nil || !strings.Contains(err.Error(), "UNAVAILABLE") {
		t.Fatalf("an error after the finish: %v", err)
	}
	_, out, err, whole = geminiRun(t, false, gParts("", gText("x", "")),
		`{"usageMetadata":{"promptTokenCount":4,"totalTokenCount":4}}`)
	if err != nil || whole || out.ResponseMeta == nil || out.ResponseMeta.Usage.PromptTokens != 4 {
		t.Fatalf("usage then the end, no finish: err=%v whole=%t %+v", err, whole, out.ResponseMeta)
	}
}

// Each chunk's usage goes first, alone, so an error beside it keeps what
// was billed; an error that is null or empty is none.
func TestGeminiUsageBesideAnError(t *testing.T) {
	frames, _, err, _ := geminiRun(t, false,
		`{"usageMetadata":{"promptTokenCount":9,"totalTokenCount":9},"error":{"code":429,"status":"RESOURCE_EXHAUSTED"}}`)
	if err == nil || !strings.Contains(err.Error(), "RESOURCE_EXHAUSTED") || len(frames) != 1 ||
		frames[0].ResponseMeta.Usage.PromptTokens != 9 {
		t.Fatalf("err=%v frames=%+v", err, frames)
	}
	for _, e := range []string{`"error":null`, `"error":""`} {
		_, out, err, whole := geminiRun(t, false, `{`+e+`,"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
		if err != nil || !whole || out.Content != "ok" {
			t.Fatalf("%s: err=%v %+v", e, err, out)
		}
	}
	_, _, err, _ = geminiRun(t, false, `{"error":"quota exceeded"}`)
	if err == nil || !strings.Contains(err.Error(), "quota exceeded") {
		t.Fatalf("a string error: %v", err)
	}
	_, _, err, _ = geminiRun(t, false, `{"error":{"message":"bad"},"candidates":[{"content":{"parts":[{"text":"x"}]},"finishReason":"STOP"}]}`)
	if err == nil {
		t.Fatal("an error beside a candidate passed")
	}
}

// Usage counts are read from their raw JSON by the rows' one rule
// (usageCounts), a whole count below zero as zero; the prompt counts the
// tool use prompt, the output the thoughts. A count beyond range, or a sum
// that overflows, breaks the reply, with the reply's data.
func TestGeminiUsageCounts(t *testing.T) {
	u, err := geminiUsage([]byte(`{"promptTokenCount":10,"cachedContentTokenCount":3,"toolUsePromptTokenCount":7,` +
		`"candidatesTokenCount":3,"thoughtsTokenCount":2,"totalTokenCount":22}`))
	if err != nil || u.PromptTokens != 17 || u.PromptTokenDetails.CachedTokens != 3 || u.CompletionTokens != 5 ||
		u.CompletionTokensDetails.ReasoningTokens != 2 || u.TotalTokens != 22 {
		t.Fatalf("usage %+v err %v", u, err)
	}
	for _, tt := range []struct {
		raw  string
		want int
		bad  bool
	}{
		{`1e2`, 100, false}, {`1.0`, 1, false}, {`3000000000`, 3000000000, false}, {`-4`, 0, false},
		{`9223372036854775808`, 0, true}, {`1e30`, 0, true}, {`1.5`, 0, true}, {`"7"`, 0, true},
	} {
		u, err := geminiUsage([]byte(`{"promptTokenCount":` + tt.raw + `}`))
		if tt.bad != errors.Is(err, codec.ErrUsageRange) || !tt.bad && u.PromptTokens != tt.want {
			t.Fatalf("%s: usage %+v err %v", tt.raw, u, err)
		}
	}
	if _, err := geminiUsage([]byte(`{"promptTokenCount":9223372036854775807,"toolUsePromptTokenCount":1}`)); !errors.Is(err, codec.ErrUsageRange) {
		t.Fatalf("an overflowing sum: %v", err)
	}
	if _, err := geminiUsage([]byte(`[1]`)); err == nil {
		t.Fatal("usage of another shape passed")
	}
	_, err = geminiWhole(t, false, `{"usageMetadata":{"promptTokenCount":1.5},"candidates":[{"content":{"parts":[{"text":"x"}]}}]}`)
	if !errors.Is(err, codec.ErrUsageRange) || !strings.Contains(err.Error(), `{"usageMetadata":{"promptTokenCount":1.5}`) {
		t.Fatalf("a bad count fails with the reply's data: %v", err)
	}
}

// A whole reply must hold a candidate: without one it fails, blocked or
// empty, with its data and usage; one without a finish reason still
// passes, with its grounding.
func TestGeminiWholeReplyCandidates(t *testing.T) {
	usage := `"usageMetadata":{"promptTokenCount":5,"totalTokenCount":5}`
	for _, body := range []string{`{` + usage + `}`, `{"candidates":[],` + usage + `}`,
		`{"promptFeedback":{"blockReason":"SAFETY"},` + usage + `}`} {
		_, err := geminiWhole(t, false, body)
		var billed *app.UsageError
		if !errors.As(err, &billed) || billed.Usage.PromptTokens != 5 || !strings.Contains(err.Error(), `"promptTokenCount":5`) {
			t.Fatalf("%s: err %v", body, err)
		}
		if blocked := strings.Contains(body, "SAFETY"); blocked != strings.Contains(err.Error(), "SAFETY") ||
			blocked == strings.Contains(err.Error(), "protocol: gemini reply is empty: ") {
			t.Fatalf("%s: err %v", body, err)
		}
	}
	if _, err := geminiWhole(t, false, `{"promptFeedback":{"blockReason":"BLOCKED_REASON_UNSPECIFIED"}}`); err == nil ||
		strings.Contains(err.Error(), "blocked the prompt") {
		t.Fatalf("an unspecified block reason: %v", err)
	}
	got, err := geminiWhole(t, true, `{"candidates":[{"content":{"parts":[{"text":"x"}]},`+
		`"groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://g/1","title":"a.test"}}]}}]}`)
	if err != nil || got.ResponseMeta.FinishReason != "" || geminiFound(got).Hits[0].Site != "a.test" {
		t.Fatalf("grounded reply without a finish: %v %+v", err, got)
	}
	// A streamed chunk without candidates is skipped, a blocked one fails.
	_, out, err, whole := geminiRun(t, false, `{`+usage+`}`, gParts("STOP", gText("ok", "")))
	if err != nil || !whole || out.Content != "ok" || out.ResponseMeta.Usage.PromptTokens != 5 {
		t.Fatalf("a usage-only chunk: %v %+v", err, out)
	}
	if _, _, err, _ = geminiRun(t, false, `{"promptFeedback":{"blockReason":"PROHIBITED_CONTENT"}}`); err == nil ||
		!strings.Contains(err.Error(), "PROHIBITED_CONTENT") {
		t.Fatalf("a blocked prompt streamed: %v", err)
	}
}

func TestBlockedPromptReportsFilterWithWholeRunes(t *testing.T) {
	for _, count := range []int{0, 1, 2} {
		body := `{"promptFeedback":{"blockReason":"SAFETY"},"note":"` + strings.Repeat("a", count) + strings.Repeat("文", 180) + `"}`
		_, err := geminiWhole(t, false, body)
		_, _, streamErr, _ := geminiRun(t, false, body)
		for _, failure := range []error{err, streamErr} {
			p, ok := errors.AsType[*app.ProtocolError](failure)
			if !ok || p.Class != domain.FailContentFiltered {
				t.Fatalf("blocked prompt = %v", failure)
			}
			_, data, ok := strings.Cut(p.Message, "(SAFETY): ")
			if !ok || len(data) < 510 || len(data) > 512 || !utf8.ValidString(data) || !strings.HasPrefix(body, data) {
				t.Fatalf("bad excerpt %q", p.Message)
			}
		}
	}
}

// A null candidate or part breaks the reply, its usage kept.
func TestGeminiNullCandidateOrPart(t *testing.T) {
	usage := `,"usageMetadata":{"promptTokenCount":5,"totalTokenCount":5}`
	for _, body := range []string{`{"candidates":[null]` + usage + `}`,
		`{"candidates":[{"content":{"parts":[null]}}]` + usage + `}`, `{"candidates":{}` + usage + `}`} {
		_, err := geminiWhole(t, false, body)
		var billed *app.UsageError
		if !errors.As(err, &billed) || billed.Usage.PromptTokens != 5 || !strings.Contains(err.Error(), "broken") {
			t.Fatalf("%s: %v", body, err)
		}
	}
	if got, err := geminiWhole(t, false, `{"candidates":[{"finishReason":"STOP"}]}`); err != nil || got.Content != "" {
		t.Fatalf("a candidate without content: %v", err)
	}
}

// A call's args are kept as the upstream wrote them, keys and numbers
// unchanged; none or null is an empty object; any other shape breaks the
// reply. Calls are numbered across the stream.
func TestGeminiCallArgs(t *testing.T) {
	for _, tt := range []struct{ args, want string }{
		{`{"z":1.0, "a":9007199254740993,"e":1e2}`, `{"z":1.0,"a":9007199254740993,"e":1e2}`},
		{`null`, `{}`}, {`{}`, `{}`},
	} {
		_, out, err, _ := geminiRun(t, false, gParts("STOP", gCall("f", tt.args, "")))
		if err != nil || out.ToolCalls[0].Function.Arguments != tt.want {
			t.Fatalf("%s: %v %+v", tt.args, err, out.ToolCalls)
		}
	}
	_, out, err, _ := geminiRun(t, false, gParts("STOP", `{"functionCall":{"name":"f"}}`))
	if err != nil || out.ToolCalls[0].Function.Arguments != "{}" {
		t.Fatalf("no args: %v %+v", err, out.ToolCalls)
	}
	for _, args := range []string{`[1]`, `3`, `"x"`} {
		if _, _, err, _ := geminiRun(t, false, gParts("STOP", gCall("f", args, ""))); err == nil {
			t.Fatalf("args %s passed", args)
		}
	}
	frames, out, err, _ := geminiRun(t, false, gParts("", gCall("Read", `{"p":"a"}`, sigA)),
		gParts("STOP", gCall("Read", `{"p":"b"}`, ""), gCall("Read", `{"p":"c"}`, "")))
	if err != nil || len(out.ToolCalls) != 3 {
		t.Fatalf("parallel calls: %v %+v", err, out.ToolCalls)
	}
	ids := map[string]bool{}
	for i, c := range out.ToolCalls {
		if c.Index == nil || *c.Index != i || ids[c.ID] || len(c.ID) != 36 || c.ID[14] != '4' {
			t.Fatalf("call %d: %+v", i, c)
		}
		ids[c.ID] = true
	}
	if sigs := frames[0].Extra[geminiCallSignatures].(map[string][]byte); string(sigs[out.ToolCalls[0].ID]) != "AAA" {
		t.Fatalf("the first call's signature %v", sigs)
	}
}

// A draft is read no further than its flag and its inline data, streamed
// or whole: one whose data, signature, text or call is broken is still
// dropped, while the same part without the flag fails the reply. The flag
// itself must decode.
func TestGeminiDraftIsReadNoFurtherThanItsFlag(t *testing.T) {
	both := func(body string, pass bool) {
		t.Helper()
		_, s, serr, _ := geminiRun(t, false, body)
		w, werr := geminiWhole(t, false, body)
		if pass && (serr != nil || werr != nil || s.Content != "ok" || w.Content != "ok" ||
			len(s.AssistantGenMultiContent) != 1 || len(w.AssistantGenMultiContent) != 1) {
			t.Fatalf("%s: streamed %v %+v, whole %v %+v", body, serr, s, werr, w)
		}
		if !pass && (serr == nil || werr == nil) {
			t.Fatalf("%s passed: streamed %v, whole %v", body, serr, werr)
		}
	}
	const img = `"inlineData":{"mimeType":"image/png","data":"ZHJhZnQ="}`
	for _, fields := range []string{`"inlineData":{"mimeType":"image/png","data":"!!"}`, img + `,"thoughtSignature":"!!"`,
		img + `,"text":5`, img + `,"functionCall":"x"`} {
		both(gParts("STOP", `{"thought":true,`+fields+`}`, gText("ok", "")), true)
		both(gParts("STOP", `{`+fields+`}`, gText("ok", "")), false)
	}
	both(gParts("STOP", `{"thought":"yes",`+img+`}`, gText("ok", "")), false)
}

// A final image's data and every kept signature must be base64. Inline
// data that is no image, an image without data and a part of another kind
// are skipped, each logged as what it is.
func TestGeminiBase64(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	for _, p := range []string{`{"inlineData":{"mimeType":"image/png","data":"!!"}}`, gText("x", "!!"), gCall("f", `{}`, "!!")} {
		if _, _, err, _ := geminiRun(t, false, gParts("STOP", p)); err == nil {
			t.Fatalf("%s passed", p)
		}
	}
	_, out, err, _ := geminiRun(t, false, gParts("STOP", `{"inlineData":{"mimeType":"application/pdf","data":"!!"}}`,
		`{"executableCode":{"code":"1"}}`, `{"inlineData":{"mimeType":"image/png"}}`, gText("ok", "")))
	if err != nil || out.Content != "ok" || len(out.AssistantGenMultiContent) != 1 {
		t.Fatalf("parts of other kinds: %v %+v", err, out)
	}
	for _, want := range []string{`"protocol: gemini skips reply inline data that is no image" mime=application/pdf`,
		`"protocol: gemini skips a reply image without data" mime=image/png`,
		`"protocol: gemini skips a reply part of another kind" fields=[executableCode]`} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("no log %s in %s", want, logs.String())
		}
	}
}

// Grounding is read only for its pages, so its other numbers may take any
// spelling.
func TestGeminiGroundingSpellings(t *testing.T) {
	body := `{"candidates":[{"content":{"parts":[{"text":"x"}]},"finishReason":"STOP","groundingMetadata":{` +
		`"groundingChunks":[{"web":{"uri":"https://g/1","title":"Docs","domain":"d.test"}},null,{"retrievedContext":{}}],` +
		`"groundingSupports":[{"groundingChunkIndices":[0e0],"segment":{"startIndex":0,"endIndex":1.0}}]}}]}`
	got, err := geminiWhole(t, true, body)
	if err != nil {
		t.Fatal(err)
	}
	if hits := geminiFound(got).Hits; len(hits) != 1 || hits[0] != (domain.SearchHit{Title: "Docs", URL: "https://g/1", Site: "d.test"}) {
		t.Fatalf("hits %+v", hits)
	}
}

// Thought text is joined as it came, in one chunk and across chunks, with
// nothing put between; text parts of one candidate are one body.
func TestGeminiReasoningJoins(t *testing.T) {
	_, out, err, _ := geminiRun(t, false, gParts("", gThought("Hel", "")), gParts("", gThought("lo", ""), gThought(" there", "")),
		gParts("STOP", gText("a", ""), gText("b", "")))
	if err != nil || out.ReasoningContent != "Hello there" || out.Content != "ab" || len(out.MultiContent) != 0 {
		t.Fatalf("%v %+v", err, out)
	}
	got, err := geminiWhole(t, false, gParts("STOP", gThought("one", ""), gThought("two", ""), gText("a", ""), gText("b", "")))
	if err != nil || got.ReasoningContent != "onetwo" || got.Content != "ab" || len(got.MultiContent) != 0 {
		t.Fatalf("whole: %v %+v", err, got)
	}
}

// The stream's input: white space is no event, invalid UTF-8 becomes
// U+FFFD, and data that is not JSON fails with its start.
func TestGeminiStreamInput(t *testing.T) {
	_, out, err, whole := geminiRun(t, false, "  ", gParts("STOP", gText("a\xffb", "")))
	if err != nil || !whole || out.Content != "a\ufffdb" {
		t.Fatalf("%v %q", err, out.Content)
	}
	_, _, err, _ = geminiRun(t, false, "not json "+strings.Repeat("x", 1000))
	if err == nil || len(err.Error()) > 700 {
		t.Fatalf("not JSON: %v", err)
	}
}

// geminiPump reads body through the pump as a stream does, returning the
// frames and the error that ended the stream (nil at a whole reply).
func geminiPump(t *testing.T, body io.Reader) ([]*schema.Message, error) {
	t.Helper()
	raw := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(body),
	}
	sr, err := codec.OpenStream(t.Context(), raw, &einomodel.Config{}, "gemini", func(emit func(*schema.Message)) codec.EventRow {
		s := &geminiStream{emit: emit}
		return codec.EventRow{Handle: s.handle, EOF: s.eof}
	})
	if err != nil {
		return nil, err
	}
	defer sr.Close()
	var frames []*schema.Message
	for {
		m, err := sr.Recv()
		if err == io.EOF {
			return frames, nil
		}
		if err != nil {
			return frames, err
		}
		frames = append(frames, m)
	}
}

// The stream's framing is the shared reader's: data over several lines is
// one event; a byte order mark before the stream's first event is no part
// of it, so a first event of only usage is still billed; an event that a
// broken connection cut off before its blank line is not applied, and the
// break is the stream's error.
func TestGeminiStreamFraming(t *testing.T) {
	frames, err := geminiPump(t, strings.NewReader("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"a\"}]},\n"+
		"data: \"finishReason\":\"STOP\"}]}\n\n"))
	if err != nil || len(frames) != 2 || frames[0].Content != "a" || frames[1].ResponseMeta.FinishReason != "STOP" {
		t.Fatalf("multi-line data: %v %+v", err, frames)
	}
	frames, err = geminiPump(t, strings.NewReader("\uFEFFdata: {\"usageMetadata\":{\"promptTokenCount\":7,\"totalTokenCount\":7}}\n\n"+
		"data: "+gParts("STOP", gText("end", ""))+"\n\n"))
	if err != nil || len(frames) != 3 {
		t.Fatalf("a byte order mark first: %v %+v", err, frames)
	}
	out, cerr := schema.ConcatMessages(frames)
	if cerr != nil || out.Content != "end" || out.ResponseMeta.Usage == nil || out.ResponseMeta.Usage.PromptTokens != 7 {
		t.Fatalf("a byte order mark first: %v %+v", cerr, out)
	}
	cut := io.MultiReader(strings.NewReader("data: "+gParts("", gText("a", ""))+"\n\ndata: "+gParts("STOP", gText("b", ""))),
		iotest.ErrReader(fmt.Errorf("relay: %w", io.EOF)))
	frames, err = geminiPump(t, cut)
	if err == nil || !errors.Is(err, io.EOF) || len(frames) != 1 || frames[0].Content != "a" {
		t.Fatalf("cut off: %v %+v", err, frames)
	}
}
